package healthstate_test

import (
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
)

type ruleCase[F any] struct {
	facts F
	want  healthstate.Verdict
}

func runRule[F any](t *testing.T, rule func(F) healthstate.Verdict, cases map[string]ruleCase[F]) {
	t.Helper()
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := rule(tc.facts); got != tc.want {
				t.Errorf("verdict = %+v, want %+v", got, tc.want)
			}
		})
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
			Now: t0, Started: t0.Add(-time.Hour), Deadline: t0.Add(time.Hour),
			LastCompletedFull: t0.Add(-time.Hour), LastRun: run,
		}
	}
	deadline := fresh(healthstate.RunOK)
	deadline.Deadline = t0.Add(-time.Second)
	stale := fresh(healthstate.RunOK)
	stale.LastCompletedFull = t0.Add(-healthstate.FullCheckStale - time.Second)
	atStale := fresh(healthstate.RunOK)
	atStale.LastCompletedFull = t0.Add(-healthstate.FullCheckStale)
	neverSinceStart := fresh(healthstate.RunNone)
	neverSinceStart.LastCompletedFull, neverSinceStart.Started = time.Time{}, t0.Add(-healthstate.FullCheckStale-time.Second)
	runRule(t, healthstate.Scout, map[string]ruleCase[healthstate.ScoutFacts]{
		"unknown before the first pass":                          {fresh(healthstate.RunNone), v(healthstate.Unknown, "")},
		"ok after an ok pass":                                    {fresh(healthstate.RunOK), v(healthstate.OK, "")},
		"degraded after a degraded pass":                         {fresh(healthstate.RunDegraded), v(healthstate.Degraded, "pass_degraded")},
		"degraded after an interrupted pass":                     {fresh(healthstate.RunInterrupted), v(healthstate.Degraded, "pass_interrupted")},
		"failing after a failed pass":                            {fresh(healthstate.RunFailed), v(healthstate.Failing, "pass_failed")},
		"failing once the deadline passed":                       {deadline, v(healthstate.Failing, "deadline_passed")},
		"failing once the last full check is over 72 h":          {stale, v(healthstate.Failing, "full_check_stale")},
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
	runRule(t, healthstate.Arr, map[string]ruleCase[healthstate.ArrFacts]{
		"not configured":                              {healthstate.ArrFacts{Walk: healthstate.WalkComplete}, v(healthstate.NotConfigured, "")},
		"unknown before the first full check":         {arr(healthstate.WalkNone, 0, 0), v(healthstate.Unknown, "")},
		"ok after a complete walk":                    {arr(healthstate.WalkComplete, 0, 0), v(healthstate.OK, "")},
		"failing on a failed walk":                    {arr(healthstate.WalkFailed, 0, 0), v(healthstate.Failing, "walk_failed")},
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
		f := healthstate.MappingFacts{Observed: true, Refused: true, Now: t0, LastGood: t0.Add(-lastGood), PassInterval: pass}
		if runAge > 0 {
			f.RunStart = t0.Add(-runAge)
		}
		return f
	}
	stale := vc(healthstate.Failing, "mapping_stale", degradation.MappingStale)
	runRule(t, healthstate.Mapping, map[string]ruleCase[healthstate.MappingFacts]{
		"unknown before the first load":                 {healthstate.MappingFacts{}, v(healthstate.Unknown, "")},
		"ok on a good check":                            {healthstate.MappingFacts{Observed: true, Now: t0, LastGood: t0, PassInterval: pass}, v(healthstate.OK, "")},
		"degraded on one failure after a quiet stretch": {run(3*time.Hour, 0), v(healthstate.Degraded, "mapping_stale")},
		"degraded eight intervals into the run":         {run(3*time.Hour, limit), v(healthstate.Degraded, "mapping_stale")},
		"failing past eight intervals into the run":     {run(3*time.Hour, limit+time.Second), stale},
		"a later good check restarts the count":         {run(pass, limit+time.Second), v(healthstate.Degraded, "mapping_stale")},
		"trigger-only one failure is degraded":          {healthstate.MappingFacts{Observed: true, Refused: true, Now: t0, LastGood: t0.Add(-3 * time.Hour)}, v(healthstate.Degraded, "mapping_stale")},
		"failing with no good check known":              {healthstate.MappingFacts{Observed: true, Refused: true, Now: t0, PassInterval: pass}, stale},
	})
}

func TestIndexerRule(t *testing.T) {
	now := t0
	// lastReadAgo builds a pair whose reads are spaced by every and whose
	// last read was silence before now.
	lastReadAgo := func(silence time.Duration, intervals int, every time.Duration) healthstate.ReadPair {
		last := now.Add(-silence)
		out := make([]time.Time, intervals+1)
		for i := range out {
			out[i] = last.Add(-time.Duration(intervals-i) * every)
		}
		return healthstate.ReadPair{Reads: out}
	}
	f := func(pairs ...healthstate.ReadPair) healthstate.IndexerFacts {
		return healthstate.IndexerFacts{Now: now, Configured: true, Pairs: pairs}
	}
	runRule(t, healthstate.Indexer, map[string]ruleCase[healthstate.IndexerFacts]{
		"not configured":                                                {healthstate.IndexerFacts{Now: now}, v(healthstate.NotConfigured, "")},
		"ok with no pair yet":                                           {f(), v(healthstate.OK, "")},
		"failing when the listener failed":                              {healthstate.IndexerFacts{Now: now, Configured: true, ListenerFailed: true}, v(healthstate.Failing, "listener_failed")},
		"failing with no feed key":                                      {healthstate.IndexerFacts{Now: now, Configured: true, NoFeedKey: true}, v(healthstate.Failing, "no_feed_key")},
		"degraded on a rejected bad key":                                {healthstate.IndexerFacts{Now: now, Configured: true, BadAPIKey24h: 1}, v(healthstate.Degraded, "bad_apikey")},
		"degraded on a truncation fault":                                {healthstate.IndexerFacts{Now: now, Configured: true, Truncation: true}, v(healthstate.Degraded, "truncation")},
		"one read takes the assumed median: ok just under 8 h":          {f(lastReadAgo(8*time.Hour-time.Second, 0, 0)), v(healthstate.OK, "")},
		"one read takes the assumed median: degraded at 8 h":            {f(lastReadAgo(8*time.Hour, 0, 0)), v(healthstate.Degraded, "read_gap")},
		"one read takes the assumed median: failing at 24 h":            {f(lastReadAgo(24*time.Hour, 0, 0)), v(healthstate.Failing, "read_gap")},
		"two intervals take the assumed median: degraded at 8 h":        {f(lastReadAgo(8*time.Hour, 2, 15*time.Minute)), v(healthstate.Degraded, "read_gap")},
		"two intervals take the assumed median: failing at 24 h":        {f(lastReadAgo(24*time.Hour, 2, 15*time.Minute)), v(healthstate.Failing, "read_gap")},
		"three intervals take their median: ok under the 1 h floor":     {f(lastReadAgo(time.Hour-time.Second, 3, 15*time.Minute)), v(healthstate.OK, "")},
		"three intervals take their median: degraded at the 1 h floor":  {f(lastReadAgo(time.Hour, 3, 15*time.Minute)), v(healthstate.Degraded, "read_gap")},
		"three intervals take their median: failing at the 6 h floor":   {f(lastReadAgo(6*time.Hour, 3, 15*time.Minute)), v(healthstate.Failing, "read_gap")},
		"three 30 m intervals: degraded at 4 x median (2 h)":            {f(lastReadAgo(2*time.Hour, 3, 30*time.Minute)), v(healthstate.Degraded, "read_gap")},
		"three 1 h intervals: degraded at 4 h, not failing before 12 h": {f(lastReadAgo(12*time.Hour-time.Second, 3, time.Hour)), v(healthstate.Degraded, "read_gap")},
		"three 1 h intervals: failing at 12 x median":                   {f(lastReadAgo(12*time.Hour, 3, time.Hour)), v(healthstate.Failing, "read_gap")},
		"the worst pair decides": {
			f(lastReadAgo(time.Minute, 3, 15*time.Minute), lastReadAgo(24*time.Hour, 0, 0)), v(healthstate.Failing, "read_gap"),
		},
	})
}

func TestIndexerExpectedCallers(t *testing.T) {
	now := t0
	sonarr := func(recorded time.Duration, reads ...time.Duration) healthstate.CallerFacts {
		c := healthstate.CallerFacts{Arr: "sonarr", RecordedAt: now.Add(-recorded)}
		for _, ago := range reads {
			c.Reads = append(c.Reads, now.Add(-ago))
		}
		return c
	}
	f := func(callers ...healthstate.CallerFacts) healthstate.IndexerFacts {
		x := healthstate.IndexerFacts{Now: now, Configured: true, Callers: callers}
		for _, c := range callers {
			if len(c.Reads) > 0 {
				x.Pairs = append(x.Pairs, healthstate.ReadPair{Reads: c.Reads})
			}
		}
		return x
	}
	with := func(x healthstate.IndexerFacts, mod func(*healthstate.IndexerFacts)) healthstate.IndexerFacts {
		mod(&x)
		return x
	}
	day := 24 * time.Hour
	runRule(t, healthstate.Indexer, map[string]ruleCase[healthstate.IndexerFacts]{
		"unknown before the first read":                     {f(sonarr(time.Hour)), v(healthstate.Unknown, "")},
		"unknown after one read (probably the test)":        {f(sonarr(time.Hour, 50*time.Minute)), v(healthstate.Unknown, "")},
		"unknown at a second read 9 m 59 s after the first": {f(sonarr(time.Hour, 50*time.Minute, 50*time.Minute-(9*time.Minute+59*time.Second))), v(healthstate.Unknown, "")},
		"ok at a second read exactly 10 minutes later":      {f(sonarr(time.Hour, 50*time.Minute, 40*time.Minute)), v(healthstate.OK, "")},
		"ok once read twice, in any order":                  {f(sonarr(time.Hour, 40*time.Minute, 50*time.Minute)), v(healthstate.OK, "")},
		"unknown just inside the day with no read":          {f(sonarr(day - time.Second)), v(healthstate.Unknown, "")},
		"failing at exactly 24 h with no read":              {f(sonarr(day)), v(healthstate.Failing, "caller_not_read")},
		"failing at exactly 24 h with one read":             {f(sonarr(day, day-5*time.Minute)), v(healthstate.Failing, "caller_read_once")},
		"a read before the recording does not count":        {f(sonarr(time.Hour, 2*time.Hour, 30*time.Minute)), v(healthstate.Unknown, "")},
		"ok reads before a new recording do not carry":      {f(sonarr(day, 2*day, 2*day-15*time.Minute)), v(healthstate.Failing, "caller_not_read")},
		"an ok caller still follows the read gap":           {f(sonarr(3*day, 2*day, 2*day-15*time.Minute)), v(healthstate.Failing, "read_gap")},
		"a failing caller outranks a failing read gap": {
			with(f(sonarr(day)), func(x *healthstate.IndexerFacts) {
				x.Pairs = []healthstate.ReadPair{{Reads: []time.Time{now.Add(-day)}}}
			}),
			v(healthstate.Failing, "caller_not_read"),
		},
		"a waiting caller does not hide a bad key": {
			with(f(sonarr(time.Hour)), func(x *healthstate.IndexerFacts) { x.BadAPIKey24h = 1 }),
			v(healthstate.Degraded, "bad_apikey"),
		},
		"a waiting caller does not hide a degraded read gap": {
			with(f(sonarr(time.Hour)), func(x *healthstate.IndexerFacts) {
				x.Pairs = []healthstate.ReadPair{{Reads: []time.Time{now.Add(-8 * time.Hour)}}}
			}),
			v(healthstate.Degraded, "read_gap"),
		},
		"the listener outranks a failing caller": {
			with(f(sonarr(day)), func(x *healthstate.IndexerFacts) { x.ListenerFailed = true }),
			v(healthstate.Failing, "listener_failed"),
		},
		"one caller failing among ok ones": {
			f(sonarr(time.Hour, 50*time.Minute, 30*time.Minute), healthstate.CallerFacts{Arr: "radarr", RecordedAt: now.Add(-day)}),
			v(healthstate.Failing, "caller_not_read"),
		},
		"not configured whatever the callers": {
			with(f(sonarr(day)), func(x *healthstate.IndexerFacts) { x.Configured = false }),
			v(healthstate.NotConfigured, ""),
		},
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

func TestStoreRule(t *testing.T) {
	runRule(t, healthstate.Store, map[string]ruleCase[healthstate.StoreFacts]{
		"ok":                                {healthstate.StoreFacts{}, v(healthstate.OK, "")},
		"failing on a corrupt table":        {healthstate.StoreFacts{Corrupt: []string{"inputs.library"}}, v(healthstate.Failing, "store_corrupt")},
		"degraded when the backup failed":   {healthstate.StoreFacts{BackupFailed: true}, v(healthstate.Degraded, "backup_failed")},
		"a corrupt table outranks a backup": {healthstate.StoreFacts{BackupFailed: true, Corrupt: []string{"inputs.library"}}, v(healthstate.Failing, "store_corrupt")},
	})
}

func TestCredentialsRule(t *testing.T) {
	runRule(t, healthstate.Credentials, map[string]ruleCase[healthstate.CredentialsFacts]{
		"ok":                                 {healthstate.CredentialsFacts{}, v(healthstate.OK, "")},
		"degraded on rejected feed requests": {healthstate.CredentialsFacts{FeedRejected24h: 3}, v(healthstate.Degraded, "feed_key_rejected")},
		"degraded while the second factor is off":  {healthstate.CredentialsFacts{SecondFactorOff: true}, v(healthstate.Degraded, "second_factor_off")},
		"degraded on a sign-in from outside":       {healthstate.CredentialsFacts{SecondFactorOff: true, OutsideSignIn: "owner"}, v(healthstate.Degraded, "second_factor_off_public")},
		"an outside sign-in outranks the feed":     {healthstate.CredentialsFacts{SecondFactorOff: true, OutsideSignIn: "owner", FeedRejected24h: 3}, v(healthstate.Degraded, "second_factor_off_public")},
		"refused feed requests outrank the switch": {healthstate.CredentialsFacts{SecondFactorOff: true, FeedRejected24h: 3}, v(healthstate.Degraded, "feed_key_rejected")},
	})
}

// TestHostSettingRefused: a refused allowed-hosts entry makes an OK or
// Unknown Credentials verdict Degraded host_setting_refused, and leaves a
// Failing or Degraded verdict's own reason.
func TestHostSettingRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		in      healthstate.Verdict
		refused int
		want    healthstate.Verdict
	}{
		"ok with none refused":            {v(healthstate.OK, ""), 0, v(healthstate.OK, "")},
		"ok with one refused":             {v(healthstate.OK, ""), 1, v(healthstate.Degraded, "host_setting_refused")},
		"unknown with two refused":        {v(healthstate.Unknown, ""), 2, v(healthstate.Degraded, "host_setting_refused")},
		"a key turned off outranks it":    {v(healthstate.Failing, "credential_disabled"), 1, v(healthstate.Failing, "credential_disabled")},
		"a degraded reason keeps its own": {v(healthstate.Degraded, "feed_key_rejected"), 1, v(healthstate.Degraded, "feed_key_rejected")},
	} {
		t.Run(name, func(t *testing.T) {
			if got := healthstate.HostSettingRefused(tc.in, tc.refused); got != tc.want {
				t.Errorf("HostSettingRefused(%+v, %d) = %+v, want %+v", tc.in, tc.refused, got, tc.want)
			}
		})
	}
}

// TestGateReadsJudge: a gate's state read when /api/health answers turns a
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
	refused := func(ids ...string) *healthstate.GateReads { return &healthstate.GateReads{Refused: ids} }
	for name, tc := range map[string]struct {
		reads *healthstate.GateReads
		id    string
		in    healthstate.Verdict
		want  healthstate.Verdict
	}{
		"no reads leave the verdict":                {nil, "prowlarr:nyaa", ok, ok},
		"a held scope is degraded":                  {reads("prowlarr:nyaa", held), "prowlarr:nyaa", ok, v(healthstate.Degraded, "held")},
		"a cooling scope is degraded":               {reads("prowlarr:nyaa", cooling), "prowlarr:nyaa", ok, v(healthstate.Degraded, "cooling")},
		"a scope whose key waits is degraded":       {reads("prowlarr:ab", waiting), "prowlarr:ab", ok, v(healthstate.Degraded, "credential_wait")},
		"a scope whose key is off is failing":       {reads("prowlarr:nyaa", off), "prowlarr:nyaa", v(healthstate.Degraded, "request_failed"), v(healthstate.Failing, "credential_disabled")},
		"an unobserved scope whose key is off":      {reads("prowlarr:nyaa", off), "prowlarr:nyaa", v(healthstate.Unknown, ""), v(healthstate.Failing, "credential_disabled")},
		"a hold outranks a scope's own degraded":    {reads("prowlarr:nyaa", held), "prowlarr:nyaa", v(healthstate.Degraded, "harvest_latched"), v(healthstate.Degraded, "held")},
		"a scope not configured stays":              {reads("prowlarr:nyaa", off), "prowlarr:nyaa", v(healthstate.NotConfigured, ""), v(healthstate.NotConfigured, "")},
		"another scope's gate leaves it":            {reads("prowlarr:ab", off), "prowlarr:nyaa", ok, ok},
		"a pool's hold reads held":                  {reads("anilist", poolHeld), "anilist", ok, v(healthstate.Degraded, "held")},
		"a held SeaDex is degraded":                 {reads("seadex", held), "seadex", ok, v(healthstate.Degraded, "held")},
		"a cooling AniList is degraded":             {reads("anilist", cooling), "anilist", ok, v(healthstate.Degraded, "cooling")},
		"a failing SeaDex stays failing":            {reads("seadex", held), "seadex", vc(healthstate.Failing, "", degradation.SeaDexUnreachable), vc(healthstate.Failing, "", degradation.SeaDexUnreachable)},
		"a held arr keeps its walk's verdict":       {reads("arr:sonarr", held), "arr:sonarr", ok, ok},
		"a held arr watch keeps its ticks' verdict": {reads("arr_watch:sonarr", held), "arr_watch:sonarr", ok, ok},
		"a held mapping keeps its own verdict":      {reads("mapping", held), "mapping", ok, ok},
		"a key turned off fails credentials":        {keys(healthstate.KeyRead{Code: callgate.StateCredentialDisabled}), "credentials", v(healthstate.Degraded, "second_factor_off"), v(healthstate.Failing, "credential_disabled")},
		"a waiting key degrades credentials":        {keys(healthstate.KeyRead{Code: callgate.StateCredentialWait, Until: until}), "credentials", ok, v(healthstate.Degraded, "credential_wait")},
		"a key off outranks a waiting one":          {keys(healthstate.KeyRead{Code: callgate.StateCredentialWait}, healthstate.KeyRead{Code: callgate.StateCredentialDisabled}), "credentials", ok, v(healthstate.Failing, "credential_disabled")},
		"a waiting key outranks the stored reasons": {keys(healthstate.KeyRead{Code: callgate.StateCredentialWait}), "credentials", v(healthstate.Degraded, "feed_key_rejected"), v(healthstate.Degraded, "credential_wait")},
		"accepted keys leave credentials":           {keys(healthstate.KeyRead{}), "credentials", v(healthstate.Degraded, "feed_key_rejected"), v(healthstate.Degraded, "feed_key_rejected")},
		"a refused URL fails its arr":               {refused("arr:sonarr"), "arr:sonarr", ok, v(healthstate.Failing, "destination_refused")},
		"a refused URL outranks the walk's failure": {refused("arr:sonarr"), "arr:sonarr", v(healthstate.Failing, "walk_failed"), v(healthstate.Failing, "destination_refused")},
		"a refused URL fails an unobserved scope":   {refused("prowlarr:ab"), "prowlarr:ab", v(healthstate.Unknown, ""), v(healthstate.Failing, "destination_refused")},
		"a refused URL leaves another connection":   {refused("arr:sonarr"), "arr:radarr", ok, ok},
		"a scope with no URL stays not configured":  {refused("prowlarr:ab"), "prowlarr:ab", v(healthstate.NotConfigured, ""), v(healthstate.NotConfigured, "")},
		"keys turn unobserved credentials":          {keys(healthstate.KeyRead{Code: callgate.StateCredentialDisabled}), "credentials", v(healthstate.Unknown, ""), v(healthstate.Failing, "credential_disabled")},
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
		"SEADEX_SCOUT_PROWLARR_KEY": {Code: callgate.StateCredentialDisabled},
	}}
	if got, want := g.KeysOff(), []string{"SEADEX_SCOUT_PROWLARR_KEY", "SONARR_API_KEY"}; !slices.Equal(got, want) {
		t.Errorf("KeysOff = %v, want %v: the keys turned off, by name, and no waiting one", got, want)
	}
	if got := (*healthstate.GateReads)(nil).KeysOff(); got != nil {
		t.Errorf("nil reads' KeysOff = %v, want none", got)
	}
}

func TestGateReadsJudgedListsARefusedConnection(t *testing.T) {
	g := &healthstate.GateReads{Gates: map[string]callgate.State{"seadex": {}}, Refused: []string{"prowlarr:nyaa"}}
	if got, want := g.Judged(), []string{"credentials", "prowlarr:nyaa", "seadex"}; !slices.Equal(got, want) {
		t.Errorf("Judged = %v, want %v", got, want)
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

// TestKindUpstream: the upstreams are the per-call clients, SeaDex,
// AniList, the animap mapping, the arrs and Prowlarr's scopes; the arr
// watch reads through its arr's client, so its calls are the arr's.
func TestKindUpstream(t *testing.T) {
	for kind, want := range map[healthstate.Kind]bool{
		healthstate.KindSeaDex: true, healthstate.KindAniList: true, healthstate.KindMapping: true,
		healthstate.KindArr: true, healthstate.KindProwlarr: true,
		healthstate.KindScout: false, healthstate.KindIndexer: false, healthstate.KindCredentials: false,
		healthstate.KindStore: false, healthstate.KindArrWatch: false,
	} {
		t.Run(string(kind), func(t *testing.T) {
			if got := kind.Upstream(); got != want {
				t.Errorf("%s.Upstream() = %t, want %t", kind, got, want)
			}
		})
	}
}
