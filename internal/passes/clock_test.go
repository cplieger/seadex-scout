package passes_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/passes"
)

// stoppedClock is a passes.Clock that reads at and never moves.
type stoppedClock struct{ at time.Time }

func (c stoppedClock) Now() time.Time { return c.at }

// Every stamp a run row stores is the executor's clock, five years from the
// wall clock here, including a finish the executor writes itself.
func TestExecutor_StampsOnItsClock(t *testing.T) {
	far := time.Date(2031, 6, 1, 9, 30, 0, 0, time.UTC)

	t.Run("a pass that stores no finish of its own", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			ex := passes.NewExecutor(func(context.Context, passes.Request) passes.Outcome {
				time.Sleep(time.Minute)
				return passes.Outcome{OK: true}
			}, f.st, f.runs, passes.WithClock(stoppedClock{far}))
			startExecutor(t, ex)
			tk := submit(t, ex, passes.KindQuick)
			time.Sleep(2 * time.Minute)
			result(t, tk)
			rec := f.record(t, 1)
			for name, at := range map[string]time.Time{"queued": rec.Queued, "started": rec.Started, "finished": rec.At} {
				if !at.Equal(far) {
					t.Errorf("the row's %s = %v, want the executor's clock %v", name, at, far)
				}
			}
			if got := f.latest(t).Finished; !got.Equal(far) {
				t.Errorf("the last pass finished at %v, want %v", got, far)
			}
		})
	})

	t.Run("a request cancelled while queued finishes at the executor's clock", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			release := make(chan struct{})
			ex := passes.NewExecutor(func(context.Context, passes.Request) passes.Outcome {
				<-release
				return passes.Outcome{OK: true}
			}, f.st, f.runs, passes.WithClock(stoppedClock{far}))
			startExecutor(t, ex)
			first := submit(t, ex, passes.KindFull)
			synctest.Wait()
			queued := submit(t, ex, passes.KindQuick)
			if _, err := ex.Cancel(ownerCtx(t), passes.RunID(queued)); err != nil {
				t.Fatalf("Cancel(%d) = %v, want nil", passes.RunID(queued), err)
			}
			close(release)
			synctest.Wait()
			result(t, first)
			rec := f.record(t, passes.RunID(queued))
			if rec.Result != passes.ResultCancelled || !rec.At.Equal(far) {
				t.Errorf("record = %+v, want cancelled at %v", rec, far)
			}
		})
	})

	t.Run("a run the previous process left open closes at the tables' clock", func(t *testing.T) {
		capture.Default(t)
		f := openRuns(t)
		f.runs = runsAt(func() time.Time { return far })
		id := f.open(t, passes.KindFull, far.Add(-time.Hour), far.Add(-time.Hour))
		f.write(t, f.runs.CloseInterrupted)
		if rec := f.record(t, id); !rec.At.Equal(far) || rec.Result != passes.ResultInterrupted {
			t.Errorf("record = %+v, want interrupted at %v", rec, far)
		}
	})
}
