package scout

import (
	"slices"

	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// standing is how the library stands: the copies at each judgement, what the copies of each
// title say together, and what there is to do.
type standing struct {
	verdicts                   map[wire.Verdict]int
	titles                     map[title]titleStanding
	upgrades, optional, manual int
}

type title struct {
	arr  string
	item int
}

// titleStanding says which of its copies' judgements a title has, and whether SeaDex lists it.
type titleStanding struct{ best, alt, less, listed bool }

// count adds c, the copy k. A title without a file, and one that is not compared, is
// neither at the best nor below it.
func (s *standing) count(k view.Key, c *view.Copy) {
	verdict := wire.Verdict(c.Judged.Verdict)
	s.verdicts[verdict]++
	of := title{k.Arr, c.Item}
	is := s.titles[of]
	switch verdict {
	case wire.VerdictHaveBest:
		is.best = true
	case wire.VerdictHaveAlt:
		is.alt = true
	case wire.VerdictHaveOlderRevision, wire.VerdictHaveUnlisted, wire.VerdictUnverified:
		is.less = true
	default:
	}
	is.listed = is.listed || verdict != wire.VerdictNotOnSeaDex
	s.titles[of] = is
}

// todo adds what the owner has to do for c.
func (s *standing) todo(c *view.Copy) {
	switch wire.Action(c.Judged.Action) {
	case wire.ActionBetterRelease:
		if wire.Verdict(c.Judged.Verdict) == wire.VerdictHaveAlt {
			s.optional++
			return
		}
		s.upgrades++
	case wire.ActionNewerRevision:
		s.upgrades++
	case wire.ActionMixedGroupManual, wire.ActionUnverifiable:
		s.manual++
	default:
	}
}

// all counts the titles that SeaDex lists, those of which nothing is worse than the best
// release, and those of which nothing is worse than an alt.
func (s *standing) all() (listed, best, bestOrAlt int) {
	for _, is := range s.titles {
		if is.listed {
			listed++
		}
		if is.less || !is.best && !is.alt {
			continue
		}
		bestOrAlt++
		if !is.alt {
			best++
		}
	}
	return listed, best, bestOrAlt
}

// stand is how the library stands once tx, the end of a check, is saved. What the
// owner dismissed or ignored is nothing to do.
func (s *StoreState) stand(tx *store.Tx) (*standing, error) {
	dismissed, err := s.t.Triage.Dismissals(tx.Read())
	if err != nil {
		return nil, err
	}
	ignore, err := s.IgnoreSet(tx)
	if err != nil {
		return nil, err
	}
	now := &standing{verdicts: map[wire.Verdict]int{}, titles: map[title]titleStanding{}}
	return now, s.t.View.Each(tx.Read(), func(k view.Key, c *view.Copy) bool {
		if c.Shape == view.ShapeHidden {
			return true
		}
		now.count(k, c)
		_, ignored := ignore[k.AniListID]
		if _, done := dismissed[k]; !done && !ignored {
			now.todo(c)
		}
		return true
	})
}

func (s *standing) forLine() *passes.Standing {
	return &passes.Standing{Findings: s.upgrades + s.optional + s.manual, ManualReview: s.manual, Upgrades: s.upgrades, OptionalUpgrades: s.optional}
}

// Standing is what there is to do as tx has the library, for the line of a check that ended without
// saving any judgement of its own.
func (s *StoreState) Standing(tx *store.Tx) (*passes.Standing, error) {
	now, err := s.stand(tx)
	if err != nil {
		return nil, err
	}
	return now.forLine(), nil
}

// sumUp puts how the library stands into the finish of att, and after a full check into the
// day's summary.
func (s *StoreState) sumUp(tx *store.Tx, att *State) error {
	now, err := s.stand(tx)
	if err != nil {
		return err
	}
	att.Finish.Standing = now.forLine()
	if att.Judgement == nil || att.Run.Kind != passes.KindFull {
		return nil
	}
	return s.summarize(tx, att, now)
}

// summarize queues the line with how the library stands once tx, a full check that
// compared something, is saved, with what each feed offers.
func (s *StoreState) summarize(tx *store.Tx, att *State, now *standing) error {
	var titles inputs.LibraryChange
	items := itemsByArr(&att.Library)
	for _, arr := range libraryArrs(items) {
		if slices.Contains(att.SkippedArrs, arr) {
			continue
		}
		c, err := s.t.Inputs.SumLibrary(tx, arr, items[arr])
		if err != nil {
			return err
		}
		titles.Added, titles.Removed, titles.Changed = titles.Added+c.Added, titles.Removed+c.Removed, titles.Changed+c.Changed
	}
	var args []any
	for _, v := range wire.Verdict("").Values() {
		args = append(args, v, now.verdicts[wire.Verdict(v)])
	}
	unmapped := 0
	for _, n := range att.Unmapped {
		unmapped += n
	}
	feed := &att.Finish.Feed
	listed, best, bestOrAlt := now.all()
	tx.Log().Info("library.summary.counted", append(args,
		"anime", len(now.titles), "with_entry", listed, "all_best", best, "all_best_or_alt", bestOrAlt,
		"upgrades", now.upgrades, "optional_upgrades", now.optional, "manual_review", now.manual,
		"nyaa_feed", feed.PerTracker["nyaa"], "ab_feed", feed.PerTracker["ab"], "ab_held", feed.HeldAB,
		"mapped", att.Mapped, "unmapped", unmapped,
		"sonarr_mapped", att.MappedIn[library.ArrSonarr], "sonarr_unmapped", att.Unmapped[library.ArrSonarr],
		"radarr_mapped", att.MappedIn[library.ArrRadarr], "radarr_unmapped", att.Unmapped[library.ArrRadarr],
		"added", titles.Added, "removed", titles.Removed, "changed", titles.Changed)...)
	return nil
}
