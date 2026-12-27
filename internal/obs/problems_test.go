package obs_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/obs"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

var at = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

func cond(kind healthstate.Kind, arr string, v healthstate.Verdict) healthstate.Condition {
	return healthstate.Condition{ID: healthstate.ComponentID(kind, arr), Arr: arr, Verdict: v, Since: at}
}

func fault(condition string) obs.Problem {
	return obs.Problem{Class: "fault", Condition: condition}
}

func TestProblemsSeeding(t *testing.T) {
	known, active := obs.Problems(&obs.Inputs{Arrs: []string{"sonarr", "radarr"}})
	if len(active) != 0 {
		t.Errorf("active with no stored condition = %+v, want none", active)
	}
	want := []obs.Problem{
		fault("pass_failed"), fault("no_feed_key"),
		fault("store_corrupt"),
		{Class: "fault", Condition: "walk_failed", Arr: "sonarr"},
		{Class: "fault", Condition: "walk_failed", Arr: "radarr"},
		{Class: "upstream", Condition: string(degradation.SeaDexUnreachable)},
		{Class: "upstream", Condition: string(degradation.SeaDexWindowOversize)},
		{Class: "upstream", Condition: string(degradation.SeaDexCatalogueFetchFailing)},
		{Class: "upstream", Condition: string(degradation.AniListLookupsFailing)},
		{Class: "upstream", Condition: string(degradation.MappingStale)},
		{Class: "library", Condition: string(degradation.LibraryWalkPartial), Arr: "sonarr"},
		{Class: "library", Condition: string(degradation.LibraryWalkEmpty), Arr: "sonarr"},
		{Class: "library", Condition: string(degradation.LibraryWalkPartial), Arr: "radarr"},
		{Class: "library", Condition: string(degradation.LibraryWalkEmpty), Arr: "radarr"},
	}
	for _, p := range want {
		if !slices.Contains(known, p) {
			t.Errorf("known lacks %+v", p)
		}
	}
	if slices.Contains(known, fault("listener_failed")) {
		t.Error("known holds listener_failed, a series no scrape can read at 1")
	}
	if slices.Contains(known, fault("credential_disabled")) {
		t.Error("known holds credential_disabled, which a turned-off key's secret series carries")
	}
	var secrets []string
	for _, p := range known {
		if p.Secret != "" {
			secrets = append(secrets, p.Secret)
			if p.Class != "fault" || p.Condition != "secret_rejected" {
				t.Errorf("secret combination %+v, want fault secret_rejected", p)
			}
		}
	}
	var names []string
	for _, n := range settings.SecretNames() {
		names = append(names, string(n))
	}
	if !slices.Equal(secrets, names) {
		t.Errorf("seeded secrets = %v, want every secret setting's name %v", secrets, names)
	}
}

