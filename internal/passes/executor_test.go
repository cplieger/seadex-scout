package passes_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/scheduler/v3/trigger"
	"github.com/cplieger/seadex-scout/internal/passes"
)

// runLog records every request the executor ran, in order, with its start.
type runLog struct {
	reqs  []passes.Request
	times []time.Time
	mu    sync.Mutex
}

func (l *runLog) add(req passes.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reqs = append(l.reqs, req)
	l.times = append(l.times, time.Now())
}

func (l *runLog) at(i int) time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.times[i]
}

func (l *runLog) kinds() []passes.Kind {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]passes.Kind, 0, len(l.reqs))
	for _, r := range l.reqs {
		out = append(out, r.Kind)
	}
	return out
}

func (l *runLog) all() []passes.Request {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.reqs)
}

// startExecutor runs ex until the test ends: the context is cancelled and the
// queue closed, and the cleanup waits for the loop to drain. The returned
// func cancels the context early, a shutdown with the queue still open.
func startExecutor(t *testing.T, ex *passes.Executor) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ex.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		ex.Close()
		<-done
	})
	return cancel
}

func submit(t *testing.T, ex *passes.Executor, kind passes.Kind) *passes.Ticket {
	t.Helper()
	tk, err := ex.Submit(passes.Request{Kind: kind, Source: passes.SourceUI})
	if err != nil {
		t.Fatalf("Submit(%s) = %v, want nil", kind, err)
	}
	return tk
}

func result(t *testing.T, tk *passes.Ticket) trigger.Result {
	t.Helper()
	select {
	case out := <-tk.Result():
		return out
	default:
		t.Fatalf("request %d has no result yet", passes.RunID(tk))
		return trigger.Result{}
	}
}

func TestExecutor_CoveredRequestsFinishWithoutRunning(t *testing.T) {
	t.Run("a full check covers every request queued before it started", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var log runLog
			gate := make(chan struct{})
			var fullStart time.Time
			ex := newExecutor(t, func(_ context.Context, req passes.Request) passes.Outcome {
				log.add(req)
				switch req.Kind {
				case passes.KindQuick:
					<-gate
				case passes.KindFull:
					fullStart = time.Now()
				case passes.KindReevaluate, passes.KindEntry:
				}
				return passes.Outcome{OK: true}
			})
			startExecutor(t, ex)

			running := submit(t, ex, passes.KindQuick)
			synctest.Wait()
			full := submit(t, ex, passes.KindFull)
			covered := []*passes.Ticket{
				submit(t, ex, passes.KindQuick),
				submit(t, ex, passes.KindReevaluate),
				submit(t, ex, passes.KindFull),
			}
			close(gate)
			synctest.Wait()

			if got, want := log.kinds(), []passes.Kind{passes.KindQuick, passes.KindFull}; !slices.Equal(got, want) {
				t.Errorf("ran %v, want %v (covered requests must not run)", got, want)
			}
			if out := result(t, running); !out.OK {
				t.Errorf("the running quick check = %+v, want OK", out)
			}
			if out := result(t, full); !out.OK || out.Reason != "" {
				t.Errorf("the full check = %+v, want OK with its own result", out)
			}
			wantReason := "covered by the full check at " + fullStart.Format("15:04")
			for i, tk := range covered {
				out := result(t, tk)
				if !out.OK || out.Reason != wantReason {
					t.Errorf("covered request %d = %+v, want OK with reason %q", i, out, wantReason)
				}
			}
		})
	})

	t.Run("a covered request takes a failed full check's outcome", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			gate := make(chan struct{})
			ex := newExecutor(t, func(_ context.Context, req passes.Request) passes.Outcome {
				if req.Kind == passes.KindQuick {
					<-gate
					return passes.Outcome{OK: true}
				}
				return passes.Outcome{Reason: "library ingest failed"}
			})
			startExecutor(t, ex)

			submit(t, ex, passes.KindQuick)
			synctest.Wait()
			submit(t, ex, passes.KindFull)
			covered := submit(t, ex, passes.KindQuick)
			close(gate)
			synctest.Wait()

			out := result(t, covered)
			if out.OK {
				t.Errorf("covered request = %+v, want not OK: the full check covering it failed", out)
			}
			if !strings.HasPrefix(out.Reason, "covered by the full check at ") {
				t.Errorf("covered request reason = %q, want the covering full check named", out.Reason)
			}
		})
	})

	t.Run("a request queued after the full check started runs", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var log runLog
			gate := make(chan struct{})
			ex := newExecutor(t, func(_ context.Context, req passes.Request) passes.Outcome {
				log.add(req)
				if req.Kind == passes.KindFull {
					<-gate
				}
				return passes.Outcome{OK: true, Reason: "own run"}
			})
			startExecutor(t, ex)

			submit(t, ex, passes.KindFull)
			synctest.Wait()
			later := submit(t, ex, passes.KindQuick)
			close(gate)
			synctest.Wait()

			if got, want := log.kinds(), []passes.Kind{passes.KindFull, passes.KindQuick}; !slices.Equal(got, want) {
				t.Errorf("ran %v, want %v", got, want)
			}
			if out := result(t, later); out.Reason != "own run" {
				t.Errorf("later quick check = %+v, want its own run's result", out)
			}
		})
	})

	t.Run("a quick check covers nothing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var log runLog
			gate := make(chan struct{})
			first := true
			ex := newExecutor(t, func(_ context.Context, req passes.Request) passes.Outcome {
				log.add(req)
				if first {
					first = false
					<-gate
				}
				return passes.Outcome{OK: true}
			})
			startExecutor(t, ex)

			submit(t, ex, passes.KindFull)
			synctest.Wait()
			submit(t, ex, passes.KindQuick)
			submit(t, ex, passes.KindQuick)
			submit(t, ex, passes.KindReevaluate)
			close(gate)
			synctest.Wait()

			want := []passes.Kind{passes.KindFull, passes.KindQuick, passes.KindQuick, passes.KindReevaluate}
			if got := log.kinds(); !slices.Equal(got, want) {
				t.Errorf("ran %v, want %v", got, want)
			}
		})
	})
}

