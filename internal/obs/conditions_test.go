package obs_test

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/apptest/alertrules"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/go/sqlitestore"
	sqltest "github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/obs"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/signin"
	"github.com/cplieger/seadex-scout/internal/status"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

var at = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

func cond(kind healthstate.Kind, arr string, v healthstate.Verdict) healthstate.Condition {
	return healthstate.Condition{ID: healthstate.ComponentID(kind, arr), Arr: arr, Verdict: v, Since: at}
}

// clocked is the verdict of a rule that also answers when its clock ran out.
func clocked(v healthstate.Verdict, _ time.Time) healthstate.Verdict { return v }

// series is one series of the condition family.
type series struct{ Code, ID string }

// split is the condition family over in, and those of it that are active.
func split(in *obs.Inputs) (known, active []series) {
	for _, s := range obs.Conditions(in) {
		known = append(known, series{s.Code, s.ID})
		if s.Active {
			active = append(active, series{s.Code, s.ID})
		}
	}
	return known, active
}

func plain(code string) series { return series{Code: code} }

// TestEachSectionHasASeries: a setting that is not valid is another alert where it lets nobody in.
func TestEachSectionHasASeries(t *testing.T) {
	names := append(settings.New(sealed.NewEphemeral()).All.Names(), signin.SectionNames()...)
	known, active := split(&obs.Inputs{Store: []health.Condition{{Code: "settings_invalid", ID: "factors", Level: health.LevelProblem, Since: at}}})
	var seeded []string
	for _, s := range known {
		if s.Code == "settings_invalid" {
			seeded = append(seeded, s.ID)
		}
	}
	slices.Sort(names)
	if !slices.Equal(seeded, names) {
		t.Errorf("the sections with a series are %q, want %q", seeded, names)
	}
	if want := []series{{Code: "settings_invalid", ID: "factors"}}; !slices.Equal(active, want) {
		t.Errorf("active = %+v, want %+v", active, want)
	}
}

func TestConditionsSeeding(t *testing.T) {
	known, active := split(&obs.Inputs{Arrs: []string{"sonarr", "radarr"}})
	if len(active) != 0 {
		t.Errorf("active with no stored condition = %+v, want none", active)
	}
	want := []series{
		plain("pass_failed"), plain("no_feed_key"),
		plain("store_damaged"),
		{Code: "walk_failed", ID: "sonarr"},
		{Code: "walk_failed", ID: "radarr"},
		{Code: string(degradation.SeaDexUnreachable)},
		{Code: string(degradation.SeaDexWindowOversize)},
		{Code: string(degradation.SeaDexCatalogueFetchFailing)},
		{Code: string(degradation.AniListLookupsFailing)},
		{Code: string(degradation.MappingStale)},
		{Code: string(degradation.LibraryWalkPartial), ID: "sonarr"},
		{Code: string(degradation.LibraryWalkEmpty), ID: "sonarr"},
		{Code: string(degradation.LibraryWalkPartial), ID: "radarr"},
		{Code: string(degradation.LibraryWalkEmpty), ID: "radarr"},
	}
	for _, p := range want {
		if !slices.Contains(known, p) {
			t.Errorf("known lacks %+v", p)
		}
	}
	if slices.Contains(known, plain("listener_failed")) {
		t.Error("known holds listener_failed, a series no scrape can read at 1")
	}
	if slices.Contains(known, plain("credential_disabled")) {
		t.Error("known holds credential_disabled, which a turned-off key's secret series carries")
	}
	var secrets []string
	for _, p := range known {
		if p.Code == "secret_rejected" {
			secrets = append(secrets, p.ID)
		}
	}
	var names []string
	for _, n := range settings.SecretNames() {
		names = append(names, string(n))
	}
	slices.Sort(names)
	if !slices.Equal(secrets, names) {
		t.Errorf("seeded secrets = %v, want every secret setting's name %v", secrets, names)
	}
}