// TestProblemsFromFailingStates runs healthstate's own rules, so each
// Failing state of a component maps to the series its alert rule reads.
func TestProblemsFromFailingStates(t *testing.T) {
	esc := degradation.ReconcileEscalationThreshold
	for name, tc := range map[string]struct {
		c    healthstate.Condition
		want []obs.Problem
	}{
		"a failed pass": {
			c:    cond(healthstate.KindScout, "", healthstate.Scout(healthstate.ScoutFacts{Now: at, Started: at, LastRun: healthstate.RunFailed})),
			want: []obs.Problem{fault("pass_failed")},
		},
		"a passed deadline is the clock series' alone": {
			c: cond(healthstate.KindScout, "", healthstate.Scout(healthstate.ScoutFacts{Now: at, Started: at, Deadline: at.Add(-time.Minute)})),
		},
		"a stale full check is the clock series' alone": {
			c: cond(healthstate.KindScout, "", healthstate.Scout(healthstate.ScoutFacts{Now: at, Started: at.Add(-73 * time.Hour), LastRun: healthstate.RunOK})),
		},
		"a failed walk": {
			c:    cond(healthstate.KindArr, "sonarr", healthstate.Arr(healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed})),
			want: []obs.Problem{{Class: "fault", Condition: "walk_failed", Arr: "sonarr"}},
		},
		"an escalated empty walk": {
			c:    cond(healthstate.KindArr, "sonarr", healthstate.Arr(healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkEmpty, EmptyStreak: esc})),
			want: []obs.Problem{{Class: "library", Condition: "library-walk-empty", Arr: "sonarr"}},
		},
		"an escalated partial walk": {
			c:    cond(healthstate.KindArr, "radarr", healthstate.Arr(healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkPartial, PartialStreak: esc})),
			want: []obs.Problem{{Class: "library", Condition: "library-walk-partial", Arr: "radarr"}},
		},
		"a first empty walk is Degraded": {
			c: cond(healthstate.KindArr, "sonarr", healthstate.Arr(healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkEmpty, EmptyStreak: 1})),
		},
		"SeaDex unreachable": {
			c:    cond(healthstate.KindSeaDex, "", healthstate.SeaDex(healthstate.SeaDexFacts{Observed: true, Unreachable: true, UnreachableEscalated: true})),
			want: []obs.Problem{{Class: "upstream", Condition: "seadex-unreachable"}},
		},
		"SeaDex window oversize": {
			c:    cond(healthstate.KindSeaDex, "", healthstate.SeaDex(healthstate.SeaDexFacts{Observed: true, Oversize: true, OversizeEscalated: true})),
			want: []obs.Problem{{Class: "upstream", Condition: "seadex-window-oversize"}},
		},
		"SeaDex catalogue failing": {
			c:    cond(healthstate.KindSeaDex, "", healthstate.SeaDex(healthstate.SeaDexFacts{Observed: true, CatalogueFailures: esc})),
			want: []obs.Problem{{Class: "upstream", Condition: "seadex-catalogue-fetch-failing"}},
		},
		"AniList lookups failing": {
			c:    cond(healthstate.KindAniList, "", healthstate.AniList(healthstate.AniListFacts{Observed: true, DegradedStreak: esc})),
			want: []obs.Problem{{Class: "upstream", Condition: "anilist-lookups-failing"}},
		},
		"the mapping stale": {
			c:    cond(healthstate.KindMapping, "", healthstate.Mapping(healthstate.MappingFacts{Observed: true, Refused: true})),
			want: []obs.Problem{{Class: "upstream", Condition: "mapping-stale"}},
		},
		"a failed listener is the Down rule's alone": {
			c: cond(healthstate.KindIndexer, "", healthstate.Indexer(healthstate.IndexerFacts{Configured: true, ListenerFailed: true})),
		},
		"no feed key": {
			c:    cond(healthstate.KindIndexer, "", healthstate.Indexer(healthstate.IndexerFacts{Configured: true, NoFeedKey: true})),
			want: []obs.Problem{fault("no_feed_key")},
		},
		"a Prowlarr scope whose key is off is its secret's series alone": {
			c: cond(healthstate.KindProwlarr, "nyaa", healthstate.Verdict{State: healthstate.Failing, Reason: "credential_disabled"}),
		},
		"a key turned off is its secret's series alone": {
			c: cond(healthstate.KindCredentials, "", healthstate.Verdict{State: healthstate.Failing, Reason: "credential_disabled"}),
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := &obs.Inputs{Conditions: []healthstate.Condition{tc.c}}
			known, active := obs.Problems(in)
			if !slices.Equal(active, tc.want) {
				t.Errorf("active = %+v, want %+v", active, tc.want)
			}
			for _, p := range active {
				if !slices.Contains(known, p) {
					t.Errorf("active %+v is not in the known set, so it is not seeded at 0", p)
				}
			}
		})
	}
}

