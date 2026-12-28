package alerting

import (
	"log/slog"
	"slices"
	"time"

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

// apply writes j's firing set to the ledger: a newly firing finding is
// written with its frozen labels (forfeited for a baseline copy), an open one
// that left the firing set is resolved, and one already resolved or forfeited
// is never written again. With j.FullCheck it also deletes each finding
// MarkGone marked gone once it is forfeited or resolved for 12 hours.
func (t *Tables) apply(tx *store.Tx, s judgement) error {
	now := store.MillisOf(s.Now)
	forfeited := 0
	for i := range s.Copies {
		forfeit, err := t.gateCopy(tx, &s.Copies[i], now)
		if err != nil {
			return err
		}
		if forfeit {
			forfeited++
		}
	}
	if s.FullCheck {
		if _, err := tx.Exec("delete from alerts where gone_at > 0 and (forfeited or resolved_at between 1 and ?)",
			store.MillisOf(s.Now.Add(-resolvedHold))); err != nil {
			return err
		}
	}
	if forfeited > 0 {
		tx.Line(slog.LevelInfo, "release findings baselined", "forfeited", forfeited)
	}
	return nil
}

// gateCopy tells c's finding when it fires and resolves every other open
// one of c. It reports whether it forfeited a new one.
func (t *Tables) gateCopy(tx *store.Tx, c *judged, now store.Millis) (forfeit bool, err error) {
	firing := ""
	if class, ok := classOf(c.Action); ok && !c.Ignored {
		rel := c.Release
		rel.Class = class
		k := rel.Key()
		firing = k.Finding
		wrote, aerr := t.announce(tx, k, &rel, c, now)
		if aerr != nil {
			return false, aerr
		}
		forfeit = wrote && c.Baseline
	}
	resolved, err := store.All(tx.Read(), store.Body[Labels], `update alerts set resolved_at = ?
		where al_id = ? and arr = ? and finding <> ? and resolved_at = 0 and not forfeited returning labels`,
		now, c.Release.AniListID, c.Release.Arr, firing)
	for i := range resolved {
		tx.Line(slog.LevelInfo, "release finding resolved", resolved[i].lineArgs()...)
	}
	return forfeit, err
}

// announce writes k's finding when the ledger has none, and reports whether
// it wrote.
func (*Tables) announce(tx *store.Tx, k Key, rel *Release, c *judged, now store.Millis) (bool, error) {
	known, err := store.Value[bool](tx.Read(), "select exists (select 1 from alerts where al_id = ? and arr = ? and finding = ?)",
		k.AniListID, k.Arr, k.Finding)
	if err != nil || known {
		return false, err
	}
	releases := slices.Compact(slices.Sorted(slices.Values(rel.Releases)))
	if c.Baseline {
		_, err = tx.Exec("insert into alerts (al_id, arr, finding, releases, forfeited) values (?, ?, ?, ?, 1)",
			k.AniListID, k.Arr, k.Finding, store.JSON(releases))
		return true, err
	}
	if rel.SeadexTags, err = c.tags(); err != nil {
		return false, err
	}
	labels := rel.Labels()
	if _, err := tx.Exec("insert into alerts (al_id, arr, finding, releases, labels, announced_at) values (?, ?, ?, ?, ?, ?)",
		k.AniListID, k.Arr, k.Finding, store.JSON(releases), store.JSON(&labels), now); err != nil {
		return false, err
	}
	tx.Line(slog.LevelInfo, "release finding exported", labels.lineArgs()...)
	return true, nil
}

// MarkGone sets gone_at to now on every finding all of whose releases gone
// reports gone, and clears it on every other, deleting nothing. Only the
// publish of a full check whose SeaDex fetch completed calls it, before its
// Gate.
func (*Tables) MarkGone(tx *store.Tx, gone inputs.Gone, now time.Time) error {
	type marked struct {
		k    Key
		gone bool
	}
	var changed []marked
	err := store.Each(tx.Read(), func(scan store.Scan) error {
		var m marked
		var releases []string
		var was bool
		if err := scan(&m.k.AniListID, &m.k.Arr, &m.k.Finding, store.JSON(&releases), &was); err != nil {
			return err
		}
		if m.gone = allGone(gone, releases); m.gone != was {
			changed = append(changed, m)
		}
		return nil
	}, "select al_id, arr, finding, releases, gone_at > 0 from alerts")
	if err != nil {
		return err
	}
	for _, m := range changed {
		at := store.Millis(0)
		if m.gone {
			at = store.MillisOf(now)
		}
		if _, err := tx.Exec("update alerts set gone_at = ? where al_id = ? and arr = ? and finding = ?", at, m.k.AniListID, m.k.Arr, m.k.Finding); err != nil {
			return err
		}
	}
	return nil
}

// allGone is false for a finding naming no release: nothing decides it gone.
func allGone(gone inputs.Gone, releases []string) bool {
	return len(releases) > 0 && !slices.ContainsFunc(releases, func(r string) bool { return !gone.Has(r) })
}

// lineArgs is a finding line's attributes: the labels that name its series.
func (l *Labels) lineArgs() []any {
	return []any{"class", l.Class, "al_id", l.AniListID, "arr", l.Arr, "season", l.Season, "finding", l.Finding}
}
