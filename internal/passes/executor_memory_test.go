package passes_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
)

func ownerCtx(t *testing.T) context.Context { return store.WithActor(t.Context(), store.ActorOwner) }

func (f *runsFixture) rev(t *testing.T) uint64 {
	t.Helper()
	var rev uint64
	f.read(t, func(r *bolttable.ReadTx) error {
		var err error
		rev, err = r.Rev()
		return err
	})
	return rev
}

// progress records the executor's Work at each call of its progress hook.
type progress struct {
	ex    *passes.Executor
	works []passes.Work
	mu    sync.Mutex
}

func (p *progress) hook() {
	w := p.ex.Work()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.works = append(p.works, w)
}

func (p *progress) phases() []passes.Phase {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []passes.Phase
	for _, w := range p.works {
		if w.Running != nil && (len(out) == 0 || out[len(out)-1] != w.Running.Phase) {
			out = append(out, w.Running.Phase)
		}
	}
	return out
}

func TestExecutor_ProgressInMemory(t *testing.T) {
	t.Run("a full check commits two revisions of its own: its start row and its publish", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			ex := f.executor(t, func(ctx context.Context, req passes.Request) passes.Outcome {
				req.Follow(passes.PipelineFull)
				req.Reached(passes.PhaseWalkingSonarr)
				req.Reached(passes.PhaseWalkingRadarr)
				if !req.Publishing() {
					return passes.Outcome{}
				}
				err := f.st.Write(ctx, opTestPublish, func(tx *store.Tx) error {
					return req.FinishIn(tx, &passes.Finish{Result: passes.ResultOK})
				})
				return passes.Outcome{OK: err == nil}
			})
			before := f.rev(t)
			tk := submit(t, ex, passes.KindFull)
			synctest.Wait()
			if out := result(t, tk); !out.OK {
				t.Fatalf("result = %+v, want ok", out)
			}
			if got := f.rev(t) - before; got != 2 {
				t.Errorf("the full check committed %d revisions, want 2", got)
			}
			if rec := f.record(t, tk.ID); rec.Result != passes.ResultOK || rec.Phase != passes.PhasePublishing {
				t.Errorf("row = %s at %s, want ok at publishing", rec.Result, rec.Phase)
			}
		})
	})

	t.Run("Work names the running pass's phase and step and the queued requests, and each change calls the hook", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			p := &progress{}
			marked, release := make(chan struct{}), make(chan struct{})
			p.ex = passes.NewExecutor(func(_ context.Context, req passes.Request) passes.Outcome {
				if req.Kind != passes.KindFull {
					return passes.Outcome{OK: true}
				}
				req.Follow(passes.PipelineFull)
				req.Reached(passes.PhaseWalkingSonarr)
				req.Reached(passes.PhaseWalkingRadarr)
				close(marked)
				<-release
				return passes.Outcome{OK: true}
			}, f.st, f.runs, passes.WithProgress(p.hook))
			startExecutor(t, p.ex)
			full := submit(t, p.ex, passes.KindFull)
			<-marked
			quick := submit(t, p.ex, passes.KindQuick)
			synctest.Wait()
			w := p.ex.Work()
			if w.Running == nil {
				t.Fatal("Work has no running pass")
			}
			got := *w.Running
			if got.ID != full.ID || got.Kind != passes.KindFull || got.Phase != passes.PhaseWalkingRadarr ||
				got.Step != (passes.Step{N: 3, Of: 8}) || got.Started.IsZero() {
				t.Errorf("Work.Running = %+v, want run %d, full, walking_radarr, step 3 of 8, started", got, full.ID)
			}
			if want := []passes.Queued{{ID: quick.ID, Kind: passes.KindQuick}}; len(w.Queued) != 1 || w.Queued[0] != want[0] {
				t.Errorf("Work.Queued = %+v, want %+v", w.Queued, want)
			}
			wantPhases := []passes.Phase{passes.PhaseStarted, passes.PhaseWalkingSonarr, passes.PhaseWalkingRadarr}
			if got := p.phases(); !equalPhases(got, wantPhases) {
				t.Errorf("the hook saw phases %v, want %v", got, wantPhases)
			}
			if rec := f.record(t, full.ID); rec.Phase != passes.PhaseStarted || rec.Step != (passes.Step{}) {
				t.Errorf("the running pass's row = %s %v, want its start row, started with no step", rec.Phase, rec.Step)
			}
			if f.found(t, quick.ID) {
				t.Error("the queued request has a row, want none until it starts")
			}
			close(release)
			synctest.Wait()
			if w := p.ex.Work(); w.Running != nil || len(w.Queued) != 0 {
				t.Errorf("Work = %+v once both passes finished, want nothing running or queued", w)
			}
		})
	})
}

