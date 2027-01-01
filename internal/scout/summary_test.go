package scout

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestAnAltsUpgradeIsOptional: SeaDex lists the alt too, so its upgrade is counted apart.
func TestAnAltsUpgradeIsOptional(t *testing.T) {
	var s standing
	for _, c := range []struct {
		verdict wire.Verdict
		action  wire.Action
	}{
		{wire.VerdictHaveUnlisted, wire.ActionBetterRelease},
		{wire.VerdictHaveOlderRevision, wire.ActionNewerRevision},
		{wire.VerdictHaveAlt, wire.ActionBetterRelease},
		{wire.VerdictHaveUnlisted, wire.ActionMixedGroupManual},
		{wire.VerdictHaveBest, wire.ActionTheoreticalBest},
	} {
		s.todo(&view.Copy{Judged: view.Judged{Verdict: string(c.verdict), Action: string(c.action)}})
	}
	if s.upgrades != 2 || s.optional != 1 || s.manual != 1 {
		t.Errorf("%d upgrades, %d optional and %d to look at, want 2, 1 and 1", s.upgrades, s.optional, s.manual)
	}
}

// TestATitleIsAsGoodAsItsWorstCopy: one copy below an alt keeps a title out of both counts.
func TestATitleIsAsGoodAsItsWorstCopy(t *testing.T) {
	s := standing{verdicts: map[wire.Verdict]int{}, titles: map[title]titleStanding{}}
	for item, verdicts := range [][]wire.Verdict{
		{wire.VerdictHaveBest, wire.VerdictNoFile},
		{wire.VerdictHaveBest, wire.VerdictHaveAlt},
		{wire.VerdictHaveAlt},
		{wire.VerdictHaveBest, wire.VerdictHaveAlt, wire.VerdictHaveUnlisted},
		{wire.VerdictNoFile},
		{wire.VerdictNotOnSeaDex},
	} {
		for i, v := range verdicts {
			s.count(view.Key{Arr: "sonarr", AniListID: 10*item + i}, &view.Copy{Item: item, Judged: view.Judged{Verdict: string(v)}})
		}
	}
	if listed, best, bestOrAlt := s.all(); listed != 5 || best != 1 || bestOrAlt != 3 {
		t.Errorf("%d titles that SeaDex lists, %d at the best and %d at the best or an alt, want 5, 1 and 3", listed, best, bestOrAlt)
	}
}
