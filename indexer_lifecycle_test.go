package main

import (
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/telemetry"
)

// TestIndexerListenerLifecycle walks the indexer listener's component
// through one life: configured, its arr enabled, read, disabled, enabled
// again, silent, read again, its key revoked, a stray pair forgotten, and
// unconfigured. After each step it checks the component's condition, each
// stored expected caller and each kept pair.
func TestIndexerListenerLifecycle(t *testing.T) {
	start := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) time.Time { return start.Add(d) }
	f := openListener(t)
	key := f.createKey(t, "Sonarr", start)
	sonarrURL := "http://sonarr.example.com:8989"
	sonarrOn := settings.Connections{Sonarr: settings.Arr{Enabled: true, URL: sonarrURL}}
	sonarrOff := settings.Connections{Sonarr: settings.Arr{URL: sonarrURL}}
	caller := []settings.ExpectedCaller{{Arr: "sonarr", Route: settings.RouteDirect, KeyID: key}}
	configured := settings.Indexer{NyaaTorznabURL: "http://prowlarr.example.com:9696/1/api", ExpectedCallers: caller}
	tvKey := telemetry.Pair{Class: telemetry.ClassTV, Key: telemetry.Key{ID: key}}
	tvEnv := telemetry.Pair{Class: telemetry.ClassTV, Key: telemetry.Key{Env: true}}

	ok := healthstate.Verdict{State: healthstate.OK}
	unknown := healthstate.Verdict{State: healthstate.Unknown}
	type callerWant struct {
		recorded time.Time
		state    healthstate.CallerState
	}
	type pairWant struct {
		id    healthstate.PairID
		state healthstate.State
	}
	waiting := func(d time.Duration) []callerWant {
		return []callerWant{{at(d), healthstate.CallerWaiting}}
	}

	// records stands for the request records: they only grow, and the walk
	// stays inside their 14 days.
	records := map[telemetry.Pair][]time.Time{}
	read := func(p telemetry.Pair, ds ...time.Duration) func(*testing.T) {
		return func(*testing.T) {
			for _, d := range ds {
				records[p] = append(records[p], at(d))
			}
		}
	}
	save := func(p settings.Part, d time.Duration) func(*testing.T) {
		return func(t *testing.T) { f.save(t, p, at(d)) }
	}
	revoke := func(d time.Duration) func(*testing.T) {
		return func(t *testing.T) { f.revoke(t, key, at(d)) }
	}
	forgetStray := func(d time.Duration) func(*testing.T) {
		return func(t *testing.T) {
			f.write(t, opTestAction, func(tx *store.Tx) error { return f.ss.health.ForgetPair(tx, pairID(tvEnv), at(d)) })
		}
	}
	steps := []struct {
		act     []func(*testing.T)
		name    string
		callers []callerWant
		pairs   []pairWant
		verdict healthstate.Verdict
		observe time.Duration
		found   bool
	}{
		{
			name: "configured with Sonarr disabled", act: []func(*testing.T){save(&sonarrOff, 0), save(&configured, 0)},
			observe: time.Minute, found: true, verdict: ok,
		},
		{
			name: "Sonarr enabled", act: []func(*testing.T){save(&sonarrOn, 10*time.Minute)},
			observe: 11 * time.Minute, found: true, verdict: unknown, callers: waiting(10 * time.Minute),
		},
		{
			name: "read twice 15 minutes apart", act: []func(*testing.T){read(tvKey, 20*time.Minute, 35*time.Minute)},
			observe: 36 * time.Minute, found: true, verdict: ok,
			callers: []callerWant{{at(10 * time.Minute), healthstate.CallerOK}},
			pairs:   []pairWant{{pairID(tvKey), healthstate.OK}},
		},
		{
			name: "Sonarr disabled, before the next observation", act: []func(*testing.T){save(&sonarrOff, time.Hour)},
			found: true, verdict: ok,
		},
		{
			name: "observed while Sonarr is disabled", observe: time.Hour + time.Minute, found: true, verdict: ok,
		},
		{
			name: "Sonarr enabled again", act: []func(*testing.T){save(&sonarrOn, 2*time.Hour)},
			observe: 2*time.Hour + time.Minute, found: true, verdict: unknown, callers: waiting(2 * time.Hour),
		},
		{
			name: "no read for 23 hours since the enable", observe: 25*time.Hour + time.Minute,
			found: true, verdict: unknown, callers: waiting(2 * time.Hour),
		},
		{
			name: "no read for 24 hours since the enable", observe: 26 * time.Hour, found: true,
			verdict: healthstate.Verdict{State: healthstate.Failing, Reason: "caller_not_read"},
			callers: []callerWant{{at(2 * time.Hour), healthstate.CallerNotRead}},
		},
		{
			name: "read twice again", act: []func(*testing.T){read(tvKey, 27*time.Hour, 27*time.Hour+15*time.Minute)},
			observe: 27*time.Hour + 16*time.Minute, found: true, verdict: ok,
			callers: []callerWant{{at(2 * time.Hour), healthstate.CallerOK}},
			pairs:   []pairWant{{pairID(tvKey), healthstate.OK}},
		},
		{
			name: "its key revoked", act: []func(*testing.T){revoke(28 * time.Hour)},
			observe: 28*time.Hour + time.Minute, found: true, verdict: unknown, callers: waiting(28 * time.Hour),
		},
		{
			name: "a stray read with the env key", act: []func(*testing.T){read(tvEnv, 28*time.Hour+5*time.Minute)},
			observe: 28*time.Hour + 6*time.Minute, found: true, verdict: unknown, callers: waiting(28 * time.Hour),
			pairs: []pairWant{{pairID(tvEnv), healthstate.OK}},
		},
		{
			name: "the stray pair forgotten", act: []func(*testing.T){forgetStray(28*time.Hour + 10*time.Minute)},
			observe: 28*time.Hour + 11*time.Minute, found: true, verdict: unknown, callers: waiting(28 * time.Hour),
		},
		{
			name: "unconfigured, before the next observation",
			act:  []func(*testing.T){save(&settings.Indexer{ExpectedCallers: caller}, 29*time.Hour)},
		},
		{
			name: "observed while unconfigured", observe: 29*time.Hour + time.Minute, found: true,
			verdict: healthstate.Verdict{State: healthstate.NotConfigured},
		},
	}
	for _, s := range steps {
		t.Run(s.name, func(t *testing.T) {
			for _, act := range s.act {
				act(t)
			}
			if s.observe != 0 {
				f.observe(t, records, at(s.observe))
			}
			got, found := f.condition(t)
			if found != s.found || got != s.verdict {
				t.Errorf("condition = %+v (found %t), want %+v (found %t)", got, found, s.verdict, s.found)
			}
			d := f.detail(t)
			var callers []callerWant
			for _, c := range d.Callers {
				callers = append(callers, callerWant{c.RecordedAt, c.State})
			}
			if !slices.Equal(callers, s.callers) {
				t.Errorf("callers = %+v, want %+v", callers, s.callers)
			}
			var pairs []pairWant
			for _, p := range d.Pairs {
				pairs = append(pairs, pairWant{p.ID, p.State})
			}
			if !slices.Equal(pairs, s.pairs) {
				t.Errorf("kept pairs = %+v, want %+v", pairs, s.pairs)
			}
		})
	}
}
