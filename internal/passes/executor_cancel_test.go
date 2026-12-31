package passes_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/scheduler/v3/trigger"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
)

func TestExecutor_Cancel(t *testing.T) {
	t.Run("a queued request is dropped at once, and a repeat is not found", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			gate := make(chan struct{})
			var log runLog
			ex := f.executor(t, gated(&log, gate))
			running := submit(t, ex, passes.KindQuick)
			synctest.Wait()
			queued := submit(t, ex, passes.KindFull)
			if stopping, err := ex.Cancel(ownerCtx(t), passes.RunID(queued)); err != nil || stopping {
				t.Errorf("cancel of a queued request = (%t, %v), want dropped", stopping, err)
			}
			if out := result(t, queued); out.OK || out.Reason != "cancelled" {
				t.Errorf("cancelled request = %+v, want not OK with reason cancelled", out)
			}
			if _, err := ex.Cancel(ownerCtx(t), passes.RunID(queued)); !errors.Is(err, passes.ErrPassNotFound) {
				t.Errorf("a repeat cancel = %v, want ErrPassNotFound", err)
			}
			close(gate)
			synctest.Wait()
			if got := log.kinds(); !slices.Equal(got, []passes.Kind{passes.KindQuick}) {
				t.Errorf("ran %v, want only the quick check", got)
			}
			if _, err := ex.Cancel(ownerCtx(t), passes.RunID(running)); !errors.Is(err, passes.ErrPassNotFound) {
				t.Errorf("cancel of a finished pass = %v, want ErrPassNotFound", err)
			}
		})
	})

	t.Run("an unknown id is not found", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			ex := newExecutor(t, func(context.Context, passes.Request) passes.Outcome { return passes.Outcome{OK: true} })
			for _, id := range []uint64{0, 1, 99} {
				if _, err := ex.Cancel(ownerCtx(t), id); !errors.Is(err, passes.ErrPassNotFound) {
					t.Errorf("Cancel(%d) = %v, want ErrPassNotFound", id, err)
				}
			}
		})
	})

	t.Run("a running pass stops and finishes cancelled at the phase it reached", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			var log runLog
			ex := f.executor(t, func(ctx context.Context, req passes.Request) passes.Outcome {
				log.add(req)
				if req.Kind == passes.KindFull {
					req.Reached("catalogue_fetched")
					<-ctx.Done()
				}
				return passes.Outcome{OK: true}
			})
			running := submit(t, ex, passes.KindFull)
			synctest.Wait()
			next := submit(t, ex, passes.KindQuick)
			for i := range 2 {
				if stopping, err := ex.Cancel(ownerCtx(t), passes.RunID(running)); err != nil || !stopping {
					t.Errorf("cancel %d of a running pass = (%t, %v), want stopping", i+1, stopping, err)
				}
			}
			synctest.Wait()
			if out := result(t, running); out.OK || out.Reason != "cancelled" {
				t.Errorf("cancelled pass = %+v, want not OK with reason cancelled", out)
			}
			if rec := f.record(t, passes.RunID(running)); rec.Result != passes.ResultCancelled || rec.Phase != "catalogue_fetched" || rec.At.IsZero() {
				t.Errorf("run = %+v, want finished cancelled at phase catalogue_fetched", rec)
			}
			if !ex.LastFullFinished().IsZero() {
				t.Errorf("LastFullFinished = %v, want zero: a cancelled full check stays due", ex.LastFullFinished())
			}
			if out := result(t, next); !out.OK {
				t.Errorf("the pass behind it = %+v, want it run OK", out)
			}
			if got, want := log.kinds(), []passes.Kind{passes.KindFull, passes.KindQuick}; !slices.Equal(got, want) {
				t.Errorf("ran %v, want %v (a cancelled full check covers nothing)", got, want)
			}
			if _, err := ex.Cancel(ownerCtx(t), passes.RunID(running)); !errors.Is(err, passes.ErrPassNotFound) {
				t.Errorf("cancel after the pass finished = %v, want ErrPassNotFound", err)
			}
		})
	})

	t.Run("a pass in its publish step is not stopped and completes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			gate := make(chan struct{})
			ex := f.executor(t, func(ctx context.Context, req passes.Request) passes.Outcome {
				if !req.Publishing() {
					return passes.Outcome{Reason: "refused"}
				}
				<-gate
				if ctx.Err() != nil {
					return passes.Outcome{Reason: "stopped"}
				}
				return passes.Outcome{OK: true}
			})
			tk := submit(t, ex, passes.KindFull)
			synctest.Wait()
			if _, err := ex.Cancel(ownerCtx(t), passes.RunID(tk)); !errors.Is(err, passes.ErrPassPublishing) {
				t.Errorf("cancel while publishing = %v, want ErrPassPublishing", err)
			}
			close(gate)
			synctest.Wait()
			if out := result(t, tk); !out.OK {
				t.Errorf("the publishing pass = %+v, want it completed OK", out)
			}
			if rec := f.record(t, passes.RunID(tk)); rec.Result != passes.ResultOK || rec.Phase != passes.PhasePublishing {
				t.Errorf("run = %+v, want ok at phase %s", rec, passes.PhasePublishing)
			}
		})
	})

	t.Run("a pass cancelled before its publish step may not publish", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			gate := make(chan struct{})
			var published bool
			ex := f.executor(t, func(ctx context.Context, req passes.Request) passes.Outcome {
				<-gate
				published = req.Publishing()
				return passes.Outcome{OK: true}
			})
			tk := submit(t, ex, passes.KindFull)
			synctest.Wait()
			if stopping, err := ex.Cancel(ownerCtx(t), passes.RunID(tk)); err != nil || !stopping {
				t.Fatalf("cancel of the running pass = (%t, %v), want stopping", stopping, err)
			}
			close(gate)
			synctest.Wait()
			if published {
				t.Error("Publishing() = true after Cancel, want false")
			}
			if rec := f.record(t, passes.RunID(tk)); rec.Result != passes.ResultCancelled || rec.Phase == passes.PhasePublishing {
				t.Errorf("run = %+v, want cancelled short of %s", rec, passes.PhasePublishing)
			}
			if stopping, err := ex.Cancel(ownerCtx(t), passes.RunID(tk)); !errors.Is(err, passes.ErrPassNotFound) {
				t.Errorf("cancel after the pass finished = (%t, %v), want ErrPassNotFound", stopping, err)
			}
		})
	})

	t.Run("a request the executor did not run may publish", func(t *testing.T) {
		if !(passes.Request{Kind: passes.KindFull}).Publishing() {
			t.Error("Publishing() of a bare request = false, want true")
		}
	})
}