func TestProblemsFromRejectedSecrets(t *testing.T) {
	sonarr := obs.Problem{Class: "fault", Condition: "secret_rejected", Secret: "SONARR_API_KEY"}
	prowlarr := obs.Problem{Class: "fault", Condition: "secret_rejected", Secret: "SEADEX_SCOUT_PROWLARR_KEY"}
	m := obs.New()
	p := newProblemStore(t)
	var off []string
	p.tables.KeysOff = func() []string { return off }
	m.WatchProblems(p.st, p.tables)
	wantProblem(t, m, "no key turned off", sonarr, 0)
	off = []string{"SONARR_API_KEY"}
	wantProblem(t, m, "the Sonarr gate's key turned off", sonarr, 1)
	wantProblem(t, m, "the Sonarr gate's key turned off", prowlarr, 0)
	off = nil
	wantProblem(t, m, "the key in use again", sonarr, 0)

	t.Run("a stored Credentials condition sets no secret series", func(t *testing.T) {
		in := &obs.Inputs{Conditions: []healthstate.Condition{
			cond(healthstate.KindCredentials, "", healthstate.Verdict{State: healthstate.Failing, Reason: "credential_disabled"}),
			cond(healthstate.KindProwlarr, "nyaa", healthstate.Verdict{State: healthstate.Failing, Reason: "credential_disabled"}),
		}}
		if _, active := obs.Problems(in); len(active) != 0 {
			t.Errorf("active = %+v, want none: the gates' reader alone names a turned-off key", active)
		}
	})
}

func TestProblemsFromStoreFacts(t *testing.T) {
	for name, tc := range map[string]struct {
		facts healthstate.StoreFacts
		want  []obs.Problem
	}{
		"healthy":                     {},
		"corrupt":                     {facts: healthstate.StoreFacts{Corrupt: []string{"inputs.library"}}, want: []obs.Problem{fault("store_corrupt")}},
		"a failed backup is Degraded": {facts: healthstate.StoreFacts{BackupFailed: true}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, active := obs.Problems(&obs.Inputs{Store: tc.facts}); !slices.Equal(active, tc.want) {
				t.Errorf("active = %+v, want %+v", active, tc.want)
			}
		})
	}
}

func TestProblemsFromFeedCallers(t *testing.T) {
	sonarr := healthstate.PairID{Class: "tv", KeyID: 7}
	radarr := healthstate.PairID{Class: "movies", EnvKey: true}
	stray := healthstate.PairID{Class: "tv", KeyID: 9}
	in := &obs.Inputs{
		Conditions: []healthstate.Condition{cond(healthstate.KindIndexer, "", healthstate.Verdict{State: healthstate.Failing, Reason: "caller_not_read"})},
		Indexer: healthstate.IndexerDetail{
			Callers: []healthstate.CallerDetail{
				{Arr: "sonarr", Pair: sonarr, State: healthstate.CallerNotRead},
				{Arr: "radarr", Pair: radarr, State: healthstate.CallerWaiting},
			},
			Pairs: []healthstate.PairDetail{{ID: stray, State: healthstate.Failing}},
		},
		KeyNames: map[uint64]string{7: "Sonarr key", 9: "old key"},
	}
	known, active := obs.Problems(in)
	want := []obs.Problem{
		{Class: "feed", Condition: "caller_not_read", Caller: "Sonarr key/tv"},
		{Class: "feed", Condition: "read_gap", Caller: "old key/tv"},
	}
	if !slices.Equal(active, want) {
		t.Errorf("active = %+v, want %+v", active, want)
	}
	for _, p := range []obs.Problem{
		{Class: "feed", Condition: "caller_not_read", Caller: "SEADEX_SCOUT_FEED_KEY/movies"},
		{Class: "feed", Condition: "caller_read_once", Caller: "SEADEX_SCOUT_FEED_KEY/movies"},
		{Class: "feed", Condition: "caller_read_once", Caller: "Sonarr key/tv"},
		{Class: "feed", Condition: "read_gap", Caller: "old key/tv"},
	} {
		if !slices.Contains(known, p) {
			t.Errorf("known lacks %+v", p)
		}
	}

	in.Indexer.Callers[0].State = healthstate.CallerReadOnceOnly
	if _, active := obs.Problems(in); !slices.Contains(active, obs.Problem{Class: "feed", Condition: "caller_read_once", Caller: "Sonarr key/tv"}) {
		t.Errorf("a caller read once only = %+v, want caller_read_once active", active)
	}
}

