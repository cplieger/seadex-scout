package main

import (
	"io"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestRestoreNotice restores a backup: the start after it carries one
// store_restored notice until store.NoticeKept has passed on the daemon's
// clock. A backup leaves out what a check reads again, so the first pass is a
// full check until one has run, though the notice is still kept.
func TestRestoreNotice(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	// The store command stamps the restore with the wall clock.
	p.clock.advance(time.Since(p.clock.now()))
	f := skipFixture()
	f.serve(t, p.up, p.clock.now())
	p.runExecuted(t, passes.KindFull)
	p.clock.advance(time.Minute)
	backup := storetest.Backup(t, p.c.db.db)
	p.close(t)
	if code := runStoreCommand([]string{"restore", backup}, p.deps.dir, io.Discard, t.Output()); code != 0 {
		t.Fatalf("store restore exit = %d, want 0", code)
	}
	p.reopen(t, harnessOptions{})

	restored := func() []wire.Notice {
		var out []wire.Notice
		for _, n := range apiHealth(t, p.c.reads).Notices {
			if n.Kind == wire.NoticeStoreRestored {
				out = append(out, n)
			}
		}
		return out
	}
	n := restored()
	if len(n) != 1 || n[0].At == nil || time.Since(*n[0].At) > time.Minute || n[0].BackupAt == nil || time.Since(*n[0].BackupAt) > time.Minute {
		t.Fatalf("store_restored notices = %+v, want one of now, of a backup of now", n)
	}
	wantFullFirstPass(t, p, "a restore")
	p.reopen(t, harnessOptions{})
	wantFullFirstPass(t, p, "a restore no check ran after")
	p.runExecuted(t, passes.KindFull)
	p.reopen(t, harnessOptions{})
	ex := newPassExecutor(&p.c, passes.NewCadenceSource(passes.Scheduled(time.Hour), time.Time{}), nil)
	if got := passes.FirstPass(startFacts(t.Context(), p.c.db.db, &p.deps.schema, p.c.clock.Now(), ex.LastCompletedFull(), p.deps.open.Build)); got != passes.KindQuick {
		t.Errorf("first pass on the start after the full check = %q, want quick", got)
	}

	at := *n[0].At
	p.clock.advance(at.Add(store.NoticeKept - time.Millisecond).Sub(p.clock.now()))
	if n := restored(); len(n) != 1 {
		t.Errorf("store_restored notices just inside %v = %+v, want one", store.NoticeKept, n)
	}
	p.clock.advance(time.Millisecond)
	if n := restored(); len(n) != 0 {
		t.Errorf("store_restored notices after %v = %+v, want none", store.NoticeKept, n)
	}
}

// wantFullFirstPass checks that p's first pass after its last start is a
// full check, though the full check before it is recent enough for a quick
// one.
func wantFullFirstPass(t *testing.T, p *passHarness, after string) {
	t.Helper()
	ex := newPassExecutor(&p.c, passes.NewCadenceSource(passes.Scheduled(time.Hour), time.Time{}), nil)
	if got := passes.FirstPass(passes.StartFacts{Now: p.c.clock.Now(), CompletedFull: ex.LastCompletedFull()}); got != passes.KindQuick {
		t.Fatalf("first pass by time alone = %q, want quick: the full check before the restart is not recent", got)
	}
	if got := passes.FirstPass(startFacts(t.Context(), p.c.db.db, &p.deps.schema, p.c.clock.Now(), ex.LastCompletedFull(), p.deps.open.Build)); got != passes.KindFull {
		t.Errorf("first pass after %s = %q, want full", after, got)
	}
}
