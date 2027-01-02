package healthstate_test

import (
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
)

type ruleCase[F any] struct {
	facts F
	want  healthstate.Verdict
}

func runRule[F any](t *testing.T, rule func(*F) healthstate.Verdict, cases map[string]ruleCase[F]) {
	t.Helper()
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := rule(&tc.facts); got != tc.want {
				t.Errorf("verdict = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// atT0 is a rule that reads the clock, at t0.
func atT0[F any](rule func(*F, time.Time) (healthstate.Verdict, time.Time)) func(*F) healthstate.Verdict {
	return func(f *F) healthstate.Verdict {
		got, _ := rule(f, t0)
		return got
	}
}

func v(s healthstate.State, reason string) healthstate.Verdict {
	return healthstate.Verdict{State: s, Reason: reason}
}

func vc(s healthstate.State, reason string, c degradation.Condition) healthstate.Verdict {
	return healthstate.Verdict{State: s, Reason: reason, Condition: c}
}

var t0 = time.Date(2026, 11, 1, 3, 0, 0, 0, time.UTC)

func TestScoutRule(t *testing.T) {
	fresh := func(run healthstate.RunResult) healthstate.ScoutFacts {
		return healthstate.ScoutFacts{
			Started: t0.Add(-time.Hour), Deadline: t0.Add(time.Hour),
			LastCompletedFull: t0.Add(-time.Hour), LastRun: run,
		}
	}
	deadline := fresh(healthstate.RunOK)
	deadline.Deadline = t0.Add(-time.Second)
	stale := fresh(healthstate.RunOK)
	stale.LastCompletedFull = t0.Add(-healthstate.FullCheckStale - time.Second)
	atStale := fresh(healthstate.RunOK)
	atStale.LastCompletedFull = t0.Add(-healthstate.FullCheckStale)
	neverSinceStart := fresh("")
	neverSinceStart.LastCompletedFull, neverSinceStart.Started = time.Time{}, t0.Add(-healthstate.FullCheckStale-time.Second)
	runRule(t, atT0(healthstate.Scout), map[string]ruleCase[healthstate.ScoutFacts]{
		"unknown before the first pass":                          {fresh(""), v(healthstate.Unknown, "")},
		"ok after an ok pass":                                    {fresh(healthstate.RunOK), v(healthstate.OK, "")},
		"degraded after a degraded pass":                         {fresh(healthstate.RunDegraded), v(healthstate.Degraded, "pass_degraded")},
		"degraded after an interrupted pass":                     {fresh(healthstate.RunInterrupted), v(healthstate.Degraded, "pass_interrupted")},
		"failing after a failed pass":                            {fresh(healthstate.RunFailed), v(healthstate.Failing, "pass_failed")},
		"failing once the deadline passed":                       {deadline, v(healthstate.Failing, "deadline_passed")},
		"failing once the last full check is over 72 h":          {stale, v(healthstate.Failing, "full_check_stale")},
		"none is late while checks are held back":                {func() healthstate.ScoutFacts { f := stale; f.Deadline = time.Time{}; return f }(), v(healthstate.OK, "")},
		"ok at exactly 72 h":                                     {atStale, v(healthstate.OK, "")},
		"failing with no full check 72 h after the start":        {neverSinceStart, v(healthstate.Failing, "full_check_stale")},
		"the deadline outranks a failed pass":                    {func() healthstate.ScoutFacts { f := deadline; f.LastRun = healthstate.RunFailed; return f }(), v(healthstate.Failing, "deadline_passed")},
		"a stale full check outranks a degraded pass":            {func() healthstate.ScoutFacts { f := stale; f.LastRun = healthstate.RunDegraded; return f }(), v(healthstate.Failing, "full_check_stale")},
		"a deadline exactly now has not passed (time.After)":     {func() healthstate.ScoutFacts { f := fresh(healthstate.RunOK); f.Deadline = t0; return f }(), v(healthstate.OK, "")},
		"a failed pass with a fresh full check is still failing": {fresh(healthstate.RunFailed), v(healthstate.Failing, "pass_failed")},
	})
}

func TestArrRule(t *testing.T) {
	esc := degradation.ReconcileEscalationThreshold
	arr := func(w healthstate.WalkOutcome, empty, partial int) healthstate.ArrFacts {
		return healthstate.ArrFacts{Configured: true, Walk: w, EmptyStreak: empty, PartialStreak: partial}
	}
	walk := func(f arrwalk.ArrFailure) healthstate.ArrFacts {
		return healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed, Failure: &f}
	}
	runRule(t, healthstate.Arr, map[string]ruleCase[healthstate.ArrFacts]{
		"not configured":                             {healthstate.ArrFacts{Walk: healthstate.WalkComplete}, v(healthstate.NotConfigured, "")},
		"unknown before the first full check":        {arr("", 0, 0), v(healthstate.Unknown, "")},
		"ok after a complete walk":                   {arr(healthstate.WalkComplete, 0, 0), v(healthstate.OK, "")},
		"failing on a failed walk":                   {arr(healthstate.WalkFailed, 0, 0), v(healthstate.Failing, "walk_failed")},
		"failing on one that a refused key ended":    {walk(arrwalk.ArrFailure{Code: arrwalk.FailureUnauthorized, Status: 401}), v(healthstate.Failing, "walk_failed")},
		"failing on one whose key waits":             {walk(arrwalk.ArrFailure{Code: arrwalk.FailureNotSent, Reason: "credential_wait"}), v(healthstate.Failing, "walk_failed")},
		"failing on an arr of another version":       {walk(arrwalk.ArrFailure{Code: arrwalk.FailureUnsupported}), v(healthstate.Failing, "walk_failed")},
		"failing on a page in front of the arr":      {walk(arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "redirect"}), v(healthstate.Failing, "walk_failed")},
		"failing on an arr nobody reaches":           {walk(arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "refused"}), v(healthstate.Failing, "arr_unavailable")},
		"failing on an arr that takes too long":      {walk(arrwalk.ArrFailure{Code: arrwalk.FailureTimeout}), v(healthstate.Failing, "arr_unavailable")},
		"failing on an arr that is starting":         {walk(arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 503, Transient: true}), v(healthstate.Failing, "arr_unavailable")},
		"failing on a proxy whose arr is away":       {walk(arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 502, Transient: true}), v(healthstate.Failing, "arr_unavailable")},
		"failing on a name nobody knows":             {walk(arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "dns"}), v(healthstate.Failing, "arr_unavailable")},
		"failing on an arr that hangs up":            {walk(arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "reset"}), v(healthstate.Failing, "arr_unavailable")},
		"failing on an arr that was just updated":    {walk(arrwalk.ArrFailure{Code: arrwalk.FailureChanged}), v(healthstate.Failing, "arr_unavailable")},
		"failing on a certificate that is not right": {walk(arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "tls"}), v(healthstate.Failing, "walk_failed")},
		"failing on what has no name":                {walk(arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "unknown"}), v(healthstate.Failing, "walk_failed")},
		"failing on an error of its own":             {walk(arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 500, Transient: true}), v(healthstate.Failing, "walk_failed")},
		"degraded once the arr answers again": {func() healthstate.ArrFacts {
			f := walk(arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "refused"})
			f.Heard = true
			return f
		}(), v(healthstate.Degraded, "arr_unavailable")},
		"failing on an arr that is left alone":        {walk(arrwalk.ArrFailure{Code: arrwalk.FailureNotSent, Reason: "upstream_held"}), v(healthstate.Failing, "arr_unavailable")},
		"failing on an answer that waiting leaves":    {walk(arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 404}), v(healthstate.Failing, "walk_failed")},
		"degraded on a first empty list":              {arr(healthstate.WalkEmpty, esc-1, 0), v(healthstate.Degraded, "walk_empty")},
		"failing on empty lists at the threshold":     {arr(healthstate.WalkEmpty, esc, 0), vc(healthstate.Failing, "walk_empty", degradation.LibraryWalkEmpty)},
		"degraded on a partial walk below the streak": {arr(healthstate.WalkPartial, 0, esc-1), v(healthstate.Degraded, "walk_partial")},
		"failing on partial walks at the threshold":   {arr(healthstate.WalkPartial, 0, esc), vc(healthstate.Failing, "walk_partial", degradation.LibraryWalkPartial)},
	})
}

