package main

import (
	"errors"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/telemetry"
)

// TestFeedKeyRevoke drives the feed-key revoke through build.go's observer:
// the revoked key stops verifying, its silent pairs stop failing the indexer
// listener, its expected caller waits again from the revoke, and with no
// other key set the listener reads no_feed_key.
func TestFeedKeyRevoke(t *testing.T) {
	start := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	nyaa := "http://prowlarr.example.com:9696/1/api"
	both := settings.Connections{
		Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr.example.com:8989"},
		Radarr: settings.Arr{Enabled: true, URL: "http://radarr.example.com:7878"},
	}
	failing := healthstate.Verdict{State: healthstate.Failing, Reason: "read_gap"}

	t.Run("a revoked key's silent pairs stop failing and its caller waits", func(t *testing.T) {
		f := openListener(t)
		key := f.createKey(t, "Radarr", start)
		other := f.createKey(t, "Sonarr", start)
		f.save(t, &both, start)
		caller := settings.ExpectedCaller{Arr: "radarr", Route: settings.RouteDirect, KeyID: key}
		f.save(t, &settings.Indexer{NyaaTorznabURL: nyaa, ExpectedCallers: []settings.ExpectedCaller{caller}}, start)
		tv := telemetry.Pair{Class: telemetry.ClassTV, Key: telemetry.Key{ID: key}}
		movies := telemetry.Pair{Class: telemetry.ClassMovies, Key: telemetry.Key{ID: key}}
		reads := map[telemetry.Pair][]time.Time{
			tv:     {start.Add(5 * time.Minute)},
			movies: {start.Add(5 * time.Minute), start.Add(20 * time.Minute)},
		}
		silent := start.Add(3 * 24 * time.Hour)
		f.observe(t, reads, silent)
		if got, _ := f.condition(t); got != failing {
			t.Fatalf("verdict with the key's pairs silent for 3 days = %+v, want Failing read_gap", got)
		}

		f.revoke(t, key, silent.Add(time.Minute))
		if _, err := f.keys.Verify(t.Context(), "Radarr"); !errors.Is(err, feedkeys.ErrRefused) {
			t.Errorf("Verify(the revoked key) = %v, want ErrRefused", err)
		}
		if _, err := f.keys.Verify(t.Context(), "Sonarr"); err != nil {
			t.Errorf("Verify(key %d, not revoked) = %v, want it to read the feed", other, err)
		}
		f.observe(t, reads, silent.Add(2*time.Minute))
		if got, _ := f.condition(t); got != (healthstate.Verdict{State: healthstate.Unknown}) {
			t.Errorf("verdict just after the revoke, its reads still in the records = %+v, want Unknown", got)
		}
		d := f.detail(t)
		if len(d.Pairs) != 0 {
			t.Errorf("kept pairs after the revoke = %+v, want none", d.Pairs)
		}
		if len(d.Callers) != 1 || d.Callers[0].State != healthstate.CallerWaiting || !d.Callers[0].RecordedAt.Equal(silent.Add(time.Minute)) {
			t.Errorf("callers after the revoke = %+v, want one waiting since the revoke", d.Callers)
		}
	})

	t.Run("revoking a revoked key restarts nothing", func(t *testing.T) {
		f := openListener(t)
		key := f.createKey(t, "Radarr", start)
		f.save(t, &both, start)
		caller := settings.ExpectedCaller{Arr: "radarr", Route: settings.RouteDirect, KeyID: key}
		f.save(t, &settings.Indexer{NyaaTorznabURL: nyaa, ExpectedCallers: []settings.ExpectedCaller{caller}}, start)
		f.revoke(t, key, start.Add(time.Hour))
		f.revoke(t, key, start.Add(2*time.Hour))
		if got := f.callers(t); len(got) != 1 || got[0].RecordedAt != store.MillisOf(start.Add(time.Hour)) {
			t.Errorf("callers after a second revoke = %+v, want the one restarted at the first revoke", got)
		}
	})

	t.Run("revoking an absent key is refused", func(t *testing.T) {
		f := openListener(t)
		err := f.db.db.Write(t.Context(), feedkeys.OpWrite, func(tx *store.Tx) error { return f.ss.revokeFeedKey(tx, 7, start) })
		if !errors.Is(err, feedkeys.ErrNoKey) {
			t.Errorf("revoke of an absent key = %v, want ErrNoKey", err)
		}
	})

	t.Run("revoking the last key with no environment key reads no_feed_key", func(t *testing.T) {
		f := openListener(t)
		f.keys = f.ss.feedKeys.Verifier(f.db.db, "")
		key := f.createKey(t, "Sonarr", start)
		f.save(t, &both, start)
		f.save(t, &settings.Indexer{NyaaTorznabURL: nyaa}, start)
		f.observe(t, nil, start.Add(time.Minute))
		if got, _ := f.condition(t); got != (healthstate.Verdict{State: healthstate.OK}) {
			t.Fatalf("verdict with one stored key = %+v, want OK", got)
		}
		f.revoke(t, key, start.Add(time.Hour))
		f.observe(t, nil, start.Add(time.Hour+time.Minute))
		if got, _ := f.condition(t); got != (healthstate.Verdict{State: healthstate.Failing, Reason: "no_feed_key"}) {
			t.Errorf("verdict with every stored key revoked = %+v, want Failing no_feed_key", got)
		}
	})
}
