package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrcmd"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// lineHook hands every record to its recorder after on, when set, saw it.
// on is set before the writes it watches start.
type lineHook struct {
	*capture.Recorder
	on func(context.Context, slog.Record)
}

func (h *lineHook) Handle(ctx context.Context, r slog.Record) error {
	if h.on != nil {
		h.on(ctx, r)
	}
	return h.Recorder.Handle(ctx, r)
}

func (h *lineHook) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &hookedChild{parent: h, child: h.Recorder.WithAttrs(attrs)}
}

func (h *lineHook) WithGroup(name string) slog.Handler {
	return &hookedChild{parent: h, child: h.Recorder.WithGroup(name)}
}

// hookedChild is a logger.With child of a lineHook: its records reach the
// parent's on too, so a component's injected logger is watched.
type hookedChild struct {
	parent *lineHook
	child  slog.Handler
}

func (c *hookedChild) Enabled(ctx context.Context, l slog.Level) bool { return c.child.Enabled(ctx, l) }

func (c *hookedChild) Handle(ctx context.Context, r slog.Record) error {
	if c.parent.on != nil {
		c.parent.on(ctx, r)
	}
	return c.child.Handle(ctx, r)
}

func (c *hookedChild) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &hookedChild{parent: c.parent, child: c.child.WithAttrs(attrs)}
}

func (c *hookedChild) WithGroup(name string) slog.Handler {
	return &hookedChild{parent: c.parent, child: c.child.WithGroup(name)}
}

func hookDefault(t *testing.T) *lineHook {
	t.Helper()
	_, rec := capture.New()
	h := &lineHook{Recorder: rec}
	capture.SwapDefault(t, slog.New(h))
	return h
}

// changeMessages are the lines about a committed change.
var changeMessages = map[string]bool{
	"copy state changed": true, "baseline judged": true, "copy removed": true,
	"problem started": true, "problem worsened": true, "problem ended": true,
	"pass finished": true, "feed published": true,
	"grab requested": true, "grab answered": true, "grab state": true,
	"release finding exported": true, "release finding resolved": true, "release findings baselined": true,
	"settings saved": true, "override saved": true, "override removed": true,
	"dismissed": true, "shown again": true, "dismissals swept": true,
	"feed key created": true, "feed key revoked": true,
	"arr command sent": true, "arr command answered": true, "grab batch finished": true,
	"store restored": true, "v2 seed applied": true,
}

// changeLine is one change line as the default logger's handler saw it.
type changeLine struct {
	msg string
	// stored is the line's stored attribute, "" when it has none.
	stored string
	// written is whether the line was logged on a write's context, which
	// only the write helper does, after the write committed.
	written bool
}

type changeLog struct {
	lines []changeLine
	mu    sync.Mutex
}

// watchChangeLines records every change line h handles from now on.
func watchChangeLines(h *lineHook) *changeLog {
	l := &changeLog{}
	h.on = func(ctx context.Context, r slog.Record) {
		if !changeMessages[r.Message] {
			return
		}
		_, written := store.OpOf(ctx)
		line := changeLine{msg: r.Message, written: written}
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "stored" {
				line.stored = a.Value.String()
			}
			return true
		})
		l.mu.Lock()
		defer l.mu.Unlock()
		l.lines = append(l.lines, line)
	}
	return l
}

// take returns the lines recorded since the last take.
func (l *changeLog) take() []changeLine {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.lines
	l.lines = nil
	return out
}

// wantWritten fails t unless every change line since the last take was
// written by the write helper and each of want was written at least once.
func (l *changeLog) wantWritten(t *testing.T, want ...string) {
	t.Helper()
	var seen []string
	for _, line := range l.take() {
		if !line.written {
			t.Errorf("%q was logged outside the write helper", line.msg)
		}
		seen = append(seen, line.msg)
	}
	for _, msg := range want {
		if !slices.Contains(seen, msg) {
			t.Errorf("no %q line, want one written after its commit; lines %q", msg, seen)
		}
	}
}

// wantNone fails t unless no change line was logged since the last take
// but the executor's own pass finished with stored=false.
func (l *changeLog) wantNone(t *testing.T) {
	t.Helper()
	for _, line := range l.take() {
		if line.msg != "pass finished" || line.stored != "false" || line.written {
			t.Errorf("%q (stored %q, written by the write helper %t) was logged for a write that did not commit", line.msg, line.stored, line.written)
		}
	}
}

// sweepLibrary is a series and a movie holding another group's release
// and a series holding the best.
func sweepLibrary() libraryFixture {
	return libraryFixture{
		copies:  []fixtureCopy{{ID: 1, Group: otherGroup, Size: gib}, {ID: 2, Group: bestGroup, Size: gib}, {ID: 1001, Group: otherGroup, Size: gib}},
		entries: map[int]int64{1: gib, 2: gib, 3: gib, 1001: gib},
	}
}