func TestArrWatchRule(t *testing.T) {
	runRule(t, healthstate.ArrWatch, map[string]ruleCase[healthstate.ArrWatchFacts]{
		"ok while its reads answer or have failed briefly": {healthstate.ArrWatchFacts{}, v(healthstate.OK, "")},
		"degraded, never failing, once they keep failing":  {healthstate.ArrWatchFacts{Failing: true}, vc(healthstate.Degraded, "watch_failed", degradation.ArrWatchFailing)},
	})
}

func TestSeaDexRule(t *testing.T) {
	esc := degradation.ReconcileEscalationThreshold
	f := func(mod func(*healthstate.SeaDexFacts)) healthstate.SeaDexFacts {
		x := healthstate.SeaDexFacts{Observed: true}
		mod(&x)
		return x
	}
	runRule(t, healthstate.SeaDex, map[string]ruleCase[healthstate.SeaDexFacts]{
		"unknown before the first attempt": {healthstate.SeaDexFacts{}, v(healthstate.Unknown, "")},
		"ok":                               {f(func(*healthstate.SeaDexFacts) {}), v(healthstate.OK, "")},
		"degraded on a failed attempt":     {f(func(x *healthstate.SeaDexFacts) { x.LastFailed = true }), v(healthstate.Degraded, "fetch_failed")},
		"degraded on a young oversize window": {
			f(func(x *healthstate.SeaDexFacts) { x.Oversize = true }), v(healthstate.Degraded, "window_oversize"),
		},
		"degraded on catalogue failures below the threshold": {
			f(func(x *healthstate.SeaDexFacts) { x.LastFailed, x.CatalogueFailures = true, esc-1 }), v(healthstate.Degraded, "fetch_failed"),
		},
		"failing on catalogue failures at the threshold": {
			f(func(x *healthstate.SeaDexFacts) { x.LastFailed, x.CatalogueFailures = true, esc }),
			vc(healthstate.Failing, "fetch_failed", degradation.SeaDexCatalogueFetchFailing),
		},
		"failing on an escalated unreachable latch": {
			f(func(x *healthstate.SeaDexFacts) {
				x.LastFailed, x.Unreachable, x.UnreachableEscalated = true, true, true
			}),
			vc(healthstate.Failing, "unreachable", degradation.SeaDexUnreachable),
		},
		"failing on an escalated oversize latch": {
			f(func(x *healthstate.SeaDexFacts) { x.Oversize, x.OversizeEscalated = true, true }),
			vc(healthstate.Failing, "window_oversize", degradation.SeaDexWindowOversize),
		},
	})
}

