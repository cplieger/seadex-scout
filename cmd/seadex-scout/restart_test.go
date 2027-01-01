package main

import (
	"context"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
)

// TestRestartEndsWhatWasOpen: a start ends the run the last process left open
// as interrupted; what had ended stays, and a second start changes nothing.
func TestRestartEndsWhatWasOpen(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	done := p.runExecuted(t, passes.KindFull)
	open := startedRun(passes.KindFull, passes.SourceTimer, p.clock.now())
	p.write(t, func(tx *store.Tx) error { return p.c.schema.runs.Begin(tx, open) })

	p.clock.advance(time.Minute)
	p.reopen(t, harnessOptions{})
	at := p.clock.now()
	if got := p.runByID(t, open.ID); got.Result != passes.ResultInterrupted || !got.At.Equal(at) {
		t.Errorf("the open run = %q at %v, want interrupted at the start, %v", got.Result, got.At, at)
	}
	if got := p.runByID(t, done.ID); got.Result != done.Result || !got.At.Equal(done.At) {
		t.Errorf("the finished run = %q at %v, want it left %q at %v", got.Result, got.At, done.Result, done.At)
	}
	if got := rec.AttrValuesExact("scan.pass.finished", "run_id"); !slices.Contains(got, strconv.FormatUint(open.ID, 10)) {
		t.Errorf("no pass finished line names the open run %d: %v", open.ID, got)
	}

	before := p.rows(t, "runs")
	p.clock.advance(time.Minute)
	p.reopen(t, harnessOptions{})
	if diff := lineDiff(before, p.rows(t, "runs")); diff != "" {
		t.Errorf("a second start changed what the first had ended: %s", diff)
	}
}

// TestDeadlineAfterARestart: the deadline counts from the last full check
// the store holds, over a restart and whatever a check did whose finish was
// not stored, which gives no health beat either; the next stored finish does
// both.
func TestDeadlineAfterARestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		d := storeDeps(t, t.TempDir(), nil)
		s := d.schema
		var full atomic.Bool
		d.open.Refuse = func(op string) error {
			if full.Load() && op == passes.OpRunFinish.Name {
				return store.ErrFull
			}
			return nil
		}
		var beats atomic.Int64
		// daemon is one process: its executor over the store in dir.
		daemon := func() (ex *passes.Executor, db openedStore, stop func()) {
			db, err := openStore(t.Context(), &d)
			if err != nil {
				t.Fatal(err)
			}
			ex = passes.NewExecutor(func(context.Context, passes.Request) passes.Outcome { return passes.Outcome{OK: true} },
				db.db, s.runs, passes.WithBeat(func() { beats.Add(1) }))
			ctx, cancel := context.WithCancel(t.Context())
			ran := make(chan struct{})
			go func() {
				defer close(ran)
				ex.Run(ctx)
			}()
			return ex, db, func() {
				cancel()
				ex.Close()
				<-ran
				if err := db.Close(); err != nil {
					t.Error(err)
				}
				synctest.Wait()
			}
		}
		check := func(ex *passes.Executor) {
			t.Helper()
			if _, err := ex.Submit(passes.Request{Kind: passes.KindFull, Source: passes.SourceUI}); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Minute)
			synctest.Wait()
		}

		lastFull := time.Now().Add(-20 * time.Hour)
		_, db, stop := daemon()
		if err := db.db.Write(t.Context(), opHarness, func(tx *store.Tx) error {
			return finishedRun(tx, s.runs, startedRun(passes.KindFull, passes.SourceTimer, lastFull.Add(-time.Hour)), &passes.Finish{At: lastFull, Result: passes.ResultOK})
		}); err != nil {
			t.Fatal(err)
		}
		stop()

		ex, _, stop := daemon()
		cadence := passes.NewCadenceSource(passes.TriggerOnly(), time.Time{})
		want := lastFull.Add(27 * time.Hour)
		wantDeadline := func(when string) {
			t.Helper()
			if got := ex.Deadline(cadence); !got.Equal(want) {
				t.Errorf("%s: deadline = %v, want %v, 27 hours after the stored full check", when, got, want)
			}
		}
		wantDeadline("after the restart")
		time.Sleep(time.Hour)
		full.Store(true)
		check(ex)
		full.Store(false)
		wantDeadline("after a full check whose finish was not stored")
		if n := beats.Load(); n != 0 {
			t.Errorf("%d beats after it, want none", n)
		}
		stop()
		ex, db, stop = daemon()
		defer stop()
		wantDeadline("after the next restart")

		check(ex)
		if n := beats.Load(); n != 1 {
			t.Errorf("%d beats after a stored finish, want 1", n)
		}
		var l passes.Latest
		if err := db.db.View(t.Context(), func(r *store.ReadTx) (err error) { l, err = s.runs.Latest(r); return err }); err != nil {
			t.Fatal(err)
		}
		if want = l.Full.Add(27 * time.Hour); !want.After(lastFull.Add(28 * time.Hour)) {
			t.Errorf("the stored finish left the last full check at %v", l.Full)
		}
		wantDeadline("after a stored full check")
	})
}