// TestConditionsFromFailingStates runs healthstate's own rules, so each
// Failing state of a component maps to the series its alert rule reads.
func TestConditionsFromFailingStates(t *testing.T) {
	esc := degradation.ReconcileEscalationThreshold
	for name, tc := range map[string]struct {
		c    healthstate.Condition
		want []series
	}{
		"a failed pass": {
			c:    cond(healthstate.KindScout, "", clocked(healthstate.Scout(&healthstate.ScoutFacts{Started: at, LastRun: healthstate.RunFailed}, at))),
			want: []series{plain("pass_failed")},
		},
		"a passed deadline is the clock series' alone": {
			c: cond(healthstate.KindScout, "", clocked(healthstate.Scout(&healthstate.ScoutFacts{Started: at, Deadline: at.Add(-time.Minute)}, at))),
		},
		"a stale full check is the clock series' alone": {
			c: cond(healthstate.KindScout, "", clocked(healthstate.Scout(&healthstate.ScoutFacts{Started: at.Add(-73 * time.Hour), Deadline: at.Add(time.Hour), LastRun: healthstate.RunOK}, at))),
		},
		"a failed walk": {
			c:    cond(healthstate.KindArr, "sonarr", healthstate.Arr(&healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed})),
			want: []series{{Code: "walk_failed", ID: "sonarr"}},
		},
		"an escalated empty walk": {
			c:    cond(healthstate.KindArr, "sonarr", healthstate.Arr(&healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkEmpty, EmptyStreak: esc})),
			want: []series{{Code: "library_walk_empty", ID: "sonarr"}},
		},
		"an escalated partial walk": {
			c:    cond(healthstate.KindArr, "radarr", healthstate.Arr(&healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkPartial, PartialStreak: esc})),
			want: []series{{Code: "library_walk_partial", ID: "radarr"}},
		},
		"a first empty walk is Degraded": {
			c: cond(healthstate.KindArr, "sonarr", healthstate.Arr(&healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkEmpty, EmptyStreak: 1})),
		},
		"SeaDex unreachable": {
			c:    cond(healthstate.KindSeaDex, "", healthstate.SeaDex(&healthstate.SeaDexFacts{Observed: true, Unreachable: true, UnreachableEscalated: true})),
			want: []series{{Code: "seadex_unreachable"}},
		},
		"SeaDex window oversize": {
			c:    cond(healthstate.KindSeaDex, "", healthstate.SeaDex(&healthstate.SeaDexFacts{Observed: true, Oversize: true, OversizeEscalated: true})),
			want: []series{{Code: "seadex_window_oversize"}},
		},
		"SeaDex catalogue failing": {
			c:    cond(healthstate.KindSeaDex, "", healthstate.SeaDex(&healthstate.SeaDexFacts{Observed: true, CatalogueFailures: esc})),
			want: []series{{Code: "seadex_catalogue_fetch_failing"}},
		},
		"AniList lookups failing": {
			c:    cond(healthstate.KindAniList, "", healthstate.AniList(&healthstate.AniListFacts{Observed: true, DegradedStreak: esc})),
			want: []series{{Code: "anilist_lookups_failing"}},
		},
		"the mapping stale": {
			c:    cond(healthstate.KindMapping, "", clocked(healthstate.Mapping(&healthstate.MappingFacts{Observed: true, Refused: true}, at))),
			want: []series{{Code: "mapping_stale"}},
		},
		"no feed key": {
			c:    cond(healthstate.KindIndexer, "", healthstate.Indexer(&healthstate.IndexerFacts{NoFeedKey: true})),
			want: []series{plain("no_feed_key")},
		},
		"a Prowlarr scope whose key is off is its secret's series alone": {
			c: cond(healthstate.KindProwlarr, "nyaa", healthstate.Verdict{State: healthstate.Failing, Reason: "credential_disabled"}),
		},
		"a key turned off is its secret's series alone": {
			c: cond(healthstate.KindCredentials, "", healthstate.Verdict{State: healthstate.Failing, Reason: "credential_disabled"}),
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := &obs.Inputs{Components: []healthstate.Condition{tc.c}}
			known, active := split(in)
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

func TestConditionsFromRejectedSecrets(t *testing.T) {
	sonarr := series{Code: "secret_rejected", ID: "sonarr_api_key"}
	prowlarr := series{Code: "secret_rejected", ID: "prowlarr_key"}
	m := obs.New("v3.0.0-test")
	p := newConditionStore(t)
	var off []healthstate.KeyOff
	p.tables.KeysOff = func() []healthstate.KeyOff { return off }
	m.WatchConditions(p.st, p.tables)
	wantCondition(t, m, "no key turned off", sonarr, 0)
	off = []healthstate.KeyOff{{Name: "sonarr_api_key"}}
	wantCondition(t, m, "the Sonarr gate's key turned off", sonarr, 1)
	wantCondition(t, m, "the Sonarr gate's key turned off", prowlarr, 0)
	off = nil
	wantCondition(t, m, "the key in use again", sonarr, 0)

	t.Run("a stored Credentials condition sets no secret series", func(t *testing.T) {
		in := &obs.Inputs{Components: []healthstate.Condition{
			cond(healthstate.KindCredentials, "", healthstate.Verdict{State: healthstate.Failing, Reason: "credential_disabled"}),
			cond(healthstate.KindProwlarr, "nyaa", healthstate.Verdict{State: healthstate.Failing, Reason: "credential_disabled"}),
		}}
		if _, active := split(in); len(active) != 0 {
			t.Errorf("active = %+v, want none: the gates' reader alone names a turned-off key", active)
		}
	})
}

func TestConditionsFromTheStore(t *testing.T) {
	in := &obs.Inputs{Store: []health.Condition{
		{Code: "store_damaged", ID: "seadex-scout", Level: health.LevelProblem},
		{Code: "store_disk_low", ID: "seadex-scout", Level: health.LevelWarning},
		{Code: "store_disk_low", ID: "accounts", Level: health.LevelWarning},
		{Code: "backup_late", Level: health.LevelProblem},
	}}
	if _, active := split(in); !slices.Equal(active, []series{plain("backup_late"), plain("store_damaged"), plain("store_disk_low")}) {
		t.Errorf("active = %+v, want each code once, warnings too", active)
	}
}

// conditionStore is a store over the tables obs reads. Its writes call no
// record hook: the condition family reads them at each scrape.
type conditionStore struct {
	st     *store.Store
	tables *obs.Tables
}

func newConditionStore(t *testing.T, with ...func(*store.Options)) *conditionStore {
	t.Helper()
	p := &conditionStore{st: storetest.Open(t, with...), tables: &obs.Tables{Settings: settings.New(sealed.NewEphemeral()), Now: func() time.Time { return at }}}
	p.tables.Health = healthstate.New(func(s string) string { return s })
	return p
}

// sonarr saves Sonarr as turned on or off.
func (p *conditionStore) sonarr(t *testing.T, on bool) {
	t.Helper()
	storetest.Save(t, p.st, p.tables.Settings.Sonarr, settings.ArrConnection{URL: "http://sonarr:8989", Enabled: on})
}

func wantCondition(t *testing.T, m *obs.Metrics, what string, p series, want float64) {
	t.Helper()
	v, ok := value(gather(t, m), condition, conditionLabels(p))
	if !ok || v != want {
		t.Errorf("%s: %+v = %v (present %t) at the next scrape, want %v", what, p, v, ok, want)
	}
}

func TestConditionSeries(t *testing.T) {
	m := obs.New("v3.0.0-test")
	p := newConditionStore(t)
	var keysOff []healthstate.KeyOff
	p.tables.KeysOff = func() []healthstate.KeyOff { return keysOff }
	m.WatchConditions(p.st, p.tables)
	corrupt := plain("store_damaged")
	walk := series{Code: "walk_failed", ID: "sonarr"}
	fams := gather(t, m)
	if v := mustValue(t, fams, condition, conditionLabels(corrupt)); v != 0 {
		t.Errorf("store_damaged before any fault = %v, want 0", v)
	}
	if v, ok := value(fams, condition, conditionLabels(walk)); ok {
		t.Errorf("a walk series for an arr nobody configured = %v, want none", v)
	}

	if v := mustValue(t, fams, condition, conditionLabels(plain("walk_failed"))); v != 0 {
		t.Errorf("walk_failed with no arr at all = %v, want its code at 0", v)
	}

	failed := arrwalk.ArrFailure{Code: arrwalk.FailureUnauthorized}
	storetest.Write(t, p.st, func(tx *store.Tx) error {
		return p.tables.Health.ObserveArr(tx, "sonarr", &healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed}, &failed, at)
	})
	wantCondition(t, m, "a failed walk", walk, 1)
	storetest.Write(t, p.st, func(tx *store.Tx) error {
		return p.tables.Health.ObserveArr(tx, "sonarr", &healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkComplete}, nil, at.Add(time.Hour))
	})
	wantCondition(t, m, "a complete walk", walk, 0)

	secret := series{Code: "secret_rejected", ID: "prowlarr_key"}
	keysOff = []healthstate.KeyOff{{Name: "prowlarr_key"}}
	wantCondition(t, m, "a turned-off key", secret, 1)
	keysOff = nil
	wantCondition(t, m, "the key in use again", secret, 0)
}

