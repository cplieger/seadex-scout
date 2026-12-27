//go:build seadex_scout_e2e

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/arrcmd"
	"github.com/cplieger/seadex-scout/internal/fakeup"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// TestE2EDaemonOneClock composes the e2e daemon as run does, on an e2eClock
// five years past the wall clock: the run rows, the grab log, the grab
// batches and the seeded Security part all stamp e2eClock.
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
	t.Setenv(testSeaDexEnv, f.SeaDex.URL())
	t.Setenv(testAniListEnv, f.AniList.URL())
	t.Setenv(testAnimapEnv, f.Animap.URL())
	t.Setenv(testAnimapCAEnv, ca)
	t.Setenv(testSecurityEnv, `{"session_idle_minutes": 30}`)
	if err := applyTestHooks(); err != nil {
		t.Fatal(err)
	}

	d, err := daemonDeps(nil, daemonClock())
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "seadex-scout.db"), d.schema.schema, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	k := view.Key{Arr: "sonarr", AniListID: 1}
	var run, batch uint64
	if err := db.Write(t.Context(), opTestGrab, func(tx *store.Tx) (werr error) {
		rec := startedRun(passes.KindFull, passes.SourceTimer, d.clock.Now())
		if run, werr = rec.ID, d.schema.runs.Begin(tx, rec); werr != nil {
			return werr
		}
		batch, werr = d.schema.batches.Begin(tx, arrcmd.Credential{Kind: arrcmd.CredentialSession, ID: "s"}, []view.Key{k})
		return werr
	}); err != nil {
		t.Fatal(err)
	}
	grab := applyGrabs(t, db, d.schema.grabs, grablog.Request{Copy: k, GUID: "guid", Attempt: grablog.Attempt{BatchID: batch}})[0]
	if d.seed == nil {
		t.Fatal("the Security part from the environment gives no seed")
	}
	if err := d.seed(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := startTransaction(t.Context(), db, &d.schema); err != nil {
		t.Fatal(err)
	}

	stamps := map[string]time.Time{}
	if err := db.View(t.Context(), func(r *bolttable.ReadTx) error {
		rec, _, rerr := d.schema.runs.Run(r, run)
		if rerr != nil {
			return rerr
		}
		stamps["the interrupted run's close"] = rec.At
		g, _, rerr := d.schema.grabs.Record(r, grab)
		if rerr != nil {
			return rerr
		}
		stamps["the grab's creation"], stamps["the grab's interrupted answer"] = g.CreatedAt, g.AnsweredAt
		b, _, rerr := d.schema.batches.Batch(r, batch)
		if rerr != nil {
			return rerr
		}
		stamps["the batch's start"], stamps["the batch's interrupted end"] = b.Started, b.Ended
		m, rerr := d.schema.settings.Meta(r, settings.PartSecurity)
		stamps["the seeded Security part's save"] = m.SavedAt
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