// problemStore is a store over the tables obs reads. Its writes call no
// record hook: the problem family reads them at each scrape.
type problemStore struct {
	st     *store.Store
	tables *obs.Tables
}

func newProblemStore(t *testing.T) *problemStore {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	p := &problemStore{tables: &obs.Tables{}}
	if p.tables.Health, err = healthstate.Declare(s, func(r *bolttable.ReadTx) (bool, error) {
		sec, err := p.tables.Settings.Security(r)
		return sec.SecondFactorOff, err
	}, func(s string) string { return s }); err != nil {
		t.Fatal(err)
	}
	if p.tables.Settings, err = settings.Declare(s); err != nil {
		t.Fatal(err)
	}
	// A Connections save that turns an arr on re-judges; this store holds no
	// copy.
	p.tables.Settings.Bind(settings.Hooks{Rejudge: func(*store.Tx) (settings.Rejudged, error) { return settings.Rejudged{}, nil }})
	if p.tables.FeedKeys, err = feedkeys.Declare(s); err != nil {
		t.Fatal(err)
	}
	p.st, err = store.Open(filepath.Join(t.TempDir(), "obs.db"), s, store.Options{
		Build: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.st.Close() })
	return p
}

var opObserve = store.Op{Name: "test.observe", Kind: store.KindObserve}

func wantProblem(t *testing.T, m *obs.Metrics, what string, p obs.Problem, want float64) {
	t.Helper()
	v, ok := value(gather(t, m), problem, problemLabels(p))
	if !ok || v != want {
		t.Errorf("%s: %+v = %v (present %t) at the next scrape, want %v", what, p, v, ok, want)
	}
}

func TestProblemSeries(t *testing.T) {
	m := obs.New()
	p := newProblemStore(t)
	var keysOff []string
	p.tables.KeysOff = func() []string { return keysOff }
	m.WatchProblems(p.st, p.tables)
	corrupt := fault("store_corrupt")
	walk := obs.Problem{Class: "fault", Condition: "walk_failed", Arr: "sonarr"}
	fams := gather(t, m)
	if v := mustValue(t, fams, problem, problemLabels(corrupt)); v != 0 {
		t.Errorf("store_corrupt before any fault = %v, want 0", v)
	}
	if v, ok := value(fams, problem, problemLabels(walk)); ok {
		t.Errorf("a walk series for an arr nobody configured = %v, want none", v)
	}

	write := func(fn func(*store.Tx) error) {
		t.Helper()
		if err := p.st.Write(t.Context(), opObserve, fn); err != nil {
			t.Fatal(err)
		}
	}
	failed := arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable}
	write(func(tx *store.Tx) error {
		_, err := p.tables.Health.ObserveArr(tx, "sonarr", healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed}, &failed, at)
		return err
	})
	wantProblem(t, m, "a failed walk", walk, 1)
	write(func(tx *store.Tx) error {
		_, err := p.tables.Health.ObserveArr(tx, "sonarr", healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkComplete}, nil, at.Add(time.Hour))
		return err
	})
	wantProblem(t, m, "a complete walk", walk, 0)

	secret := obs.Problem{Class: "fault", Condition: "secret_rejected", Secret: "SEADEX_SCOUT_PROWLARR_KEY"}
	keysOff = []string{"SEADEX_SCOUT_PROWLARR_KEY"}
	wantProblem(t, m, "a turned-off key", secret, 1)
	keysOff = nil
	wantProblem(t, m, "the key in use again", secret, 0)
}

