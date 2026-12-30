//go:build seadex_scout_e2e

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrcmd"
	"github.com/cplieger/seadex-scout/internal/fakeup"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// TestE2EDaemonOneClock composes the e2e daemon as run does, on an e2eClock
// five years past the wall clock: the run rows, the grab log and the grab
// batches all stamp e2eClock.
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
	db, err := store.Open(t.Context(), t.TempDir(), store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	k := view.Key{Arr: "sonarr", AniListID: 1}
	var run, batch, grab uint64
	if err := db.Write(t.Context(), opHarness, func(tx *store.Tx) (werr error) {
		rec := startedRun(passes.KindFull, passes.SourceTimer, d.clock.Now())
		if run, werr = rec.ID, d.schema.runs.Begin(tx, rec); werr != nil {
			return werr
		}
		batch, werr = d.schema.batches.Begin(tx, arrcmd.Credential{Kind: arrcmd.CredentialSession, ID: "s"}, []view.Key{k})
		if werr != nil {
			return werr
		}
		grab, werr = d.schema.grabs.Request(tx, &grablog.Attempt{Copy: k, GUID: "guid", BatchID: batch})
		return werr
	}); err != nil {
		t.Fatal(err)
	}
	if d.seed == nil {
		t.Fatal("the settings from the environment give no seed")
	}
	if err := d.seed(t.Context(), db, d.schema.settings); err != nil {
		t.Fatal(err)
	}
	if err := startTransaction(t.Context(), db, &d.schema); err != nil {
		t.Fatal(err)
	}

	stamps := map[string]time.Time{}
	if err := db.View(t.Context(), func(r *store.ReadTx) error {
		rec, _, rerr := d.schema.runs.Run(r, run)
		if rerr != nil {
			return rerr
		}
		stamps["the interrupted run's close"] = rec.At
		g, found, rerr := d.schema.grabs.LastAttempt(r, k)
		if rerr != nil || !found || g.ID != grab {
			return fmt.Errorf("the grab %d reads %+v (found %t): %w", grab, g, found, rerr)
		}
		stamps["the grab's request"], stamps["the grab's interrupted answer"] = g.RequestedAt, g.AnsweredAt
		b, _, rerr := d.schema.batches.Batch(r, batch)
		if rerr != nil {
			return rerr
		}
		stamps["the batch's start"], stamps["the batch's interrupted end"] = b.Started, b.Ended
		conn, rerr := d.schema.settings.Connections(r.SQL())
		if conn.Sonarr.PublicURL != "https://sonarr.example.com" {
			t.Errorf("Sonarr is saved as %+v, want the one of the environment", conn.Sonarr)
		}
		return rerr
	}); err != nil {
		t.Fatal(err)
	}
	for name, at := range stamps {
		if at.Before(floor) {
			t.Errorf("%s = %v, want e2eClock's time, after %v", name, at, floor)
		}
	}
}