// A cancelled pass's stored finish moves no beat; the next pass that
// finishes OK beats once.
func TestExecutor_CancelledFinishDoesNotBeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		f := openRuns(t)
		var beats atomic.Int32
		ex := passes.NewExecutor(func(ctx context.Context, req passes.Request) passes.Outcome {
			if req.Kind == passes.KindFull {
				<-ctx.Done()
			}
			return passes.Outcome{OK: true}
		}, f.st, f.runs, passes.WithBeat(func() { beats.Add(1) }))
		startExecutor(t, ex)
		running := submit(t, ex, passes.KindFull)
		synctest.Wait()
		if stopping, err := ex.Cancel(ownerCtx(t), passes.RunID(running)); err != nil || !stopping {
			t.Fatalf("cancel of the running pass = (%t, %v), want stopping", stopping, err)
		}
		synctest.Wait()
		if rec := f.record(t, passes.RunID(running)); rec.Result != passes.ResultCancelled || rec.At.IsZero() {
			t.Fatalf("run = %+v, want its cancelled finish stored", rec)
		}
		if last := f.latest(t).Finished; !last.IsZero() {
			t.Errorf("a pass finished at %v after a cancelled one, want none", last)
		}
		if n := beats.Load(); n != 0 {
			t.Errorf("%d beats after a cancelled finish, want 0", n)
		}
		tk := submit(t, ex, passes.KindQuick)
		synctest.Wait()
		if out := result(t, tk); !out.OK {
			t.Fatalf("the next pass = %+v, want OK", out)
		}
		if n := beats.Load(); n != 1 {
			t.Errorf("%d beats after one OK finish, want 1", n)
		}
	})
}

// A clock set back leaves an older run's finish the newest one; the loop is
// alive all the same.
func TestExecutor_BeatsAfterTheClockWasSetBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		f := openRuns(t)
		f.ran(t, passes.KindQuick, passes.ResultOK, time.Now().Add(time.Hour))
		var beats atomic.Int32
		ex := passes.NewExecutor(func(context.Context, passes.Request) passes.Outcome { return passes.Outcome{OK: true} },
			f.st, f.runs, passes.WithBeat(func() { beats.Add(1) }))
		startExecutor(t, ex)
		tk := submit(t, ex, passes.KindQuick)
		synctest.Wait()
		result(t, tk)
		if n := beats.Load(); n != 1 {
			t.Errorf("%d beats after one OK finish, want 1", n)
		}
	})
}

