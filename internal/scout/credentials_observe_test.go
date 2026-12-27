package scout

import (
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// fakeScopeCalls is a ScopeCallSource answering fixed facts.
type fakeScopeCalls struct {
	facts map[string]indexer.ScopeFacts
}

func (f *fakeScopeCalls) Snapshot() map[string]indexer.ScopeFacts { return f.facts }

func observingScout(t *testing.T, st StateStore, son arrwalk.SonarrPass, calls ScopeCallSource, abPasskey bool, now time.Time) *Scout {
	t.Helper()
	cfg := &indexer.UpstreamConfig{}
	if abPasskey {
		cfg.ABPasskey = "pk"
	}
	return New(&Deps{
		Logger:  scoutTestLogger(),
		Store:   st,
		Library: arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{son}, Logger: scoutTestLogger()}),
		Mapping: refusedReleaseMapLoader(t, scoutTestLogger()),
		SeaDex:  &fakeSeaDex{entries: []seadex.Entry{{AniListID: 154587}}},
		Calls:   calls,
		Indexer: func() *indexer.UpstreamConfig { return cfg },
		Now:     func() time.Time { return now },
	})
}

func TestPassObservesProwlarrScopes(t *testing.T) {
	sent := time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)
	now := sent.Add(5 * time.Minute)
	calls := &fakeScopeCalls{
		facts: map[string]indexer.ScopeFacts{
			"nyaa": {
				LastAt: sent, Failures: map[string]int{indexer.ClassCredentials: 2}, LastClass: indexer.ClassCredentials,
				LastError: "status 401", Successes: 3, Latency: 120 * time.Millisecond, Observed: true,
			},
		},
	}
	son := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}}}
	fs := &fakeStore{}
	timerPass(t.Context(), observingScout(t, fs, son, calls, false, now))
	got := fs.st.Observed

	want := map[string]healthstate.ProwlarrFacts{
		"nyaa": {
			LastAt: sent, Failures: map[string]int{indexer.ClassCredentials: 2}, LastClass: indexer.ClassCredentials,
			LastError: "status 401", Successes: 3, Latency: 120 * time.Millisecond,
			Configured: true, Observed: true,
		},
		"ab": {},
	}
	if len(got.Prowlarr) != len(want) {
		t.Fatalf("Observed.Prowlarr = %+v, want every scope: %+v", got.Prowlarr, want)
	}
	for scope, w := range want {
		g := got.Prowlarr[scope]
		if !g.LastAt.Equal(w.LastAt) || g.LastClass != w.LastClass || g.LastError != w.LastError || g.Successes != w.Successes ||
			g.Latency != w.Latency || g.Configured != w.Configured || g.Observed != w.Observed ||
			len(g.Failures) != len(w.Failures) || g.Failures[indexer.ClassCredentials] != w.Failures[indexer.ClassCredentials] {
			t.Errorf("Observed.Prowlarr[%s] = %+v, want %+v (ab is not configured without its passkey)", scope, g, w)
		}
	}
}

// saveIndexer stores ix as st's Indexer part, with no save hook.
func saveIndexer(t *testing.T, st *StoreState, ix *settings.Indexer) {
	t.Helper()
	bindNoHooks(st)
	err := st.db.Write(t.Context(), settings.OpSave, func(tx *store.Tx) error {
		m, err := st.t.Settings.Meta(tx.Read(), settings.PartIndexer)
		if err != nil {
			return err
		}
		_, err = st.t.Settings.Apply(tx, ix, m.Version, time.Now())
		return err
	})
	if err != nil {
		t.Fatalf("saving the indexer: %v", err)
	}
}

func condition(t *testing.T, st *StoreState, id string) healthstate.Verdict {
	t.Helper()
	var c healthstate.Condition
	err := st.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) { c, _, err = st.t.Health.Condition(r, id); return err })
	if err != nil {
		t.Fatal(err)
	}
	return c.Verdict
}

