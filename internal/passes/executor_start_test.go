package passes_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/scheduler/v3/trigger"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
)

func start(t *testing.T, ex *passes.Executor, req passes.Request) passes.Started {
	t.Helper()
	if req.Source == "" {
		req.Source = passes.SourceUI
	}
	s, err := ex.Start(req)
	if err != nil {
		t.Fatalf("Start(%+v) = %v, want nil", req, err)
	}
	return s
}

// wantRefused fails t unless ex.Start refuses req with passes.ErrJobRunning.
func wantRefused(t *testing.T, ex *passes.Executor, req passes.Request, what string) {
	t.Helper()
	if req.Source == "" {
		req.Source = passes.SourceUI
	}
	if s, err := ex.Start(req); !errors.Is(err, passes.ErrJobRunning) {
		t.Errorf("%s = %+v, %v; want ErrJobRunning", what, s, err)
	}
}

// gated is a run that holds every pass until the gate closes.
func gated(log *runLog, gate <-chan struct{}) passes.RunFunc {
	return func(_ context.Context, req passes.Request) passes.Outcome {
		log.add(req)
		<-gate
		return passes.Outcome{OK: true}
	}
}

func TestExecutor_Start(t *testing.T) {
	t.Run("a start answers its run row id and the requests ahead of it", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			gate := make(chan struct{})
			var log runLog
			ex := f.executor(t, gated(&log, gate))
			running := start(t, ex, passes.Request{Kind: passes.KindQuick})
			synctest.Wait()
			reeval := start(t, ex, passes.Request{Kind: passes.KindReevaluate})
			entry := start(t, ex, passes.Request{Kind: passes.KindEntry, AniListIDs: []int{7}})

			if want := (passes.Started{ID: 1}); running != want {
				t.Errorf("the first start = %+v, want %+v (it runs at once)", running, want)
			}
			if want := (passes.Started{ID: 2}); reeval != want {
				t.Errorf("the second start = %+v, want %+v (it runs next)", reeval, want)
			}
			if want := (passes.Started{ID: 3, Position: 1}); entry != want {
				t.Errorf("the third start = %+v, want %+v", entry, want)
			}
			want := []passes.Queued{{Kind: passes.KindReevaluate, ID: 2}, {Kind: passes.KindEntry, ID: 3}}
			if got := ex.Work().Queued; !slices.Equal(got, want) {
				t.Errorf("Work.Queued = %+v, want %+v", got, want)
			}
			if f.found(t, reeval.ID) {
				t.Errorf("run %d has a row while queued, want none until it starts", reeval.ID)
			}
			close(gate)
		})
	})

	t.Run("a start of a kind queued or running is refused with ErrJobRunning and queues nothing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			gate := make(chan struct{})
			var log runLog
			ex := f.executor(t, gated(&log, gate))
			start(t, ex, passes.Request{Kind: passes.KindQuick})
			synctest.Wait()
			wantRefused(t, ex, passes.Request{Kind: passes.KindQuick}, "a quick check while one runs")
			start(t, ex, passes.Request{Kind: passes.KindReevaluate})
			wantRefused(t, ex, passes.Request{Kind: passes.KindReevaluate}, "a re-evaluate while one waits")
			wantRefused(t, ex, passes.Request{Kind: passes.KindReevaluate, Source: passes.SourcePoll}, "a poll start of a waiting kind")
			if _, err := ex.Submit(passes.Request{Kind: passes.KindReevaluate, Source: passes.SourceTimer}); err != nil {
				t.Errorf("a timer request of a waiting kind = %v, want it queued", err)
			}
			want := []passes.Queued{{Kind: passes.KindReevaluate, ID: 2}, {Kind: passes.KindReevaluate, ID: 3}}
			if got := ex.Work().Queued; !slices.Equal(got, want) {
				t.Errorf("Work.Queued = %+v, want %+v: a refused start queues nothing", got, want)
			}
			close(gate)
			synctest.Wait()
			if f.found(t, 4) {
				t.Error("run 4 exists, want 3 run rows: a refused start writes none")
			}
		})
	})

	t.Run("while a full check runs or waits every start is refused", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			gate := make(chan struct{})
			var log runLog
			ex := f.executor(t, gated(&log, gate))
			start(t, ex, passes.Request{Kind: passes.KindQuick})
			synctest.Wait()
			start(t, ex, passes.Request{Kind: passes.KindFull})
			for _, k := range []passes.Kind{passes.KindQuick, passes.KindFull, passes.KindReevaluate} {
				wantRefused(t, ex, passes.Request{Kind: k}, string(k)+" while a full check waits")
			}
			wantRefused(t, ex, passes.Request{Kind: passes.KindEntry, AniListIDs: []int{7}}, "an entry re-check while a full check waits")
			close(gate)
			synctest.Wait()

			gate = make(chan struct{})
			ex = openRuns(t).executor(t, gated(&log, gate))
			start(t, ex, passes.Request{Kind: passes.KindFull})
			synctest.Wait()
			wantRefused(t, ex, passes.Request{Kind: passes.KindReevaluate}, "a re-evaluate while a full check runs")
			if got := ex.Work().Queued; len(got) != 0 {
				t.Errorf("Work.Queued = %+v, want none", got)
			}
			close(gate)
		})
	})

	t.Run("a cancelled queued request no longer refuses its kind", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			gate := make(chan struct{})
			var log runLog
			ex := f.executor(t, gated(&log, gate))
			start(t, ex, passes.Request{Kind: passes.KindQuick})
			synctest.Wait()
			first := start(t, ex, passes.Request{Kind: passes.KindReevaluate})
			if _, err := ex.Cancel(ownerCtx(t), first.ID); err != nil {
				t.Fatal(err)
			}
			second := start(t, ex, passes.Request{Kind: passes.KindReevaluate})
			if second.ID == first.ID || second.Position != 0 {
				t.Errorf("a re-evaluate after the queued one was cancelled = %+v, want a new request at position 0", second)
			}
			close(gate)
		})
	})

	t.Run("an entry re-check is refused only for the same AniList ids", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			gate := make(chan struct{})
			var log runLog
			ex := f.executor(t, gated(&log, gate))
			start(t, ex, passes.Request{Kind: passes.KindQuick})
			synctest.Wait()
			both := start(t, ex, passes.Request{Kind: passes.KindEntry, AniListIDs: []int{21, 7}})
			wantRefused(t, ex, passes.Request{Kind: passes.KindEntry, AniListIDs: []int{7, 21}}, "the same ids again")
			one := start(t, ex, passes.Request{Kind: passes.KindEntry, AniListIDs: []int{7}})
			if one.ID == both.ID {
				t.Errorf("another id set = %+v, want a request of its own", one)
			}
			close(gate)
			synctest.Wait()
			if rec := f.record(t, both.ID); rec.Kind != passes.KindEntry {
				t.Errorf("run %d kind = %q, want %q", both.ID, rec.Kind, passes.KindEntry)
			}
			reqs := log.all()
			if len(reqs) != 3 {
				t.Fatalf("ran %d passes, want 3", len(reqs))
			}
			if got := reqs[1].AniListIDs; !slices.Equal(got, []int{7, 21}) {
				t.Errorf("the re-check ran with ids %v, want [7 21]", got)
			}
			if got := reqs[2].AniListIDs; !slices.Equal(got, []int{7}) {
				t.Errorf("the second re-check ran with ids %v, want [7]", got)
			}
		})
	})

	t.Run("a pass whose publish committed its finish no longer refuses a start", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			stored, gate := make(chan struct{}, 2), make(chan struct{})
			ex := f.executor(t, func(ctx context.Context, req passes.Request) passes.Outcome {
				err := f.st.Write(ctx, opTestPublish, func(tx *store.Tx) error {
					return req.FinishIn(tx, &passes.Finish{Result: passes.ResultOK})
				})
				if err != nil {
					t.Errorf("publish: %v", err)
				}
				stored <- struct{}{}
				<-gate
				return passes.Outcome{OK: true}
			})
			first := start(t, ex, passes.Request{Kind: passes.KindFull})
			<-stored
			if rec := f.record(t, first.ID); rec.Result != passes.ResultOK {
				t.Fatalf("run %d = %+v, want its stored ok finish", first.ID, rec)
			}
			second, err := ex.Start(passes.Request{Kind: passes.KindFull, Source: passes.SourceUI})
			if want := (passes.Started{ID: first.ID + 1}); err != nil || second != want {
				t.Errorf("a full check after the running one stored its finish = %+v, %v; want %+v, nil", second, err, want)
			}
			close(gate)
			synctest.Wait()
			if rec := f.record(t, second.ID); rec.Result != passes.ResultOK {
				t.Errorf("run %d = %+v, want it run and ok", second.ID, rec)
			}
		})
	})

	t.Run("a finished entry re-check moves the last finished pass", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			ex := f.executor(t, func(context.Context, passes.Request) passes.Outcome { return passes.Outcome{OK: true} })
			s := start(t, ex, passes.Request{Kind: passes.KindEntry, AniListIDs: []int{7}})
			synctest.Wait()
			rec := f.record(t, s.ID)
			if rec.Result != passes.ResultOK {
				t.Fatalf("run = %+v, want ok", rec)
			}
			if got := ex.LastFinished(); !got.Equal(rec.At) {
				t.Errorf("LastFinished = %v, want the re-check's finish %v", got, rec.At)
			}
			if !ex.LastFullFinished().IsZero() {
				t.Errorf("LastFullFinished = %v, want zero: a re-check is no full check", ex.LastFullFinished())
			}
		})
	})

	t.Run("a full queue refuses with ErrFull and writes nothing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			gate := make(chan struct{})
			var log runLog
			ex := f.executor(t, gated(&log, gate))
			defer close(gate)
			submit(t, ex, passes.KindQuick)
			synctest.Wait()
			for range passes.QueueCapacity {
				submit(t, ex, passes.KindQuick)
			}
			if _, err := ex.Start(passes.Request{Kind: passes.KindReevaluate, Source: passes.SourceUI}); !errors.Is(err, trigger.ErrFull) {
				t.Errorf("Start on a full queue = %v, want ErrFull", err)
			}
			if got := len(ex.Work().Queued); got != passes.QueueCapacity {
				t.Errorf("%d requests queued, want the %d the queue held before the refusal", got, passes.QueueCapacity)
			}
			if tk, err := ex.Submit(passes.Request{Kind: passes.KindQuick, Source: passes.SourceUI}); err == nil {
				t.Errorf("Submit on a full queue = run %d, want ErrFull", passes.RunID(tk))
			}
		})
	})

	t.Run("a closed queue refuses with ErrClosed and writes nothing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			var log runLog
			f := openRuns(t)
			ex := f.executor(t, func(_ context.Context, req passes.Request) passes.Outcome {
				log.add(req)
				return passes.Outcome{OK: true}
			})
			ex.Close()
			synctest.Wait()
			if _, err := ex.Start(passes.Request{Kind: passes.KindQuick, Source: passes.SourceUI}); !errors.Is(err, trigger.ErrClosed) {
				t.Errorf("Start after Close = %v, want ErrClosed", err)
			}
			if f.found(t, 1) {
				t.Errorf("run 1 = %+v, want no row for a refused start", f.record(t, 1))
			}
			if got := log.kinds(); len(got) != 0 {
				t.Errorf("ran %v, want nothing", got)
			}
		})
	})
}