// TestADamagedStoreKeepsWhatIsKnown: once the store cannot be read, its damage is at 1 at the
// next scrape, and a trouble of before keeps its last value, so its alarm does not go quiet.
func TestADamagedStoreKeepsWhatIsKnown(t *testing.T) {
	m := obs.New("v3.0.0-test")
	var db *sqlitestore.DB
	p := newConditionStore(t, storetest.File(&db))
	m.WatchConditions(p.st, p.tables)
	walk, damage := series{Code: "walk_failed", ID: "sonarr"}, plain("store_damaged")
	failed := arrwalk.ArrFailure{Code: arrwalk.FailureUnauthorized}
	storetest.Write(t, p.st, func(tx *store.Tx) error {
		return p.tables.Health.ObserveArr(tx, "sonarr", &healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed}, &failed, at)
	})
	wantCondition(t, m, "a failed walk", walk, 1)
	wantCondition(t, m, "a sound store", damage, 0)
	undo := sqltest.FailReads(t, db, sqlitestore.ErrDamaged)
	wantCondition(t, m, "the store cannot be read", damage, 1)
	wantCondition(t, m, "the failed walk of before", walk, 1)
	undo()
}

// TestAComponentAgesBetweenWrites: a map refused since the facts were
// written turns stale by the clock of the scrape alone.
func TestAComponentAgesBetweenWrites(t *testing.T) {
	m, p := obs.New("v3.0.0-test"), newConditionStore(t)
	now := at
	p.tables.Now = func() time.Time { return now }
	m.WatchConditions(p.st, p.tables)
	storetest.Write(t, p.st, func(tx *store.Tx) error {
		if err := p.tables.Health.ObserveMapping(tx, healthstate.MappingFacts{Observed: true, PassInterval: time.Hour}, at); err != nil {
			return err
		}
		return p.tables.Health.ObserveMapping(tx, healthstate.MappingFacts{Observed: true, Refused: true, PassInterval: time.Hour}, at)
	})
	stale := series{Code: string(degradation.MappingStale)}
	wantCondition(t, m, "the first refused load", stale, 0)
	now = at.Add(degradation.TickEscalationThreshold*time.Hour + time.Second)
	wantCondition(t, m, "the escalation threshold passed with no write", stale, 1)
}

