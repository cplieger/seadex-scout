package main

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestDerivedResetLeavesOnlyItsWarn restarts over a change of view's stored
// format: the open resets view and logs one WARN naming it, its reason and
// its .old copy, GET /api/v1/health carries no notice for it, and the first
// pass is a full check.
func TestDerivedResetLeavesOnlyItsWarn(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	f := skipFixture()
	f.serve(t, p.up, p.clock.now())
	p.runExecuted(t, passes.KindFull)
	p.close(t)
	resetFormats(t, p.deps.path, store.NSView)
	rec := capture.Default(t)
	p.reopen(t, harnessOptions{})

	const msg = "store namespace reset on a format change"
	if n := rec.CountLevel(slog.LevelWarn, msg); n != 1 {
		t.Fatalf("%s WARN lines = %d, want 1: %v", msg, n, rec.Messages())
	}
	if ns, _ := rec.AttrValueExact(msg, "namespace"); ns != store.NSView.Name {
		t.Errorf("reset WARN names %q, want %s", ns, store.NSView.Name)
	}
	if r, _ := rec.AttrValueExact(msg, "reason"); r != "format" {
		t.Errorf("reset WARN reason = %q, want format", r)
	}
	olds, _ := filepath.Glob(p.deps.path + ".*.old")
	if kept, _ := rec.AttrValueExact(msg, "kept"); len(olds) != 1 || kept != olds[0] {
		t.Errorf("reset WARN keeps %q, want the one .old copy %v", kept, olds)
	}
	if n := apiHealth(t, p.c.reads).Notices; len(n) != 0 {
		t.Errorf("notices after the reset = %+v, want none", n)
	}
	wantFullFirstPass(t, p, "a format reset of view")
}

// TestRestoreNotice restores a backup holding a feed key and an API key: the
// start after it carries one store_restored notice listing both until
// store.NoticeKept has passed on the daemon's clock. Its first pass is a
// full check, and the start after it, with the notice still kept, is not
// forced to one.
func TestRestoreNotice(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	f := skipFixture()
	f.serve(t, p.up, p.clock.now())
	p.runExecuted(t, passes.KindFull)
	if err := p.feedKeyWrite(t, func(tx *store.Tx) error { _, err := p.createFeedKey(tx, "restored-feed"); return err }); err != nil {
		t.Fatal(err)
	}
	p.ownerKey(t, "read")
	p.clock.advance(time.Minute)
	backup, err := p.c.db.db.Backup(t.Context(), p.clock.now())
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	p.close(t)
	if code := runStoreCommand([]string{"restore", backup}, p.deps.path); code != 0 {
		t.Fatalf("store restore exit = %d, want 0", code)
	}
	p.reopen(t, harnessOptions{})
	at := p.clock.now()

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
	if len(n) != 1 || n[0].At == nil || !n[0].At.Equal(at) {
		t.Fatalf("store_restored notices = %+v, want one at the start's time %v", n, at)
	}
	for _, want := range []struct{ kind, name string }{{"feed", "restored-feed"}, {"api", "script"}} {
		if !slices.ContainsFunc(n[0].Keys, func(k wire.RestoredKey) bool { return k.Kind == want.kind && k.Name == want.name }) {
			t.Errorf("the notice's keys %+v hold no %s key %q", n[0].Keys, want.kind, want.name)
		}
	}
	wantFullFirstPass(t, p, "a restore")
	p.reopen(t, harnessOptions{})
	if p.c.db.db.ResetAtOpen() {
		t.Error("ResetAtOpen on the start after the one that closed the restore = true, want false")
	}
	ex := newPassExecutor(&p.c, passes.NewCadenceSource(passes.Scheduled(time.Hour), time.Time{}), nil)
	if got := passes.FirstPass(startFacts(t.Context(), &p.c.db, p.c.clock.Now(), ex.LastCompletedFull(), p.deps.open.Build)); got != passes.KindQuick {
		t.Errorf("first pass on the start after the one that closed the restore = %q, want quick", got)
	}

	p.clock.advance(store.NoticeKept - time.Millisecond)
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
	if got := passes.FirstPass(startFacts(t.Context(), &p.c.db, p.c.clock.Now(), ex.LastCompletedFull(), p.deps.open.Build)); got != passes.KindFull {
		t.Errorf("first pass after %s = %q, want full", after, got)
	}
}

// TestFirstPassAfterAFailedStart restarts within a day of a full check over
// a corrupt inputs row while the start transaction fails: the open still
// reset inputs, so the first pass is a full check.
func TestFirstPassAfterAFailedStart(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	f := skipFixture()
	f.serve(t, p.up, p.clock.now())
	p.runExecuted(t, passes.KindFull)
	p.close(t)
	corruptLiveRow(t, p.deps.path, `"arr":"sonarr","title":"Series 2"`)
	p.reopen(t, harnessOptions{commitFault: func(ctx context.Context) error {
		if op, _ := store.OpOf(ctx); op == store.OpStartClose.Name {
			return errors.New("injected start fault")
		}
		return nil
	}})

	if n := rec.CountLevel(slog.LevelError, "start transaction failed"); n != 1 {
		t.Fatalf("start transaction ERROR lines = %d, want 1: %v", n, rec.Messages())
	}
	wantFullFirstPass(t, p, "a reset whose start failed")
}