func TestAniListRule(t *testing.T) {
	esc := degradation.ReconcileEscalationThreshold
	runRule(t, healthstate.AniList, map[string]ruleCase[healthstate.AniListFacts]{
		"unknown before the first pass":          {healthstate.AniListFacts{}, v(healthstate.Unknown, "")},
		"ok":                                     {healthstate.AniListFacts{Observed: true}, v(healthstate.OK, "")},
		"degraded while the penalty is on":       {healthstate.AniListFacts{Observed: true, PenaltyActive: true}, v(healthstate.Degraded, "rate_limited")},
		"degraded after a degraded pass":         {healthstate.AniListFacts{Observed: true, PassDegraded: true, DegradedStreak: esc - 1}, v(healthstate.Degraded, "lookups_incomplete")},
		"failing at the threshold":               {healthstate.AniListFacts{Observed: true, PassDegraded: true, DegradedStreak: esc}, vc(healthstate.Failing, "lookups_incomplete", degradation.AniListLookupsFailing)},
		"rate-limit waits alone are not failing": {healthstate.AniListFacts{Observed: true, PenaltyActive: true, DegradedStreak: 0}, v(healthstate.Degraded, "rate_limited")},
	})
}

func TestMappingRule(t *testing.T) {
	pass := 15 * time.Minute
	limit := degradation.TickEscalationThreshold * pass
	run := func(lastGood, runAge time.Duration) healthstate.MappingFacts {
		return healthstate.MappingFacts{Observed: true, Refused: true, LastGood: t0.Add(-lastGood), RunStart: t0.Add(-runAge), PassInterval: pass}
	}
	stale := vc(healthstate.Failing, "mapping_stale", degradation.MappingStale)
	runRule(t, atT0(healthstate.Mapping), map[string]ruleCase[healthstate.MappingFacts]{
		"unknown before the first load":                 {healthstate.MappingFacts{}, v(healthstate.Unknown, "")},
		"ok on a good check":                            {healthstate.MappingFacts{Observed: true, LastGood: t0, PassInterval: pass}, v(healthstate.OK, "")},
		"degraded on one failure after a quiet stretch": {run(3*time.Hour, 0), v(healthstate.Degraded, "mapping_stale")},
		"degraded eight intervals into the run":         {run(3*time.Hour, limit), v(healthstate.Degraded, "mapping_stale")},
		"failing past eight intervals into the run":     {run(3*time.Hour, limit+time.Second), stale},
		"a later good check restarts the count":         {run(pass, limit+time.Second), v(healthstate.Degraded, "mapping_stale")},
		"trigger-only one failure is degraded":          {healthstate.MappingFacts{Observed: true, Refused: true, RunStart: t0, LastGood: t0.Add(-3 * time.Hour)}, v(healthstate.Degraded, "mapping_stale")},
		"a first map that does not come is degraded":    {healthstate.MappingFacts{Observed: true, Refused: true, RunStart: t0, PassInterval: pass}, v(healthstate.Degraded, "mapping_stale")},
		"and failing past eight intervals":              {healthstate.MappingFacts{Observed: true, Refused: true, RunStart: t0.Add(-limit - time.Second), PassInterval: pass}, stale},
	})
}

