package healthstate_test

import (
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

func TestUnconfigure(t *testing.T) {
	t.Run("a component's facts go and another's stay", func(t *testing.T) {
		f := openStore(t)
		f.observeArr(t, "radarr", walkFailed, &refused, t0)
		f.observeArr(t, "sonarr", walkFailed, &refused, t0)
		before := storetest.Rev(t, f.st)
		storetest.Write(t, f.st, func(tx *store.Tx) error {
			return f.h.Unconfigure(tx, []string{radarrWalk}, t0.Add(time.Hour))
		})
		if _, found := f.condition(t, radarrWalk, t0); found {
			t.Error("radarr's condition survived Unconfigure")
		}
		if facts := f.arrFacts(t, "radarr"); facts.Configured {
			t.Errorf("radarr's facts survived Unconfigure: %+v", facts)
		}
		if c, found := f.condition(t, sonarrWalk, t0); !found || c.Verdict.State != healthstate.Failing {
			t.Errorf("sonarr's condition = %+v (found %t), want it untouched", c, found)
		}
		if rev := storetest.Rev(t, f.st); rev == before {
			t.Error("an open page does not hear of it")
		}
	})

	t.Run("a component with no facts is a no-op", func(t *testing.T) {
		f := openStore(t)
		before := storetest.Rev(t, f.st)
		storetest.Write(t, f.st, func(tx *store.Tx) error {
			return f.h.Unconfigure(tx, []string{healthstate.ComponentID(healthstate.KindProwlarr, "ab")}, t0)
		})
		if rev := storetest.Rev(t, f.st); rev != before {
			t.Errorf("Unconfigure of nothing moved the revision %d to %d", before, rev)
		}
	})
}
