package alerting

import (
	"context"
	"log/slog"
	"reflect"
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// judged is one copy of a Gate call as the store holds it after the write.
// Release carries its finding's facts; its Class is ignored, since apply
// decides it from the action, and its Tags and its InfoHash are what details
// reads when it is first told. The action is "" for a copy the write deleted.
type judged struct {
	details  func(*Release) error
	Release  Release
	Ignored  bool
	Baseline bool
	NoFile   bool
}

// judgement is one Gate call's copies, judged at Now.
type judgement struct {
	Now       time.Time
	Copies    []judged
	FullCheck bool
}

// classOf is the firing rule's class for a copy; one that is not alerted has none.
// A copy its series' order leaves unplaced is told as Unverifiable, unless the filters
// keep nothing SeaDex recommends for it, which leaves it no ReleaseKey. The action
// unverifiable is another matter, a group nobody names, and tells nothing.
func classOf(r *Release) (Class, bool) {
	switch wire.Action(r.Action) {
	case wire.ActionBetterRelease, wire.ActionNewerRevision:
		return betterRelease, true
	case wire.ActionMixedGroupManual:
		return mixedGroup, true
	case wire.ActionNoneNotJudged:
		if wire.PlaceCause(r.Cause).Order() && r.ReleaseKey != "" {
			return Unverifiable, true
		}
	case wire.ActionUnverifiable, wire.ActionIncomplete, wire.ActionTheoreticalBest, wire.ActionNoneAtBest, wire.ActionNoneFiltered, wire.ActionNoneUnobtainable:
	}
	return "", false
}

// apply writes j's firing set to the ledger: a newly firing finding is
// written with its facts (forfeited for a baseline copy), an open one
// that left the firing set is resolved, and one already resolved or forfeited
// is written again only when it is news (since). With j.FullCheck it also deletes each finding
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
		if _, err := tx.ExecFor([]string{store.TopicFinding}, "delete from alerts where gone_at > 0 and (forfeited or resolved_at between 1 and ?)",
			store.MillisOf(s.Now.Add(-resolvedHold))); err != nil {
			return err
		}
	}
	if forfeited > 0 {
		tx.Log().Info("finding.release.baselined", "forfeited", forfeited)
	}
	return nil
}

// comeback says of a finding that its copy no longer has whether it is news when it comes back.
type comeback int

const (
	asBefore  comeback = iota // no: a filter hides what is recommended, or nobody could judge
	replaced                  // with files of another group: those it had are gone
	otherwise                 // yes: the copy was at its best, had another finding, or is ignored
)

// since is what c means for every finding but the one it fires, if it fires one. Only one that
// was told takes the place of the others: one that is no news says nothing new of them.
func (c *judged) since(fires, told bool) comeback {
	switch a := wire.Action(c.Release.Action); {
	case told, c.Ignored, a == wire.ActionNoneAtBest:
		return otherwise
	case fires:
		return asBefore
	case a == "", c.NoFile:
		return replaced
	}
	return asBefore
}

// gateCopy tells c's finding when it fires and resolves every other open
// one of c. It reports whether it forfeited a new one.
func (t *Tables) gateCopy(tx *store.Tx, c *judged, now store.Millis) (forfeit bool, err error) {
	firing, told := "", false
	if class, ok := classOf(&c.Release); ok && !c.Ignored {
		rel := c.Release
		rel.Class = class
		firing = rel.Finding()
		wrote, aerr := t.announce(tx, firing, &rel, c, now)
		if aerr != nil {
			return false, aerr
		}
		forfeit, told = wrote && c.Baseline, wrote && !c.Baseline
	}
	resolved, err := store.All(tx.Read(), scanTold, `update alerts set resolved_at = ?
		where al_id = ? and arr = ? and finding <> ? and resolved_at = 0 and not forfeited
		returning finding, facts, announced_at, resolved_at`,
		now, c.Release.AniListID, c.Release.Arr, firing)
	if len(resolved) > 0 {
		tx.Changed(store.TopicFinding)
	}
	if next := c.since(firing != "", told); err == nil && next > asBefore {
		_, err = tx.Exec("update alerts set again = ? where al_id = ? and arr = ? and finding <> ? and again < ?", next, c.Release.AniListID, c.Release.Arr, firing, next)
	}
	for i := range resolved {
		resolved[i].tell(tx.Log(), "finding.release.resolved", false)
	}
	return forfeit, err
}