func TestPublishWritesProwlarr(t *testing.T) {
	at := time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)
	nyaa := healthstate.ComponentID(healthstate.KindProwlarr, "nyaa")
	ab := healthstate.ComponentID(healthstate.KindProwlarr, "ab")
	failed := healthstate.ProwlarrFacts{
		LastAt: at, Failures: map[string]int{indexer.ClassUnavailable: 1}, LastClass: indexer.ClassUnavailable,
		LastError: "upstream status 503", Configured: true, Observed: true,
	}
	publish := func(t *testing.T, st *StoreState, o Observed) {
		t.Helper()
		if err := st.Save(t.Context(), asLoaded(t, st, &State{Observed: o, KeepInputs: true, Arrs: map[string]healthstate.ArrFacts{}})); err != nil {
			t.Fatal(err)
		}
	}
	newState := func(t *testing.T) *StoreState {
		t.Helper()
		st := newStoreState(t)
		saveIndexer(t, st, &settings.Indexer{NyaaTorznabURL: "http://prowlarr.example.com/1/api", ABTorznabURL: "http://prowlarr.example.com/2/api"})
		return st
	}

	t.Run("a transient failure is Degraded, then OK on the next good pass", func(t *testing.T) {
		st := newState(t)
		publish(t, st, Observed{At: at, Prowlarr: map[string]healthstate.ProwlarrFacts{"nyaa": failed}})
		if got := condition(t, st, nyaa); got.State != healthstate.Degraded {
			t.Errorf("after a 503, %s = %+v, want Degraded", nyaa, got)
		}
		good := failed
		good.LastAt, good.LastClass, good.LastError, good.Successes = at.Add(time.Hour), "", "", 1
		publish(t, st, Observed{At: at.Add(time.Hour), Prowlarr: map[string]healthstate.ProwlarrFacts{"nyaa": good}})
		if got := condition(t, st, nyaa); got.State != healthstate.OK {
			t.Errorf("after a good call, %s = %+v, want OK", nyaa, got)
		}
	})

	t.Run("an AnimeBytes scope without its passkey is Not configured", func(t *testing.T) {
		st := newState(t)
		publish(t, st, Observed{At: at, Prowlarr: map[string]healthstate.ProwlarrFacts{"ab": {Observed: true}, "nyaa": {Configured: true}}})
		if got := condition(t, st, ab); got.State != healthstate.NotConfigured {
			t.Errorf("%s = %+v, want Not configured", ab, got)
		}
	})

	t.Run("a scope with no Torznab URL is not written", func(t *testing.T) {
		st := newStoreState(t)
		saveIndexer(t, st, &settings.Indexer{NyaaTorznabURL: "http://prowlarr.example.com/1/api"})
		publish(t, st, Observed{At: at, Prowlarr: map[string]healthstate.ProwlarrFacts{"ab": {Configured: true, Observed: true}, "nyaa": failed}})
		if got := condition(t, st, ab); got.State != "" {
			t.Errorf("%s = %+v, want no condition for a scope the settings do not set", ab, got)
		}
	})
}

// saveConnections stores c as st's Connections part over whatever it held.
func saveConnections(t *testing.T, st *StoreState, c *settings.Connections) {
	t.Helper()
	bindNoHooks(st)
	err := st.db.Write(t.Context(), settings.OpSave, func(tx *store.Tx) error {
		m, err := st.t.Settings.Meta(tx.Read(), settings.PartConnections)
		if err != nil {
			return err
		}
		_, err = st.t.Settings.Apply(tx, c, m.Version, time.Now())
		return err
	})
	if err != nil {
		t.Fatalf("saving the connections: %v", err)
	}
}

// feedOn is an Indexer configuration with the Nyaa scope on, the feed a
// test's Deps.Feed serves.
func feedOn() *indexer.UpstreamConfig {
	return &indexer.UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"}
}