func equalPhases(a, b []passes.Phase) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestExecutor_CancelInMemory(t *testing.T) {
	t.Run("a request cancelled while queued finishes one row cancelled by its canceller and answers its submitter cancelled", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			gate := make(chan struct{})
			ex := f.executor(t, gated(&runLog{}, gate))
			submit(t, ex, passes.KindFull)
			synctest.Wait()
			queued := submit(t, ex, passes.KindQuick)
			before := f.rev(t)
			stopping, err := ex.Cancel(ownerCtx(t), queued.ID)
			if err != nil || stopping {
				t.Fatalf("Cancel = %v, %v, want false, nil", stopping, err)
			}
			if out := result(t, queued); out.OK || out.Reason != "cancelled" {
				t.Errorf("result = %+v, want not ok, cancelled", out)
			}
			if got := f.rev(t) - before; got != 1 {
				t.Errorf("the cancel committed %d revisions, want 1", got)
			}
			rec := f.record(t, queued.ID)
			if rec.Result != passes.ResultCancelled || rec.CancelledBy != store.ActorOwner || !rec.Started.IsZero() {
				t.Errorf("row = %+v, want cancelled by owner, never started", rec)
			}
			if w := ex.Work(); len(w.Queued) != 0 {
				t.Errorf("Work.Queued = %+v, want the cancelled request gone", w.Queued)
			}
			close(gate)
		})
	})

	t.Run("a cancel of a running pass finishes its row cancelled at the phase and step it reached", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			marked := make(chan struct{})
			ex := f.executor(t, func(ctx context.Context, req passes.Request) passes.Outcome {
				req.Follow(passes.PipelineFull)
				req.Reached(passes.PhaseWalkingSonarr)
				close(marked)
				<-ctx.Done()
				return passes.Outcome{}
			})
			tk := submit(t, ex, passes.KindFull)
			<-marked
			stopping, err := ex.Cancel(ownerCtx(t), tk.ID)
			if err != nil || !stopping {
				t.Fatalf("Cancel = %v, %v, want true, nil", stopping, err)
			}
			synctest.Wait()
			if out := result(t, tk); out.OK || out.Reason != "cancelled" {
				t.Errorf("result = %+v, want not ok, cancelled", out)
			}
			rec := f.record(t, tk.ID)
			if rec.Result != passes.ResultCancelled || rec.Phase != passes.PhaseWalkingSonarr ||
				rec.Step != (passes.Step{N: 2, Of: 8}) || rec.CancelledBy != store.ActorOwner {
				t.Errorf("row = %s at %s %v by %q, want cancelled at walking_sonarr, step 2 of 8, by owner",
					rec.Result, rec.Phase, rec.Step, rec.CancelledBy)
			}
		})
	})

	t.Run("a cancel during the publish refuses and a finished or unknown id is not found", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			publishing, release := make(chan struct{}), make(chan struct{})
			ex := f.executor(t, func(_ context.Context, req passes.Request) passes.Outcome {
				req.Publishing()
				close(publishing)
				<-release
				return passes.Outcome{OK: true}
			})
			tk := submit(t, ex, passes.KindQuick)
			<-publishing
			if _, err := ex.Cancel(ownerCtx(t), tk.ID); !errors.Is(err, passes.ErrPassPublishing) {
				t.Errorf("Cancel during the publish = %v, want ErrPassPublishing", err)
			}
			close(release)
			synctest.Wait()
			if _, err := ex.Cancel(ownerCtx(t), tk.ID); !errors.Is(err, passes.ErrPassNotFound) {
				t.Errorf("Cancel of a finished pass = %v, want ErrPassNotFound", err)
			}
			if _, err := ex.Cancel(ownerCtx(t), tk.ID+10); !errors.Is(err, passes.ErrPassNotFound) {
				t.Errorf("Cancel of an unknown id = %v, want ErrPassNotFound", err)
			}
		})
	})
}

// openRunsFile opens the runs store at path; the caller closes it.
func openRunsFile(t *testing.T, path string) *runsFixture {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	runs, err := passes.Declare(s, time.Now, func(s string) string { return s })
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(path, s, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	return &runsFixture{st: st, runs: runs}
}

func TestExecutor_AcrossARestart(t *testing.T) {
	t.Run("a process killed during a pass leaves its start row, which the next start closes interrupted", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			marked, release := make(chan struct{}), make(chan struct{})
			ex := f.executor(t, func(_ context.Context, req passes.Request) passes.Outcome {
				req.Follow(passes.PipelineQuick)
				req.Reached(passes.PhaseFetchingWindow)
				close(marked)
				<-release
				return passes.Outcome{OK: true}
			})
			tk := submit(t, ex, passes.KindQuick)
			<-marked
			rec := f.record(t, tk.ID)
			if rec.Result != "" || rec.Started.IsZero() || rec.Phase != passes.PhaseStarted {
				t.Errorf("the running pass's row = %+v, want open, started, at started", rec)
			}
			f.write(t, f.runs.CloseInterrupted)
			if rec := f.record(t, tk.ID); rec.Result != passes.ResultInterrupted || rec.Phase != passes.PhaseStarted {
				t.Errorf("the closed row = %s at %s, want interrupted at started", rec.Result, rec.Phase)
			}
			close(release)
		})
	})

	t.Run("ids keep rising across a restart", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			path := filepath.Join(t.TempDir(), "seadex-scout.db")
			first := openRunsFile(t, path)
			held := make(chan struct{})
			ex := passes.NewExecutor(func(_ context.Context, req passes.Request) passes.Outcome {
				if req.Kind == passes.KindFull {
					<-held
				}
				return passes.Outcome{OK: true}
			}, first.st, first.runs)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { defer close(done); ex.Run(ctx) }()
			for range 3 {
				tk := submit(t, ex, passes.KindQuick)
				synctest.Wait()
				result(t, tk)
			}
			submit(t, ex, passes.KindFull)
			synctest.Wait()
			queued := submit(t, ex, passes.KindQuick)
			last := queued.ID
			cancel()
			close(held)
			ex.Close()
			<-done
			if err := first.st.Close(); err != nil {
				t.Fatal(err)
			}
			second := openRunsFile(t, path)
			t.Cleanup(func() { _ = second.st.Close() })
			if rec := second.record(t, last); rec.Result != passes.ResultInterrupted {
				t.Errorf("the request queued at shutdown = %s, want interrupted", rec.Result)
			}
			gate := make(chan struct{})
			again := second.executor(t, gated(&runLog{}, gate))
			s := start(t, again, passes.Request{Kind: passes.KindQuick})
			if s.ID <= last {
				t.Errorf("the first id after the restart = %d, want above %d", s.ID, last)
			}
			close(gate)
		})
	})
}