func TestScrapeHoldsNoReadFamilies(t *testing.T) {
	m := obs.New("v3.0.0-test")
	p := newConditionStore(t)
	m.WatchConditions(p.st, p.tables)
	p.sonarr(t, true)
	storetest.Write(t, p.st, func(tx *store.Tx) error {
		cut := healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkPartial, PartialStreak: degradation.ReconcileEscalationThreshold}
		if err := p.tables.Health.ObserveArr(tx, "sonarr", &cut, nil, at); err != nil {
			return err
		}
		failed := healthstate.SeaDexFacts{Observed: true, LastFailed: true, CatalogueFailures: degradation.ReconcileEscalationThreshold}
		return p.tables.Health.ObserveSeaDex(tx, failed, at)
	})
	fams := gather(t, m)
	for name := range fams {
		if strings.HasPrefix(name, "seadex_scout_read_") {
			t.Errorf("/metrics serves %s, want no read-state family", name)
		}
	}
	for _, c := range []series{
		{Code: string(degradation.LibraryWalkPartial), ID: "sonarr"},
		{Code: string(degradation.SeaDexCatalogueFetchFailing)},
	} {
		if v := mustValue(t, fams, condition, conditionLabels(c)); v != 1 {
			t.Errorf("%+v = %v after its failure, want 1", c, v)
		}
	}
}

