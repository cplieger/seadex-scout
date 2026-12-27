package healthstate_test

import (
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
)

func TestUnconfigure(t *testing.T) {
	t.Run("a Failing component's rows go and its episode ends in the same write", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeArr(t, "radarr", walkFailed, refused, t0)
		f.observeArr(t, "sonarr", walkFailed, refused, t0)
		at := t0.Add(time.Hour)
		seq := f.write(t, func(tx *store.Tx) error {
			return f.h.Unconfigure(tx, []string{radarrWalk}, at)
		})
		if _, found := f.condition(t, radarrWalk); found {
			t.Error("radarr's condition survived Unconfigure")
		}
		var facts healthstate.ArrFacts
		f.read(t, func(r *bolttable.ReadTx) error {
			var err error
			facts, err = f.h.ArrFacts(r, "radarr")
			return err
		})
		if facts.Configured {
			t.Errorf("radarr's observation survived Unconfigure: %+v", facts)
		}
		eps := f.episodes(t, radarrWalk)
		if len(eps) != 1 || !eps[0].Ended.Equal(at) || eps[0].Seq != seq || seq == 0 {
			t.Errorf("radarr episodes = %+v, want one ended at %v in seq %d", eps, at, seq)
		}
		if c, found := f.condition(t, sonarrWalk); !found || c.Verdict.State != healthstate.Failing {
			t.Errorf("sonarr's condition = %+v (found %t), want it untouched", c, found)
		}
		if eps := f.episodes(t, sonarrWalk); len(eps) != 1 || !eps[0].Ended.IsZero() {
			t.Errorf("sonarr episodes = %+v, want its episode still open", eps)
		}
	})

	t.Run("an OK component loses its rows and gains no episode", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeArr(t, "radarr", walkOK, noFailure, t0)
		f.write(t, func(tx *store.Tx) error { return f.h.Unconfigure(tx, []string{radarrWalk}, t0) })
		if _, found := f.condition(t, radarrWalk); found {
			t.Error("radarr's condition survived Unconfigure")
		}
		if eps := f.episodes(t, radarrWalk); len(eps) != 0 {
			t.Errorf("episodes = %+v, want none", eps)
		}
	})

	t.Run("a component with no rows is a no-op", func(t *testing.T) {
		f := openStore(t, store.Options{})
		seq := f.write(t, func(tx *store.Tx) error {
			return f.h.Unconfigure(tx, []string{healthstate.ComponentID(healthstate.KindProwlarr, "ab")}, t0)
		})
		if seq != 0 {
			t.Errorf("Unconfigure of nothing stamped seq %d", seq)
		}
	})
}