func TestProblemsReadFeedKeyNames(t *testing.T) {
	p := newProblemStore(t)
	err := p.st.Write(t.Context(), opObserve, func(tx *store.Tx) error {
		_, err := p.tables.FeedKeys.Create(tx, &feedkeys.New{Name: "Sonarr key", Prefix: "ab", Suffix: "yz", Hash: []byte("hash-1")}, at)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var in *obs.Inputs
	err = p.st.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		in, err = p.tables.Read(r)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := in.KeyNames; len(got) != 1 || got[1] != "Sonarr key" {
		t.Errorf("key names = %v, want key 1 named Sonarr key", got)
	}
}

func TestScrapeHoldsNoReadFamilies(t *testing.T) {
	m := obs.New()
	p := newProblemStore(t)
	m.WatchProblems(p.st, p.tables)
	err := p.st.Write(t.Context(), opObserve, func(tx *store.Tx) error {
		if _, err := p.tables.Settings.Apply(tx, &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:8989", Enabled: true}}, 0, at); err != nil {
			return err
		}
		cut := healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkPartial, PartialStreak: degradation.ReconcileEscalationThreshold}
		if _, err := p.tables.Health.ObserveArr(tx, "sonarr", cut, nil, at); err != nil {
			return err
		}
		failed := healthstate.SeaDexFacts{Observed: true, Fetched: true, LastFailed: true, CatalogueFailures: degradation.ReconcileEscalationThreshold}
		_, err := p.tables.Health.ObserveSeaDex(tx, failed, at)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	fams := gather(t, m)
	for name := range fams {
		if strings.HasPrefix(name, "seadex_scout_read_") {
			t.Errorf("/metrics serves %s, want no read-state family", name)
		}
	}
	for _, c := range []obs.Problem{
		{Class: "library", Condition: string(degradation.LibraryWalkPartial), Arr: "sonarr"},
		{Class: "upstream", Condition: string(degradation.SeaDexCatalogueFetchFailing)},
	} {
		if v := mustValue(t, fams, problem, problemLabels(c)); v != 1 {
			t.Errorf("%+v = %v after its failure, want 1", c, v)
		}
	}
}

func TestFailedReadServesTheLastRun(t *testing.T) {
	m := obs.New()
	p := newProblemStore(t)
	m.WatchProblems(p.st, p.tables)
	walk := obs.Problem{Class: "fault", Condition: "walk_failed", Arr: "sonarr"}
	err := p.st.Write(t.Context(), opObserve, func(tx *store.Tx) error {
		if _, err := p.tables.Settings.Apply(tx, &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:8989", Enabled: true}}, 0, at); err != nil {
			return err
		}
		_, err := p.tables.Health.ObserveArr(tx, "sonarr", healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed}, nil, at)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if v := mustValue(t, gather(t, m), problem, problemLabels(walk)); v != 1 {
		t.Fatalf("%+v after a good read = %v, want 1", walk, v)
	}
	if err := p.st.Close(); err != nil {
		t.Fatal(err)
	}
	if got := mustValue(t, gather(t, m), problem, problemLabels(walk)); got != 1 {
		t.Errorf("%+v after a failed read = %v, want the good read's 1", walk, got)
	}
}

func TestProblemSeriesDropAnUndeclaredSecret(t *testing.T) {
	m := obs.New()
	p := newProblemStore(t)
	p.tables.KeysOff = func() []string { return []string{"NOT_A_SECRET"} }
	m.WatchProblems(p.st, p.tables)
	fams, err := m.Gather(t.Context())
	if err == nil {
		t.Error("Gather reported no dropped sample for a secret outside settings.SecretNames")
	}
	byName := map[string]measure.Family{}
	for _, f := range fams {
		byName[f.Name] = f
	}
	stray := obs.Problem{Class: "fault", Condition: "secret_rejected", Secret: "NOT_A_SECRET"}
	if v, ok := value(byName, problem, problemLabels(stray)); ok {
		t.Errorf("%+v served at %v, want it dropped", stray, v)
	}
	if v := mustValue(t, byName, problem, problemLabels(fault("store_corrupt"))); v != 0 {
		t.Errorf("store_corrupt = %v beside the dropped sample, want 0", v)
	}
}