func TestIndexerRule(t *testing.T) {
	runRule(t, healthstate.Indexer, map[string]ruleCase[healthstate.IndexerFacts]{
		"ok while nothing stands against it": {healthstate.IndexerFacts{}, v(healthstate.OK, "")},
		"failing with no feed key":           {healthstate.IndexerFacts{NoFeedKey: true, Refused: true}, v(healthstate.Failing, "no_feed_key")},
		"failing with a key that is wanted":  {healthstate.IndexerFacts{KeyWanted: true, Refused: true}, v(healthstate.Failing, "prowlarr_key_missing")},
		"degraded on a refused key":          {healthstate.IndexerFacts{Refused: true, Cut: true}, v(healthstate.Degraded, "bad_apikey")},
		"degraded on a cut answer":           {healthstate.IndexerFacts{Cut: true}, v(healthstate.Degraded, "truncation")},
	})
}

func TestProwlarrRule(t *testing.T) {
	on := healthstate.ProwlarrFacts{Configured: true, Observed: true}
	runRule(t, healthstate.Prowlarr, map[string]ruleCase[healthstate.ProwlarrFacts]{
		"not configured":                   {healthstate.ProwlarrFacts{Observed: true}, v(healthstate.NotConfigured, "")},
		"unknown before the first request": {healthstate.ProwlarrFacts{Configured: true}, v(healthstate.Unknown, "")},
		"ok":                               {on, v(healthstate.OK, "")},
		"degraded on a failed request":     {func() healthstate.ProwlarrFacts { f := on; f.LastClass = "unavailable"; return f }(), v(healthstate.Degraded, "request_failed")},
		"degraded on a harvest latch":      {func() healthstate.ProwlarrFacts { f := on; f.HarvestLatch = "malformed"; return f }(), v(healthstate.Degraded, "harvest_latched")},
	})
}