func TestExecutor_CancelSocketRequest(t *testing.T) {
	capture.Default(t)
	f := openRuns(t)
	gate := make(chan struct{})
	var log runLog
	ex := passes.NewExecutor(gated(&log, gate), f.st, f.runs)
	sock := serve(t, ex)
	start(t, ex, passes.Request{Kind: passes.KindQuick})
	polled := make(chan submitted, 1)
	go func() {
		ev, err := trigger.Submit(context.Background(), sock, passes.Request{Kind: passes.KindFull}, nil)
		polled <- submitted{ev: ev, err: err}
	}()
	deadline := time.Now().Add(waitTimeout)
	for !slices.Contains(ex.Work().Queued, passes.Queued{Kind: passes.KindFull, ID: 2}) {
		if time.Now().After(deadline) {
			t.Fatalf("the poll was not queued as run 2 within %v", waitTimeout)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if stopping, err := ex.Cancel(ownerCtx(t), 2); err != nil || stopping {
		t.Errorf("cancel of the queued poll = (%t, %v), want dropped", stopping, err)
	}
	close(gate)
	got := recv(t, polled, "the poll's result")
	if got.err != nil || got.ev.OK || got.ev.Reason != "cancelled" {
		t.Errorf("poll = %+v, %v, want not OK with reason cancelled", got.ev, got.err)
	}
	if got, want := log.kinds(), []passes.Kind{passes.KindQuick}; !slices.Equal(got, want) {
		t.Errorf("ran %v, want %v", got, want)
	}
}

// A queued row is readable from its commit, so a cancel of its id must find
func TestExecutor_ShutdownAfterThePublishStoredItsFinish(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		f := openRuns(t)
		stored := make(chan struct{})
		ex := passes.NewExecutor(func(ctx context.Context, req passes.Request) passes.Outcome {
			if !req.Publishing() {
				return passes.Outcome{Reason: "refused"}
			}
			if err := f.st.Write(ctx, opTestPublish, func(tx *store.Tx) error {
				return req.FinishIn(tx, &passes.Finish{Result: passes.ResultOK})
			}); err != nil {
				t.Errorf("publish: %v", err)
			}
			close(stored)
			<-ctx.Done()
			return passes.Outcome{OK: true}
		}, f.st, f.runs)
		shutdown := startExecutor(t, ex)
		tk := submit(t, ex, passes.KindFull)
		<-stored
		shutdown()
		synctest.Wait()
		if out := result(t, tk); !out.OK || out.Reason != "" {
			t.Errorf("pass = %+v, want its own OK outcome", out)
		}
		if rec := f.record(t, passes.RunID(tk)); rec.Result != passes.ResultOK {
			t.Errorf("run = %+v, want %s", rec, passes.ResultOK)
		}
	})
}

func TestExecutor_CancelOfARunningPassBeforeAShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		f := openRuns(t)
		release := make(chan struct{})
		open := sync.OnceFunc(func() { close(release) })
		t.Cleanup(open)
		ex := passes.NewExecutor(func(ctx context.Context, req passes.Request) passes.Outcome {
			req.Reached("catalogue_fetched")
			<-ctx.Done()
			<-release
			return passes.Outcome{Reason: "stopped"}
		}, f.st, f.runs)
		shutdown := startExecutor(t, ex)
		tk := submit(t, ex, passes.KindFull)
		synctest.Wait()
		if stopping, err := ex.Cancel(ownerCtx(t), passes.RunID(tk)); err != nil || !stopping {
			t.Fatalf("cancel of the running pass = (%t, %v), want stopping", stopping, err)
		}
		shutdown()
		synctest.Wait()
		open()
		synctest.Wait()
		if rec := f.record(t, passes.RunID(tk)); rec.Result != passes.ResultCancelled || rec.Phase != "catalogue_fetched" {
			t.Errorf("run = %+v, want %s at the phase it reached", rec, passes.ResultCancelled)
		}
		if out := result(t, tk); out.Reason != "cancelled" {
			t.Errorf("pass = %+v, want reason cancelled", out)
		}
	})
}

func TestExecutor_CancelBeforeAShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		f := openRuns(t)
		gate := make(chan struct{})
		var log runLog
		ex := passes.NewExecutor(gated(&log, gate), f.st, f.runs)
		shutdown := startExecutor(t, ex)
		submit(t, ex, passes.KindQuick)
		synctest.Wait()
		queued := submit(t, ex, passes.KindFull)
		if stopping, err := ex.Cancel(ownerCtx(t), passes.RunID(queued)); err != nil || stopping {
			t.Errorf("cancel of the queued request = (%t, %v), want dropped", stopping, err)
		}
		shutdown()
		close(gate)
		synctest.Wait()
		if rec := f.record(t, passes.RunID(queued)); rec.Result != passes.ResultCancelled {
			t.Errorf("run = %+v, want %s", rec, passes.ResultCancelled)
		}
		if out := result(t, queued); out.Reason != "cancelled" {
			t.Errorf("request = %+v, want reason cancelled", out)
		}
		if got, want := log.kinds(), []passes.Kind{passes.KindQuick}; !slices.Equal(got, want) {
			t.Errorf("ran %v, want %v", got, want)
		}
	})
}