// announce writes rel, whose id is finding, when it is news: the ledger does not
// have it, or what was so since makes it news. It reports whether it wrote.
// Of any other one only what the copy holds and how it was judged is written anew,
// which are no labels.
func (*Tables) announce(tx *store.Tx, finding string, rel *Release, c *judged, now store.Millis) (bool, error) {
	var again comeback
	was, known, err := store.One(tx.Read(), func(scan store.Scan) (Told, error) {
		return scanTold(func(to ...any) error { return scan(append(to, &again)...) })
	}, "select finding, facts, announced_at, resolved_at, again from alerts where finding = ?", finding)
	if err != nil {
		return false, err
	}
	sameFiles := slices.Equal(was.HeldGroups, rel.HeldGroups)
	if known && (again == asBefore || again == replaced && sameFiles) {
		rel.Match.Codec, rel.Match.Reason = was.Match.Codec, was.Match.Reason // what it recommends is the same
		if again == asBefore && sameFiles && reflect.DeepEqual(was.Match, rel.Match) {
			return false, nil
		}
		was.HeldGroups, was.Match = rel.HeldGroups, rel.Match
		_, err = tx.Exec("update alerts set facts = ?, again = 0 where finding = ?", store.JSON(&was.Release), finding)
		return false, err
	}
	if known && c.Baseline { // what the first check after a new start finds is no news either
		return false, nil
	}
	releases := slices.Compact(slices.Sorted(slices.Values(rel.Releases)))
	if c.Baseline {
		_, err = tx.Exec("insert into alerts (finding, al_id, arr, releases, facts, forfeited) values (?, ?, ?, ?, ?, 1)",
			finding, rel.AniListID, rel.Arr, store.JSON(releases), store.JSON(rel))
		return true, err
	}
	if err := c.details(rel); err != nil {
		return false, err
	}
	if _, err := tx.ExecFor([]string{store.TopicFinding}, `insert into alerts (finding, al_id, arr, releases, facts, announced_at) values (?, ?, ?, ?, ?, ?)
		on conflict do update set releases = excluded.releases, facts = excluded.facts, announced_at = excluded.announced_at,
			resolved_at = 0, gone_at = 0, forfeited = 0, again = 0`,
		finding, rel.AniListID, rel.Arr, store.JSON(releases), store.JSON(rel), now); err != nil {
		return false, err
	}
	t := Told{ID: finding, Release: *rel}
	t.tell(tx.Log(), "finding.release.exported", true)
	return true, nil
}

// Repeat writes each finding that is still open again, as alerts/logql.yaml hears of it for as
// long as a line of it lies in its range.
func (*Tables) Repeat(r *store.ReadTx, now time.Time) error {
	open, err := store.All(r, scanTold, selectTold+"and resolved_at = 0 order by announced_at, finding")
	if err != nil {
		return err
	}
	for i := range open {
		open[i].tell(slog.Default(), "finding.release.stands", true, "stood_seconds", int64(now.Sub(open[i].AnnouncedAt).Seconds()))
	}
	return nil
}

// MarkGone sets gone_at to now on every finding all of whose releases gone
// reports gone, and clears it on every other, deleting nothing. Only the
// publish of a full check whose SeaDex fetch completed calls it, before its
// Gate.
func (*Tables) MarkGone(tx *store.Tx, gone inputs.Gone, now time.Time) error {
	type marked struct {
		finding string
		gone    bool
	}
	var changed []marked
	err := store.Each(tx.Read(), func(scan store.Scan) error {
		var m marked
		var releases []string
		var was bool
		if err := scan(&m.finding, store.JSON(&releases), &was); err != nil {
			return err
		}
		if m.gone = allGone(gone, releases); m.gone != was {
			changed = append(changed, m)
		}
		return nil
	}, "select finding, releases, gone_at > 0 from alerts")
	if err != nil {
		return err
	}
	for _, m := range changed {
		at := store.Millis(0)
		if m.gone {
			at = store.MillisOf(now)
		}
		if _, err := tx.Exec("update alerts set gone_at = ? where finding = ?", at, m.finding); err != nil {
			return err
		}
	}
	return nil
}

// allGone is false for a finding naming no release: nothing decides it gone.
func allGone(gone inputs.Gone, releases []string) bool {
	return len(releases) > 0 && !slices.ContainsFunc(releases, func(r string) bool { return !gone.Has(r) })
}

// tell writes a line of the finding, which is open or over, into log: what names its series, and
// what somebody needs to get the release. The fields are the same in each of its lines but for
// standing, since a rule in alerts/logql.yaml that groups by them takes another set for another
// finding.
func (t *Told) tell(log *slog.Logger, line string, open bool, more ...any) {
	level, standing := slog.LevelInfo, 0
	if open {
		standing = 1
		if t.Class == betterRelease { // somebody can get it, and the others are to be looked at
			level = slog.LevelWarn
		}
	}
	l := t.labels(t.ID)
	log.Log(context.Background(), level, line, append([]any{
		"class", l.Class, "al_id", l.AniListID, "arr", l.Arr, "season", l.Season, "finding_id", l.Finding, "standing", standing,
		"title", logattr.Text(t.Title), "recommended_group", logattr.Text(t.RecommendedGroup), "held_groups", logattr.Texts(t.HeldGroups),
		"seadex_tags", l.SeadexTags, "info_hash", seadex.ValidInfoHash(t.InfoHash), "cause", l.Cause, "order", l.Order,
		"public_tracker", logattr.Text(t.PublicTracker), "ab_tracker", logattr.Text(t.ABTracker),
		"seadex_url", l.SeadexURL, "arr_url", l.ArrURL, "nyaa_url", l.NyaaURL, "public_url", l.PublicURL, "ab_url", l.ABURL, "entry_url", l.EntryURL,
	}, append(t.Match.lineArgs(t.Action), more...)...)...)
}