func TestExecutor_Admission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		ex := newExecutor(t, func(context.Context, passes.Request) passes.Outcome {
			<-gate
			return passes.Outcome{OK: true}
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			ex.Run(ctx)
		}()

		submit(t, ex, passes.KindQuick)
		synctest.Wait()
		for i := range passes.QueueCapacity {
			if _, err := ex.Submit(passes.Request{Kind: passes.KindQuick, Source: passes.SourceUI}); err != nil {
				t.Fatalf("Submit #%d with room in the queue = %v, want nil", i+1, err)
			}
		}
		if _, err := ex.Submit(passes.Request{Kind: passes.KindQuick, Source: passes.SourceUI}); !errors.Is(err, trigger.ErrFull) {
			t.Errorf("Submit on a full queue = %v, want ErrFull", err)
		}
		close(gate)
		ex.Close()
		<-done
		if _, err := ex.Submit(passes.Request{Kind: passes.KindQuick, Source: passes.SourceUI}); !errors.Is(err, trigger.ErrClosed) {
			t.Errorf("Submit after Close = %v, want ErrClosed", err)
		}
	})
}

func TestExecutor_Shutdown(t *testing.T) {
	for name, interrupted := range map[string]passes.Outcome{
		"a pass that fails when interrupted":      {Reason: "stopped"},
		"a pass that reports OK when interrupted": {OK: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var log runLog
				f := openRuns(t)
				ex := passes.NewExecutor(func(ctx context.Context, req passes.Request) passes.Outcome {
					log.add(req)
					<-ctx.Done()
					return interrupted
				}, f.st, f.runs)
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() {
					defer close(done)
					ex.Run(ctx)
				}()

				running := submit(t, ex, passes.KindFull)
				synctest.Wait()
				queued := submit(t, ex, passes.KindQuick)
				cancel()
				ex.Close()
				<-done

				if got, want := log.kinds(), []passes.Kind{passes.KindFull}; !slices.Equal(got, want) {
					t.Errorf("ran %v, want %v (a queued request must not start after shutdown)", got, want)
				}
				if out := result(t, running); out.OK || out.Reason != trigger.CancelledReason {
					t.Errorf("interrupted pass = %+v, want not OK with %q: it did not finish", out, trigger.CancelledReason)
				}
				if out := result(t, queued); out.OK || out.Reason != trigger.CancelledReason {
					t.Errorf("queued request at shutdown = %+v, want not OK with %q", out, trigger.CancelledReason)
				}
				if last := f.latest(t).Finished; !last.IsZero() {
					t.Errorf("a pass finished at %v after a shutdown cut it short, want none", last)
				}
				if !ex.LastFullFinished().IsZero() {
					t.Errorf("LastFullFinished() = %v after an interrupted full check, want zero", ex.LastFullFinished())
				}
			})
		})
	}
}

// A full check that runs to its end completes whatever its outcome: an arr that
// refuses is a problem of the pass, not of the executor, so it moves the
// deadline and the full check's due time like any other.
func TestExecutor_RecordsEveryFinishedPass(t *testing.T) {
	for name, tc := range map[string]struct {
		run    passes.RunFunc
		wantOK bool
	}{
		"a degraded pass": {
			run: func(context.Context, passes.Request) passes.Outcome {
				return passes.Outcome{OK: true, Reason: "degraded: seadex unreachable"}
			},
			wantOK: true,
		},
		"a failed pass": {
			run: func(context.Context, passes.Request) passes.Outcome {
				return passes.Outcome{Reason: "library ingest failed"}
			},
		},
		"a panicking pass": {
			run: func(context.Context, passes.Request) passes.Outcome { panic("boom") },
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ex := newExecutor(t, tc.run)
				startExecutor(t, ex)
				tk := submit(t, ex, passes.KindFull)
				synctest.Wait()

				out := result(t, tk)
				if out.OK != tc.wantOK {
					t.Errorf("result = %+v, want OK=%t", out, tc.wantOK)
				}
				if ex.LastFullFinished().IsZero() {
					t.Error("LastFullFinished() is zero after a full check ran to its end")
				}
				if ex.LastFinished().IsZero() {
					t.Error("LastFinished() is zero after a pass ran to its end")
				}
			})
		})
	}
}
