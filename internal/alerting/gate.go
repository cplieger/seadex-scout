package alerting

import (
	"encoding/binary"
	"log/slog"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// judged is one copy of a Gate call as the store holds it after the write.
// Release carries the facts its labels are built from; its Class is
// ignored, since apply decides it from Action, and its SeadexTags is built
// by tags at first export. Action is "" for a copy the write deleted.
type judged struct {
	tags     func() (string, error)
	Action   string
	Release  Release
	Ignored  bool
	Baseline bool
}

// judgement is one Gate call's copies, judged at Now.
type judgement struct {
	Now       time.Time
	Copies    []judged
	FullCheck bool
}

// classOf is the firing rule's class for an action; an action that is not
// alerted has none.
func classOf(action string) (Class, bool) {
	switch wire.Action(action) {
	case wire.ActionBetterRelease, wire.ActionNewerRevision:
		return BetterRelease, true
	case wire.ActionMixedGroupManual:
		return MixedGroup, true
	case wire.ActionUnverifiable:
		return Unverifiable, true
	case wire.ActionIncomplete, wire.ActionTheoreticalBest, wire.ActionNoneAtBest, wire.ActionNoneFiltered, wire.ActionNoneUnobtainable, wire.ActionNoneNotJudged:
	}
	return "", false
}

type keyed struct {
	r row
	k Key
}

// apply writes j's firing set to ledger.alerts: a newly firing finding is
// written with its frozen labels (forfeited for a baseline copy), an open key
// that left the firing set is resolved, and a key already resolved or
// forfeited is never written again. With j.FullCheck it also prunes each key
// MarkGone marked gone once the key is forfeited or resolved for 12 hours. A
// call that changes no case writes nothing.
func (t *Tables) apply(tx *store.Tx, s judgement) error {
	now := store.MillisOf(s.Now)
	firing := map[Key]bool{}
	forfeited := 0
	for i := range s.Copies {
		forfeit, err := t.gateCopy(tx, &s.Copies[i], firing, now)
		if err != nil {
			return err
		}
		if forfeit {
			forfeited++
		}
	}
	if s.FullCheck {
		if err := t.prune(tx, s.Now); err != nil {
			return err
		}
	}
	if forfeited > 0 {
		tx.Line(slog.LevelInfo, "release findings baselined", "forfeited", forfeited)
	}
	return nil
}

// gateCopy announces c's finding when it fires, adding its key to firing,
// and resolves every other open key of c. It reports whether it forfeited a
// new key.
func (t *Tables) gateCopy(tx *store.Tx, c *judged, firing map[Key]bool, now store.Millis) (bool, error) {
	forfeit := false
	if class, ok := classOf(c.Action); ok && !c.Ignored {
		rel := c.Release
		rel.Class = class
		fire := rel.Key()
		firing[fire] = true
		wrote, err := t.announce(tx, fire, &rel, c, now)
		if err != nil {
			return false, err
		}
		forfeit = wrote && c.Baseline
	}
	rg, ok := copyRange(c.Release.AniListID, c.Release.Arr)
	if !ok {
		return forfeit, nil
	}
	stale, err := t.scan(tx.Read(), &rg, func(k Key, r *row) bool {
		return !firing[k] && r.open()
	})
	if err != nil {
		return false, err
	}
	return forfeit, t.resolve(tx, stale, now)
}

// announce writes k's row when the ledger has none, and reports whether it
// wrote.
func (t *Tables) announce(tx *store.Tx, k Key, rel *Release, c *judged, now store.Millis) (bool, error) {
	_, found, err := t.alerts.Get(tx.Read(), k)
	if err != nil || found {
		return false, err
	}
	baseline := c.Baseline
	r := &row{Releases: rel.Releases, Forfeited: baseline}
	if !baseline {
		if rel.SeadexTags, err = c.tags(); err != nil {
			return false, err
		}
		r.Labels, r.AnnouncedAt = rel.Labels(), now
	}
	if err := t.putKey(tx, k, r); err != nil {
		return false, err
	}
	if !baseline {
		tx.Line(slog.LevelInfo, "release finding exported", r.Labels.lineArgs()...)
	}
	return true, nil
}

func (t *Tables) resolve(tx *store.Tx, rows []keyed, now store.Millis) error {
	for i := range rows {
		rows[i].r.ResolvedAt = now
		if err := t.putKey(tx, rows[i].k, &rows[i].r); err != nil {
			return err
		}
		tx.Line(slog.LevelInfo, "release finding resolved", rows[i].r.Labels.lineArgs()...)
	}
	return nil
}

// prune deletes each key marked gone that is forfeited or resolved for the
// hold, reading gone_at inside tx after MarkGone wrote it. An open gone key
// is left open: only a read of its copy decides whether it still fires, and
// gateCopy has already resolved every unfired key of a copy this call read.
func (t *Tables) prune(tx *store.Tx, now time.Time) error {
	gone, err := t.scan(tx.Read(), &bolttable.Range{}, func(_ Key, r *row) bool {
		return r.GoneAt != 0 && (r.Forfeited || r.ResolvedAt != 0 && now.Sub(r.ResolvedAt.Time()) >= resolvedHold)
	})
	if err != nil {
		return err
	}
	for i := range gone {
		if err := t.putKey(tx, gone[i].k, nil); err != nil {
			return err
		}
	}
	return nil
}

// MarkGone sets gone_at to now on every key all of whose releases gone
// reports gone, and clears it on every other key, deleting nothing. Only the
// publish of a full check whose SeaDex fetch completed calls it, before its
// Gate.
func (t *Tables) MarkGone(tx *store.Tx, gone inputs.Gone, now time.Time) error {
	at := store.MillisOf(now)
	var changed []keyed
	_, err := t.scan(tx.Read(), &bolttable.Range{}, func(k Key, r *row) bool {
		switch all := allGone(gone, r.Releases); {
		case all && r.GoneAt == 0:
			changed = append(changed, keyed{k: k, r: *r})
			changed[len(changed)-1].r.GoneAt = at
		case !all && r.GoneAt != 0:
			changed = append(changed, keyed{k: k, r: *r})
			changed[len(changed)-1].r.GoneAt = 0
		}
		return false
	})
	if err != nil {
		return err
	}
	for i := range changed {
		if err := t.putKey(tx, changed[i].k, &changed[i].r); err != nil {
			return err
		}
	}
	return nil
}

// allGone is false for a key naming no release: nothing decides it gone.
func allGone(gone inputs.Gone, releases []string) bool {
	for _, r := range releases {
		if !gone.Has(r) {
			return false
		}
	}
	return len(releases) > 0
}

// scan collects the rows in rg that keep reports true for. Rows are written
// only after the scan, never inside it.
func (t *Tables) scan(r *store.ReadTx, rg *bolttable.Range, keep func(Key, *row) bool) ([]keyed, error) {
	var out []keyed
	err := t.alerts.Scan(r, *rg, func(k Key, w *row) (bool, error) {
		if keep(k, w) {
			out = append(out, keyed{k: k, r: *w})
		}
		return true, nil
	})
	return out, err
}

// copyRange is every key of one copy, which keyCodec lays out under one
// prefix; a copy putKey would refuse has no keys.
func copyRange(aniListID int, arr string) (bolttable.Range, bool) {
	if aniListID < 1 || len(arr) > 255 {
		return bolttable.Range{}, false
	}
	p := binary.BigEndian.AppendUint64(nil, uint64(aniListID))
	p = append(p, byte(len(arr))) //nolint:gosec // refused above when over 255 bytes
	return bolttable.Range{Prefix: append(p, arr...)}, true
}

func (r *row) open() bool { return !r.Forfeited && r.ResolvedAt == 0 }

// lineArgs is a finding line's attributes: the labels that name its series.
func (l *Labels) lineArgs() []any {
	return []any{"class", l.Class, "al_id", l.AniListID, "arr", l.Arr, "season", l.Season, "finding", l.Finding}
}
