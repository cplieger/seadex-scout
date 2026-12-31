//go:build seadex_scout_e2e

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/fakeup"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
)

// TestE2EDaemonOneClock composes the e2e daemon as run does, on an e2eClock
// five years past the wall clock: the run rows stamp e2eClock.
func TestE2EDaemonOneClock(t *testing.T) {
	saved := e2eClock
	e2eClock = fakeup.NewClock()
	t.Cleanup(func() { e2eClock, testDeps, testClock = saved, nil, nil })
	e2eClock.Advance(5 * 365 * 24 * time.Hour)
	floor := time.Now().Add(4 * 365 * 24 * time.Hour)

	f := fakeup.Start()
	t.Cleanup(f.Close)
	ca := filepath.Join(t.TempDir(), "animap.pem")
	if err := os.WriteFile(ca, f.Animap.CertPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envDataDir.String(), t.TempDir())
	t.Setenv(testSeaDexEnv, f.SeaDex.URL())
	t.Setenv(testAniListEnv, f.AniList.URL())
	t.Setenv(testAnimapEnv, f.Animap.URL())
	t.Setenv(testAnimapCAEnv, ca)
	t.Setenv(testConnectionsEnv, `{"sonarr": {"public_url": "https://sonarr.example.com"}}`)
	if err := applyTestHooks(); err != nil {
		t.Fatal(err)
	}

	d, err := daemonDeps(nil, daemonClock(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c, err := openCopies(&d)
	if err != nil {
		t.Fatal(err)
	}
	db, err := c.files.Open(t.Context(), c.calls.Found)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	run := startedRun(passes.KindFull, passes.SourceTimer, d.clock.Now())
	if err := db.Write(t.Context(), opHarness, func(tx *store.Tx) error {
		return d.schema.runs.Begin(tx, run)
	}); err != nil {
		t.Fatal(err)
	}
	if d.seed == nil {
		t.Fatal("the settings from the environment give no seed")
	}
	if err := d.seed(t.Context(), db, d.schema.settings); err != nil {
		t.Fatal(err)
	}
	if err := startTransaction(t.Context(), db, &d.schema, c); err != nil {
		t.Fatal(err)
	}

	if err := db.View(t.Context(), func(r *store.ReadTx) error {
		rec, _, rerr := d.schema.runs.Run(r, run.ID)
		if rerr != nil {
			return rerr
		}
		if rec.At.Before(floor) {
			t.Errorf("the interrupted run's close = %v, want e2eClock's time, after %v", rec.At, floor)
		}
		conn, rerr := d.schema.settings.Connections(r.SQL())
		if conn.Sonarr.PublicURL != "https://sonarr.example.com" {
			t.Errorf("Sonarr is saved as %+v, want the one of the environment", conn.Sonarr)
		}
		return rerr
	}); err != nil {
		t.Fatal(err)
	}
}
