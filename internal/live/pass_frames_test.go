package live_test

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestPassProgressFrames: a pass's queue, start and phase marks live in the
// executor's memory, so each mark sends one run_progress frame with no
// revision, Work then names the phase and step, and the store commits only
// the start row and the publish.
func TestPassProgressFrames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		f := newFeed(t)
		f.SetEpoch(testEpoch)
		st := storetest.Open(t, func(o *store.Options) { o.OnSaved = f.OnSaved })
		runs := passes.New(time.Now, func(s string) string { return s })
		stream := f.open(session("s1", time.Hour, time.Hour))
		synctest.Wait()

		var calls atomic.Int64
		marks := []passes.Phase{passes.PhaseProbing, passes.PhaseCheckingMapping, passes.PhaseFetchingWindow}
		marked, next := make(chan struct{}), make(chan struct{})
		var beforePublish uint64
		opPublish := store.Op{Name: "test.publish"}
		ex := passes.NewExecutor(func(ctx context.Context, req passes.Request) passes.Outcome {
			req.Follow(passes.PipelineQuick)
			for _, p := range marks {
				req.Reached(p)
				marked <- struct{}{}
				<-next
			}
			beforePublish = storetest.Rev(t, st)
			req.Publishing()
			err := st.Write(ctx, opPublish, func(tx *store.Tx) error {
				return req.FinishIn(tx, &passes.Finish{Result: passes.ResultOK})
			})
			return passes.Outcome{OK: err == nil}
		}, st, runs, passes.WithProgress(func() {
			calls.Add(1)
			f.Notify(wire.KindRunProgress)
		}))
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
		tk, err := ex.Submit(passes.Request{Kind: passes.KindQuick, Source: passes.SourceUI})
		if err != nil {
			t.Fatal(err)
		}
		var started uint64
		var before int64
		for i, p := range marks {
			<-marked
			synctest.Wait()
			if i == 0 {
				started = storetest.Rev(t, st)
			} else if got := calls.Load() - before; got != 1 {
				t.Errorf("the %s mark called the progress hook %d times, want 1", p, got)
			}
			w := ex.Work()
			if w.Running == nil || w.Running.ID != tk.ID || w.Running.Phase != p || w.Running.Step != (passes.Step{N: i + 1, Of: 6}) {
				t.Errorf("Work after the %s mark = %+v, want run %d at %s, step %d of 6", p, w.Running, tk.ID, p, i+1)
			}
			if got := storetest.Rev(t, st); got != started {
				t.Errorf("the store is at rev %d after the %s mark, want the start row's %d", got, p, started)
			}
			before = calls.Load()
			next <- struct{}{}
		}
		<-tk.Result()
		synctest.Wait()
		if beforePublish != started {
			t.Errorf("the store moved from rev %d to %d between the start row and the publish, want no commit", started, beforePublish)
		}
		f.CloseSessions([]string{"s1"})

		var runsRevs []float64
		progressFrames := 0
		for _, fr := range stream.changed(t) {
			kinds, _ := fr["kinds"].([]any)
			switch {
			case slices.Equal(kinds, []any{"run_progress"}):
				progressFrames++
				if _, ok := fr["rev"]; ok {
					t.Errorf("run_progress frame %v carries a rev, want none", fr)
				}
			case slices.Equal(kinds, []any{"runs"}):
				rev, _ := fr["rev"].(float64)
				runsRevs = append(runsRevs, rev)
			default:
				t.Errorf("frame %v, want one naming run_progress or runs alone", fr)
			}
		}
		if len(runsRevs) != 2 || runsRevs[0] != float64(started) {
			t.Errorf("runs frames at revs %v, want two: the start row at %d and the publish", runsRevs, started)
		}
		if n := calls.Load(); int64(progressFrames) != n || n < int64(len(marks)) {
			t.Errorf("%d run_progress frames for %d hook calls, want one frame per call and one call per mark at least", progressFrames, n)
		}
	})
}