func TestWorst(t *testing.T) {
	late := health.Condition{Code: "backup_old_stay", Level: health.LevelWarning}
	damaged := health.Condition{Code: "store_damaged", Level: health.LevelProblem}
	for name, tc := range map[string]struct {
		all  []health.Condition
		want healthstate.Verdict
	}{
		"nothing":                      {nil, v(healthstate.OK, "")},
		"a warning":                    {[]health.Condition{late}, v(healthstate.Degraded, "backup_old_stay")},
		"a problem outranks a warning": {[]health.Condition{late, damaged}, v(healthstate.Failing, "store_damaged")},
	} {
		if got := healthstate.Worst(tc.all); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

func TestCredentialsRule(t *testing.T) {
	runRule(t, healthstate.Credentials, map[string]ruleCase[healthstate.CredentialsFacts]{
		"ok":                                 {healthstate.CredentialsFacts{}, v(healthstate.OK, "")},
		"degraded on rejected feed requests": {healthstate.CredentialsFacts{FeedRefused: true}, v(healthstate.Degraded, "feed_key_rejected")},
	})
}

// TestGateReadsJudge: a gate's state read when /api/status answers turns a
// Prowlarr scope, SeaDex and AniList Degraded while it holds or cools, a
// Prowlarr scope Failing while its key is off, and Credentials by its keys'
// verdicts; an arr's, its watch's and the mapping's own verdicts stay theirs.
func TestGateReadsJudge(t *testing.T) {
	until := t0.Add(2 * time.Minute)
	held := callgate.State{Health: callgate.HealthDegraded, Code: callgate.StateSlowed, Until: until}
	cooling := callgate.State{Health: callgate.HealthDegraded, Code: callgate.StateUnreachable, Until: until}
	waiting := callgate.State{Health: callgate.HealthDegraded, Code: callgate.StateCredentialWait, Until: until}
	off := callgate.State{Health: callgate.HealthDisabled, Code: callgate.StateCredentialDisabled}
	poolHeld := callgate.State{Health: callgate.HealthDegraded, Code: callgate.StateHeld, Until: until}
	ok := v(healthstate.OK, "")
	reads := func(id string, s callgate.State) *healthstate.GateReads {
		return &healthstate.GateReads{Gates: map[string]callgate.State{id: s}}
	}
	keys := func(ks ...healthstate.KeyRead) *healthstate.GateReads {
		g := &healthstate.GateReads{Keys: map[string]healthstate.KeyRead{}}
		for i, k := range ks {
			g.Keys[[]string{"SONARR_API_KEY", "SEADEX_SCOUT_PROWLARR_KEY"}[i]] = k
		}
		return g
	}
	for name, tc := range map[string]struct {
		reads *healthstate.GateReads
		id    string
		in    healthstate.Verdict
		want  healthstate.Verdict
	}{
		"no reads leave the verdict":                 {nil, "prowlarr:nyaa", ok, ok},
		"the key of an arr turned off is no problem": {keys(healthstate.KeyRead{Code: callgate.StateCredentialDisabled, Idle: true}), "credentials", ok, ok},
		"a held scope is degraded":                   {reads("prowlarr:nyaa", held), "prowlarr:nyaa", ok, v(healthstate.Degraded, "held")},
		"a cooling scope is degraded":                {reads("prowlarr:nyaa", cooling), "prowlarr:nyaa", ok, v(healthstate.Degraded, "cooling")},
		"a scope whose key waits is degraded":        {reads("prowlarr:ab", waiting), "prowlarr:ab", ok, v(healthstate.Degraded, "credential_wait")},
		"a scope whose key is off is failing":        {reads("prowlarr:nyaa", off), "prowlarr:nyaa", v(healthstate.Degraded, "request_failed"), v(healthstate.Failing, "credential_disabled")},
		"an unobserved scope whose key is off":       {reads("prowlarr:nyaa", off), "prowlarr:nyaa", v(healthstate.Unknown, ""), v(healthstate.Failing, "credential_disabled")},
		"a hold outranks a scope's own degraded":     {reads("prowlarr:nyaa", held), "prowlarr:nyaa", v(healthstate.Degraded, "harvest_latched"), v(healthstate.Degraded, "held")},
		"a scope not configured stays":               {reads("prowlarr:nyaa", off), "prowlarr:nyaa", v(healthstate.NotConfigured, ""), v(healthstate.NotConfigured, "")},
		"another scope's gate leaves it":             {reads("prowlarr:ab", off), "prowlarr:nyaa", ok, ok},
		"a pool's hold reads held":                   {reads("anilist", poolHeld), "anilist", ok, v(healthstate.Degraded, "held")},
		"a held SeaDex is degraded":                  {reads("seadex", held), "seadex", ok, v(healthstate.Degraded, "held")},
		"a cooling AniList is degraded":              {reads("anilist", cooling), "anilist", ok, v(healthstate.Degraded, "cooling")},
		"a failing SeaDex stays failing":             {reads("seadex", held), "seadex", vc(healthstate.Failing, "", degradation.SeaDexUnreachable), vc(healthstate.Failing, "", degradation.SeaDexUnreachable)},
		"a held arr keeps its walk's verdict":        {reads("arr:sonarr", held), "arr:sonarr", ok, ok},
		"a held arr watch keeps its ticks' verdict":  {reads("arr_watch:sonarr", held), "arr_watch:sonarr", ok, ok},
		"a held mapping keeps its own verdict":       {reads("mapping", held), "mapping", ok, ok},
		"a key turned off fails credentials":         {keys(healthstate.KeyRead{Code: callgate.StateCredentialDisabled}), "credentials", v(healthstate.Degraded, "feed_key_rejected"), v(healthstate.Failing, "credential_disabled")},
		"a waiting key degrades credentials":         {keys(healthstate.KeyRead{Code: callgate.StateCredentialWait, Until: until}), "credentials", ok, v(healthstate.Degraded, "credential_wait")},
		"a key off outranks a waiting one":           {keys(healthstate.KeyRead{Code: callgate.StateCredentialWait}, healthstate.KeyRead{Code: callgate.StateCredentialDisabled}), "credentials", ok, v(healthstate.Failing, "credential_disabled")},
		"a waiting key outranks the stored reasons":  {keys(healthstate.KeyRead{Code: callgate.StateCredentialWait}), "credentials", v(healthstate.Degraded, "feed_key_rejected"), v(healthstate.Degraded, "credential_wait")},
		"accepted keys leave credentials":            {keys(healthstate.KeyRead{}), "credentials", v(healthstate.Degraded, "feed_key_rejected"), v(healthstate.Degraded, "feed_key_rejected")},
		"keys turn unobserved credentials":           {keys(healthstate.KeyRead{Code: callgate.StateCredentialDisabled}), "credentials", v(healthstate.Unknown, ""), v(healthstate.Failing, "credential_disabled")},
	} {
		t.Run(name, func(t *testing.T) {
			if got := tc.reads.Judge(tc.id, tc.in); got != tc.want {
				t.Errorf("Judge(%s, %+v) = %+v, want %+v", tc.id, tc.in, got, tc.want)
			}
		})
	}
}

func TestGateReadsKeysOff(t *testing.T) {
	g := &healthstate.GateReads{Keys: map[string]healthstate.KeyRead{
		"SONARR_API_KEY": {Code: callgate.StateCredentialDisabled}, "RADARR_API_KEY": {Code: callgate.StateCredentialWait},
		"SEADEX_SCOUT_PROWLARR_KEY": {Code: callgate.StateCredentialDisabled, At: t0}, "idle": {Code: callgate.StateCredentialDisabled, Idle: true},
	}}
	if got, want := g.KeysOff(), []healthstate.KeyOff{{Name: "SEADEX_SCOUT_PROWLARR_KEY", At: t0}, {Name: "SONARR_API_KEY"}}; !slices.Equal(got, want) {
		t.Errorf("KeysOff = %v, want %v: the keys in use turned off, by name, and no waiting one", got, want)
	}
	if got := (*healthstate.GateReads)(nil).KeysOff(); got != nil {
		t.Errorf("nil reads' KeysOff = %v, want none", got)
	}
}

func TestComponentIDs(t *testing.T) {
	for name, tc := range map[string]struct {
		kind healthstate.Kind
		key  string
		id   string
	}{
		"scout alone":           {healthstate.KindScout, "", "scout"},
		"seadex alone":          {healthstate.KindSeaDex, "", "seadex"},
		"anilist alone":         {healthstate.KindAniList, "", "anilist"},
		"mapping alone":         {healthstate.KindMapping, "", "mapping"},
		"indexer alone":         {healthstate.KindIndexer, "", "indexer"},
		"credentials alone":     {healthstate.KindCredentials, "", "credentials"},
		"store alone":           {healthstate.KindStore, "", "store"},
		"sonarr's walk":         {healthstate.KindArr, "sonarr", "arr:sonarr"},
		"radarr's walk":         {healthstate.KindArr, "radarr", "arr:radarr"},
		"sonarr's arr watch":    {healthstate.KindArrWatch, "sonarr", "arr_watch:sonarr"},
		"radarr's arr watch":    {healthstate.KindArrWatch, "radarr", "arr_watch:radarr"},
		"prowlarr's nyaa scope": {healthstate.KindProwlarr, "nyaa", "prowlarr:nyaa"},
		"prowlarr's ab scope":   {healthstate.KindProwlarr, "ab", "prowlarr:ab"},
		"a key holding a colon": {healthstate.KindProwlarr, "discord:alerts", "prowlarr:discord:alerts"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := healthstate.ComponentID(tc.kind, tc.key); got != tc.id {
				t.Errorf("ComponentID = %q, want %q", got, tc.id)
			}
			kind, key, err := healthstate.ParseComponentID(tc.id)
			if err != nil || kind != tc.kind || key != tc.key {
				t.Errorf("ParseComponentID(%q) = %q, %q, %v; want %q, %q", tc.id, kind, key, err, tc.kind, tc.key)
			}
		})
	}
	for name, id := range map[string]string{
		"an unknown kind":          "alert_delivery:discord:alerts",
		"a keyed kind with no key": "arr",
		"a keyed kind, empty key":  "arr_watch:",
		"a singleton given a key":  "scout:x",
		"empty":                    "",
	} {
		t.Run("refused: "+name, func(t *testing.T) {
			if _, _, err := healthstate.ParseComponentID(id); err == nil {
				t.Errorf("ParseComponentID(%q) accepted it", id)
			}
		})
	}
}
