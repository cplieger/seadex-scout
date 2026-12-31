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
