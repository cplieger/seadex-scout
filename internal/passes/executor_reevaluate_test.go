package passes_test

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/passes"
)

func TestExecutor_QueuesAReevaluate(t *testing.T) {
	t.Run("a pass whose outcome asks for one is followed by a re-evaluate from its source", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			var log runLog
			ex := f.executor(t, func(_ context.Context, req passes.Request) passes.Outcome {
				log.add(req)
				return passes.Outcome{OK: true, Reevaluate: req.Kind == passes.KindFull}
			})
			tk := submit(t, ex, passes.KindFull)
			synctest.Wait()
			if out := result(t, tk); !out.OK {
				t.Errorf("the full check answered %+v, want OK", out)
			}
			if got := log.kinds(); !slices.Equal(got, []passes.Kind{passes.KindFull, passes.KindReevaluate}) {
				t.Fatalf("passes run = %v, want the full check then a re-evaluate", got)
			}
			if got := log.all()[1].Source; got != passes.SourceUI {
				t.Errorf("the re-evaluate's source = %q, want the full check's %q", got, passes.SourceUI)
			}
			if rec := f.record(t, 2); rec.Kind != passes.KindReevaluate || rec.Trigger != passes.SourceUI || rec.Result != passes.ResultOK {
				t.Errorf("run 2 = %+v, want the re-evaluate from the UI, finished ok", rec)
			}
		})
	})

	t.Run("a re-evaluate already queued is the one that runs", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			gate := make(chan struct{})
			var log runLog
			ex := f.executor(t, func(_ context.Context, req passes.Request) passes.Outcome {
				log.add(req)
				if req.Kind == passes.KindQuick {
					<-gate
					return passes.Outcome{OK: true, Reevaluate: true}
				}
				return passes.Outcome{OK: true}
			})
			submit(t, ex, passes.KindQuick)
			synctest.Wait()
			queued := submit(t, ex, passes.KindReevaluate)
			close(gate)
			synctest.Wait()
			if got := log.kinds(); !slices.Equal(got, []passes.Kind{passes.KindQuick, passes.KindReevaluate}) {
				t.Errorf("passes run = %v, want the quick check then the one queued re-evaluate", got)
			}
			if out := result(t, queued); !out.OK {
				t.Errorf("the queued re-evaluate answered %+v, want OK", out)
			}
		})
	})

	t.Run("a full check that asks for one covers none of the passes queued behind it", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			gate := make(chan struct{})
			var log runLog
			ex := f.executor(t, func(_ context.Context, req passes.Request) passes.Outcome {
				log.add(req)
				if len(log.all()) == 1 {
					<-gate
				}
				return passes.Outcome{OK: true, Reevaluate: req.Kind == passes.KindFull}
			})
			submit(t, ex, passes.KindQuick)
			synctest.Wait()
			full := submit(t, ex, passes.KindFull)
			behind := []*passes.Ticket{submit(t, ex, passes.KindReevaluate), submit(t, ex, passes.KindQuick)}
			close(gate)
			synctest.Wait()
			want := []passes.Kind{passes.KindQuick, passes.KindFull, passes.KindReevaluate, passes.KindQuick}
			if got := log.kinds(); !slices.Equal(got, want) {
				t.Errorf("passes run = %v, want %v: the queued re-evaluate is the one that runs", got, want)
			}
			if out := result(t, full); !out.OK {
				t.Errorf("the full check answered %+v, want OK", out)
			}
			for _, tk := range behind {
				if rec := f.record(t, passes.RunID(tk)); rec.Result != passes.ResultOK || slices.Contains(rec.Reasons, "covered") {
					t.Errorf("run %d = %s %v, want it run and finished ok", passes.RunID(tk), rec.Result, rec.Reasons)
				}
			}
		})
	})
}