func TestFailedReadServesTheLastRun(t *testing.T) {
	m := obs.New("v3.0.0-test")
	p := newConditionStore(t)
	m.WatchConditions(p.st, p.tables)
	walk := series{Code: "walk_failed", ID: "sonarr"}
	p.sonarr(t, true)
	storetest.Write(t, p.st, func(tx *store.Tx) error {
		return p.tables.Health.ObserveArr(tx, "sonarr", &healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed}, nil, at)
	})
	if v := mustValue(t, gather(t, m), condition, conditionLabels(walk)); v != 1 {
		t.Fatalf("%+v after a good read = %v, want 1", walk, v)
	}
	if err := p.st.Close(); err != nil {
		t.Fatal(err)
	}
	if got := mustValue(t, gather(t, m), condition, conditionLabels(walk)); got != 1 {
		t.Errorf("%+v after a failed read = %v, want the good read's 1", walk, got)
	}
}

func TestConditionSeriesDropAnUndeclaredSecret(t *testing.T) {
	m := obs.New("v3.0.0-test")
	p := newConditionStore(t)
	p.tables.KeysOff = func() []healthstate.KeyOff { return []healthstate.KeyOff{{Name: "NOT_A_SECRET"}} }
	m.WatchConditions(p.st, p.tables)
	fams, err := m.Gather(t.Context())
	if err == nil {
		t.Error("Gather reported no dropped sample for a secret outside settings.SecretNames")
	}
	byName := map[string]measure.Family{}
	for _, f := range fams {
		byName[f.Name] = f
	}
	stray := series{Code: "secret_rejected", ID: "NOT_A_SECRET"}
	if v, ok := value(byName, condition, conditionLabels(stray)); ok {
		t.Errorf("%+v served at %v, want it dropped", stray, v)
	}
	if v := mustValue(t, byName, condition, conditionLabels(plain("store_damaged"))); v != 0 {
		t.Errorf("store_damaged = %v beside the dropped sample, want 0", v)
	}
}

// TestAnArrTurnedOffLosesItsSeries: the arr's series go with it, and its codes
// stand at 0 for no arr again.
func TestAnArrTurnedOffLosesItsSeries(t *testing.T) {
	m, p := obs.New("v3.0.0-test"), newConditionStore(t)
	m.WatchConditions(p.st, p.tables)
	p.sonarr(t, true)
	storetest.Write(t, p.st, func(tx *store.Tx) error {
		return p.tables.Health.ObserveArr(tx, "sonarr", &healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed}, nil, at)
	})
	walk := series{Code: "walk_failed", ID: "sonarr"}
	wantCondition(t, m, "a failed walk", walk, 1)
	p.sonarr(t, false)
	storetest.Write(t, p.st, func(tx *store.Tx) error {
		return p.tables.Health.Unconfigure(tx, []string{healthstate.ComponentID(healthstate.KindArr, "sonarr")}, at)
	})
	if v, ok := value(gather(t, m), condition, conditionLabels(walk)); ok {
		t.Errorf("%+v = %v after Sonarr was turned off, want no series", walk, v)
	}
	wantCondition(t, m, "no arr left", plain("walk_failed"), 0)
}

