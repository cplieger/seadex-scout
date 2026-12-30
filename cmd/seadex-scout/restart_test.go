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
	"github.com/cplieger/seadex-scout/internal/arrcmd"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// TestRestartEndsWhatWasOpen: a start ends the run, the grab attempt and the
// grab batch the last process left open as interrupted, a batch's line taking
// its attempt's answer; what had ended stays, and a second start changes
// nothing.
func TestRestartEndsWhatWasOpen(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	done := p.runExecuted(t, passes.KindFull)
	sent, asked, queued := f.copies[0].key(), f.copies[1].key(), f.copies[2].key()

	open := startedRun(passes.KindFull, passes.SourceTimer, p.clock.now())
	var batch uint64
	p.write(t, func(tx *store.Tx) (err error) {
		if err = p.c.schema.runs.Begin(tx, open); err != nil {
			return err
		}
		batch, err = p.c.schema.batches.Begin(tx, arrcmd.Credential{Kind: arrcmd.CredentialSession, ID: "s"}, []view.Key{sent, asked, queued})
		return err
	})
	answered := p.sendGrab(t, &grablog.Attempt{Copy: sent, GUID: "sent", BatchID: batch})
	p.write(t, func(tx *store.Tx) error {
		return p.c.schema.grabs.Answer(tx, answered, grablog.Answer{Code: grablog.AnswerGrabbed})
	})
	sending := p.sendGrab(t, &grablog.Attempt{Copy: asked, GUID: "asked", BatchID: batch})

	p.clock.advance(time.Minute)
	p.reopen(t, harnessOptions{})
	at := p.clock.now()
	if got := p.runByID(t, open.ID); got.Result != passes.ResultInterrupted || !got.At.Equal(at) {
		t.Errorf("the open run = %q at %v, want interrupted at the start, %v", got.Result, got.At, at)
	}
	if got := p.runByID(t, done.ID); got.Result != done.Result || !got.At.Equal(done.At) {
		t.Errorf("the finished run = %q at %v, want it left %q at %v", got.Result, got.At, done.Result, done.At)
	}
	if got := rec.AttrValuesExact("pass finished", "run_id"); !slices.Contains(got, strconv.FormatUint(open.ID, 10)) {
		t.Errorf("no pass finished line names the open run %d: %v", open.ID, got)
	}
	answers := map[uint64]string{}
	for _, a := range p.attempts(t) {
		answers[a.ID] = a.Answer.Code
	}
	if answers[answered] != grablog.AnswerGrabbed || answers[sending] != grablog.AnswerInterrupted || len(answers) != 2 {
		t.Errorf("answers = %v, want %d grabbed and %d interrupted", answers, answered, sending)
	}
	var b arrcmd.Batch
	p.read(t, func(r *store.ReadTx) (err error) { b, _, err = p.c.schema.batches.Batch(r, batch); return err })
	want := []arrcmd.Line{
		{Copy: sent, State: arrcmd.LineGrabbed},
		{Copy: asked, State: arrcmd.LineReview, Reason: arrcmd.ReasonGrabAnswer, Code: grablog.AnswerInterrupted},
		{Copy: queued, State: arrcmd.LineReview, Reason: arrcmd.ReasonInterrupted},
	}
	same := func(x, y arrcmd.Line) bool {
		return x.Copy == y.Copy && x.State == y.State && x.Reason == y.Reason && x.Code == y.Code
	}
	if b.State != arrcmd.BatchInterrupted || !b.Ended.Equal(at) || !slices.EqualFunc(b.Lines, want, same) {
		t.Errorf("the batch = %s at %v, %+v; want interrupted at %v with %+v", b.State, b.Ended, b.Lines, at, want)
	}

	before := p.rows(t, "runs", "grab_attempts", "grab_batches")
	p.clock.advance(time.Minute)
	p.reopen(t, harnessOptions{})
	if diff := lineDiff(before, p.rows(t, "runs", "grab_attempts", "grab_batches")); diff != "" {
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
		dir, s := t.TempDir(), newStoreSchema(time.Now)
		var full atomic.Bool
		opts := store.Options{Build: "test", Refuse: func(op string) error {
			if full.Load() && op == passes.OpRunFinish.Name {
				return store.ErrFull
			}
			return nil
		}}
		var beats atomic.Int64
		// daemon is one process: its executor over the store in dir.
		daemon := func() (ex *passes.Executor, db openedStore, stop func()) {
			db, err := openStore(t.Context(), &s, dir, opts)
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
		ex, _, stop = daemon()
		defer stop()
		wantDeadline("after the next restart")

		check(ex)
		if n := beats.Load(); n != 1 {
			t.Errorf("%d beats after a stored finish, want 1", n)
		}
		if want = ex.LastFullFinished().Add(27 * time.Hour); !want.After(lastFull.Add(28 * time.Hour)) {
			t.Errorf("the stored finish left the last full check at %v", ex.LastFullFinished())
		}
		wantDeadline("after a stored full check")
	})
}