func (p *passHarness) feedKeyWrite(t *testing.T, fn func(*store.Tx) error) error {
	t.Helper()
	return p.c.db.db.Write(t.Context(), feedkeys.OpWrite, fn)
}

func (p *passHarness) createFeedKey(tx *store.Tx, name string) (uint64, error) {
	return p.deps.schema.feedKeys.Create(tx, &feedkeys.New{Name: name, Hash: []byte(access.APIKeyHash(name).Reveal())}, p.clock.now())
}

// TestChangeLinesFollowCommit pins, on the composed daemon's writers,
// that a line about a committed change is written by the write helper
// after its commit, outside bolttable's callback chain, so a slow log
// handler never holds another write, and a write that does not commit
// writes none.
func TestChangeLinesFollowCommit(t *testing.T) {
	t.Run("every writer's lines are written after its commit", func(t *testing.T) {
		lines := watchChangeLines(hookDefault(t))
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{feed: true})
		ex := p.liveExecutor(t)
		f := sweepLibrary()
		copies := firstFullCheck(t, p, &f)
		lines.wantWritten(t, "settings saved", "baseline judged", "release findings baselined", "feed published")

		finding := f.copies[0].key()
		judged := copies[finding]
		releaseKey := judged.ReleaseKey()
		owner := p.ownerSession(t, time.Now())
		if w := p.dismiss(t, owner, finding, releaseKey); w.Code != http.StatusOK {
			t.Fatalf("PUT = %d %s", w.Code, w.Body)
		}
		if w := p.call(t, owner, http.MethodDelete, dismissalPath(finding), nil); w.Code != http.StatusNoContent {
			t.Fatalf("DELETE = %d %s", w.Code, w.Body)
		}
		if w := p.dismiss(t, owner, finding, releaseKey); w.Code != http.StatusOK {
			t.Fatalf("second PUT = %d %s", w.Code, w.Body)
		}
		lines.wantWritten(t, "dismissed", "shown again")

		f.copies[0].Group = bestGroup
		f.copies = append(f.copies, fixtureCopy{ID: 3, Group: otherGroup, Size: gib})
		p.clock.advance(time.Hour)
		f.serve(t, up, p.clock.now())
		submit(t, ex, passes.KindFull)
		lines.wantWritten(t, "copy state changed", "dismissals swept", "release finding exported", "pass finished")

		f.copies = []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}, {ID: 3, Group: bestGroup, Size: gib}, {ID: 1001, Group: otherGroup, Size: gib}}
		p.clock.advance(time.Hour)
		f.serve(t, up, p.clock.now())
		submit(t, ex, passes.KindFull)
		lines.wantWritten(t, "release finding resolved", "copy removed", "pass finished")

		p.saveOverride(t, 1001, movieOverride(1001, movedTMDB(1001)))
		p.removeOverride(t, 1001)
		p.saveSettings(t, &settings.Filters{RequireDualAudio: true})
		lines.wantWritten(t, "override saved", "override removed", "settings saved")

		var key uint64
		if err := p.feedKeyWrite(t, func(tx *store.Tx) (err error) { key, err = p.createFeedKey(tx, "Sonarr"); return err }); err != nil {
			t.Fatal(err)
		}
		if err := p.feedKeyWrite(t, func(tx *store.Tx) error { return p.deps.schema.revokeFeedKey(tx, key, p.clock.now()) }); err != nil {
			t.Fatal(err)
		}
		lines.wantWritten(t, "feed key created", "feed key revoked")

		up.failLists(0, http.StatusServiceUnavailable, 0)
		p.clock.advance(time.Hour)
		submit(t, ex, passes.KindFull)
		up.failLists(0, 0, 0)
		p.clock.advance(time.Hour)
		submit(t, ex, passes.KindFull)
		lines.wantWritten(t, "problem started", "problem ended", "pass finished")
	})

	t.Run("the start transaction's lines are written after its commit", func(t *testing.T) {
		lines := watchChangeLines(hookDefault(t))
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		f := sweepLibrary()
		firstFullCheck(t, p, &f)
		k, other := f.copies[0].key(), f.copies[2].key()
		var batch uint64
		err := p.c.db.db.Write(t.Context(), opTestGrab, func(tx *store.Tx) (err error) {
			if batch, err = p.deps.schema.batches.Begin(tx, arrcmd.Credential{Kind: arrcmd.CredentialSession, ID: "s"}, []view.Key{k, other}); err != nil {
				return err
			}
			return p.deps.schema.runs.Begin(tx, startedRun(passes.KindFull, passes.SourceTimer, p.clock.now()))
		})
		if err != nil {
			t.Fatal(err)
		}
		applyGrabs(t, p.c.db.db, p.deps.schema.grabs, grablog.Request{Copy: other, GUID: "other-guid", Attempt: grablog.Attempt{BatchID: batch}})
		lines.wantWritten(t, "grab requested")

		p.reopen(t, harnessOptions{noSeed: true})
		lines.wantWritten(t, "pass finished", "grab state", "grab batch finished")
	})

	t.Run("the seed's lines are written after its commit", func(t *testing.T) {
		lines := watchChangeLines(hookDefault(t))
		dir, up := t.TempDir(), newUpstreamFakes(t)
		v2Dir(t, dir, up, nil)
		v := startV2(t, dir, up, map[string]string{"SONARR_URL": up.sonarr.URL}, harnessOptions{})
		v.close(t)
		lines.wantWritten(t, "v2 seed applied", "settings saved")
	})

	t.Run("a write whose commit fails writes no change line", func(t *testing.T) {
		lines := watchChangeLines(hookDefault(t))
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{feed: true, testTables: true})
		f := sweepLibrary()
		copies := firstFullCheck(t, p, &f)
		finding := f.copies[0].key()
		judged := copies[finding]
		releaseKey := judged.ReleaseKey()
		owner := p.ownerSession(t, time.Now())
		lines.take()

		p.armed.arm(syscall.ENOSPC)
		if w := p.dismiss(t, owner, finding, releaseKey); w.Code != http.StatusBadGateway {
			t.Errorf("PUT whose commit failed = %d %s, want 502", w.Code, w.Body)
		}
		p.armed.disarm()
		if _, err := p.trySaveSettings(t, &settings.Filters{RequireDualAudio: true}); !errors.Is(err, store.ErrStopping) {
			t.Errorf("settings save after the unknown commit = %v, want ErrStopping", err)
		}
		if _, err := p.trySaveOverride(t, 1001, movieOverride(1001, movedTMDB(1001))); !errors.Is(err, store.ErrStopping) {
			t.Errorf("override save after the unknown commit = %v, want ErrStopping", err)
		}
		if err := p.feedKeyWrite(t, func(tx *store.Tx) error { _, err := p.createFeedKey(tx, "Sonarr"); return err }); !errors.Is(err, store.ErrStopping) {
			t.Errorf("feed key create after the unknown commit = %v, want ErrStopping", err)
		}
		f.copies[0].Group = bestGroup
		f.copies = append(f.copies, fixtureCopy{ID: 3, Group: otherGroup, Size: gib})
		p.clock.advance(time.Hour)
		f.serve(t, up, p.clock.now())
		if rep := p.run(t.Context(), passes.KindFull); !rep.Failed {
			t.Errorf("the full check after the unknown commit = %+v, want it failed", rep)
		}
		lines.wantNone(t)

		p.reopen(t, harnessOptions{feed: true, testTables: true})
		owner = p.ownerSession(t, time.Now())
		if w := p.dismiss(t, owner, finding, releaseKey); w.Code != http.StatusOK {
			t.Errorf("PUT after the fault = %d %s, want 200", w.Code, w.Body)
		}
		lines.wantWritten(t, "dismissed")
	})

	t.Run("a seed whose commit fails writes no change line", func(t *testing.T) {
		lines := watchChangeLines(hookDefault(t))
		dir, up := t.TempDir(), newUpstreamFakes(t)
		v2Dir(t, dir, up, nil)
		fault := harnessOptions{commitFault: func(ctx context.Context) error {
			if op, _ := store.OpOf(ctx); op == store.OpSeed.Name {
				return syscall.ENOSPC
			}
			return nil
		}}
		v := startV2(t, dir, up, map[string]string{"SONARR_URL": up.sonarr.URL}, fault)
		v.close(t)
		for _, line := range lines.take() {
			if line.msg == "v2 seed applied" || !line.written {
				t.Errorf("%q (written by the write helper %t) was logged for a seed that did not commit", line.msg, line.written)
			}
		}
	})

	t.Run("a blocked feed published line holds no later commit's callbacks", func(t *testing.T) {
		const blockFor = time.Second
		h := hookDefault(t)
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{feed: true, testTables: true})
		f := publishFixture()
		f.serve(t, up, p.clock.now())

		entered, release := make(chan struct{}), make(chan struct{})
		var once atomic.Bool
		var heldFull atomic.Bool
		h.on = func(_ context.Context, r slog.Record) {
			if r.Message != "feed published" || !once.CompareAndSwap(false, true) {
				return
			}
			close(entered)
			select {
			case <-release:
			case <-time.After(blockFor):
				heldFull.Store(true)
			}
		}
		done := make(chan scout.Report, 1)
		go func() { done <- p.run(context.Background(), passes.KindFull) }()
		select {
		case <-entered:
		case rep := <-done:
			t.Fatalf("the first full check = %+v and wrote no feed published line", rep)
		}

		_, err := p.h.write(t.Context(), opTestAction, 1)
		close(release)
		if err != nil {
			t.Errorf("the next write = %v", err)
		}
		if rep := <-done; rep.Failed {
			t.Errorf("the full check = %+v, want a clean pass", rep)
		}
		if heldFull.Load() {
			t.Errorf("the next commit waited the blocked feed published handler's full %v", blockFor)
		}
	})
}