// TestInfoFollowsThePublicURL: the series is there while none is set.
func TestInfoFollowsThePublicURL(t *testing.T) {
	m, p := obs.New("v3.0.0-test"), newConditionStore(t)
	address := ""
	p.tables.PublicURL = func() string { return address }
	m.WatchConditions(p.st, p.tables)
	for i, want := range []string{"", "https://scout.example"} {
		address = want
		samples := gather(t, m)["seadex_scout_info"].Samples
		if len(samples) != 1 || samples[0].Value != 1 || labelsOf(&samples[0])["public_url"] != want {
			t.Errorf("scrape %d: seadex_scout_info = %+v, want one series at 1 with public_url %q", i, samples, want)
		}
	}
}

// TestAccessConditionsEachHaveTheirSeries: two at once are both at 1, a
// warning too, and no position of a list reaches a label.
func TestAccessConditionsEachHaveTheirSeries(t *testing.T) {
	m, p := obs.New("v3.0.0-test"), newConditionStore(t)
	var wrong []health.Condition
	p.tables.Access = func(context.Context) []health.Condition { return wrong }
	m.WatchConditions(p.st, p.tables)
	people, proxy := plain("accounts_unavailable"), plain("trusted_proxies_refused")
	wantCondition(t, m, "nothing wrong", people, 0)
	wantCondition(t, m, "nothing wrong", plain("tls_root_expiring"), 0)
	wrong = healthstate.AccessConditions(at, []health.Condition{
		{Code: "tls_root_expiring", Level: health.LevelWarning, Since: at},
		{Code: "trusted_proxies_refused", ID: "0", Level: health.LevelProblem, Since: at},
		{Code: "trusted_proxies_refused", ID: "2", Level: health.LevelProblem, Since: at},
	})
	for _, c := range []series{people, proxy, plain("tls_root_expiring")} {
		wantCondition(t, m, "all three wrong", c, 1)
	}
}

// noRule are the codes that no rule selects, each with the reason.
var noRule = map[string]string{
	status.DeadlinePassed: "SeadexScoutScanStalled reads the clock, which goes on when the app hangs",
	status.FullCheckStale: "SeadexScoutReconcileStalled reads the clock too",
}

// TestEachConditionHasOneRule holds every code the app can report to exactly
// one rule of each shipped file that selects it.
func TestEachConditionHasOneRule(t *testing.T) {
	want := map[string]int{}
	for _, code := range status.Codes().Names() {
		if noRule[code] == "" {
			want[code] = 1
		}
	}
	want["settings_invalid"] = 2 // SeadexScoutAccessFault has the sections of the sign-in, SeadexScoutNeedsYou the others
	for file, names := range map[string]string{
		"promql.yaml": `seadex_scout_condition\{code=~?"([^"]+)"(?:,id[^}]+)?\} == 1`, "logql.yaml": "\\bcode=~?`([^`]+)`",
	} {
		ruled := map[string]int{}
		for _, r := range alertrules.Load(t, "../../alerts/"+file) {
			codes := map[string]int{}
			for _, m := range regexp.MustCompile(names).FindAllStringSubmatch(r.Expr, -1) {
				for code := range strings.SplitSeq(m[1], "|") {
					codes[code] = 1 // in logql.yaml once for each format
				}
			}
			for code := range codes {
				ruled[code]++
			}
		}
		if !maps.Equal(ruled, want) {
			t.Errorf("the rules of %s select %v, want each of the app's codes once: %v", file, ruled, want)
		}
	}
}
