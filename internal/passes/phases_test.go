package passes_test

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The phases of each pipeline as the status words name its steps: a full
// check's step 2 of 8 is walking Sonarr and its step 3 walking Radarr.
var (
	fullCheckPhases = []passes.Phase{
		"started", "walking_sonarr", "walking_radarr", "checking_mapping", "fetching_catalogue",
		"building_feed", "matching", "publishing",
	}
	quickCheckPhases = []passes.Phase{
		"probing", "checking_mapping", "fetching_window", "advancing_feed", "matching", "publishing",
	}
	reevaluatePhases = []passes.Phase{"started", "publishing"}
	entryCheckPhases = []passes.Phase{"started", "fetching_entries", "reading_items", "matching", "publishing"}
)

func TestPipelines(t *testing.T) {
	pipelines := map[string]struct {
		want []passes.Phase
		p    passes.Pipeline
	}{
		"full check":  {p: passes.PipelineFull, want: fullCheckPhases},
		"quick check": {p: passes.PipelineQuick, want: quickCheckPhases},
		"re-evaluate": {p: passes.PipelineReevaluate, want: reevaluatePhases},
		"entry check": {p: passes.PipelineEntry, want: entryCheckPhases},
	}
	for name, tc := range pipelines {
		t.Run(name+" lists its phases in order", func(t *testing.T) {
			if got := tc.p.Phases(); !slices.Equal(got, tc.want) {
				t.Errorf("Phases() = %v, want %v", got, tc.want)
			}
		})
		t.Run(name+" runs in the order of every phase", func(t *testing.T) {
			all := passes.Phases()
			last := -1
			for _, p := range tc.p.Phases() {
				i := slices.Index(all, p)
				if i <= last {
					t.Fatalf("phase %s sits at %d in Phases() %v, after %d: the pipeline is not in its order", p, i, all, last)
				}
				last = i
			}
		})
	}

	t.Run("every phase is one a pipeline or the executor reaches", func(t *testing.T) {
		want := []passes.Phase{passes.PhaseQueued}
		for _, tc := range pipelines {
			want = append(want, tc.want...)
		}
		got := slices.Sorted(slices.Values(passes.Phases()))
		if len(slices.Compact(slices.Clone(got))) != len(got) {
			t.Errorf("Phases() = %v, want each phase once", got)
		}
		slices.Sort(want)
		if want = slices.Compact(want); !slices.Equal(got, want) {
			t.Errorf("Phases() holds %v, want %v", got, want)
		}
	})

	t.Run("the lists are copies", func(t *testing.T) {
		passes.PipelineFull.Phases()[0] = "changed"
		passes.Phases()[0] = "changed"
		if got := passes.PipelineFull.Phases()[0]; got != "started" {
			t.Errorf("PipelineFull.Phases()[0] = %q after a caller's write, want started", got)
		}
		if got := passes.Phases()[0]; got != passes.PhaseQueued {
			t.Errorf("Phases()[0] = %q after a caller's write, want queued", got)
		}
	})
}

func TestExecutor_Phases(t *testing.T) {
	opPublish := store.Op{Name: "test.publish", Kind: store.KindPublish}

	t.Run("each phase lasts from its mark to the next one, the last to the finish", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			type seen struct {
				phase passes.Phase
				step  passes.Step
			}
			var during []seen
			var ex *passes.Executor
			look := func() {
				r := ex.Work().Running
				during = append(during, seen{r.Phase, r.Step})
			}
			ex = f.executor(t, func(ctx context.Context, req passes.Request) passes.Outcome {
				req.Follow(passes.PipelineEntry)
				look()
				time.Sleep(time.Second)
				req.Reached(passes.PhaseFetchingEntries)
				look()
				time.Sleep(2 * time.Second)
				req.Reached(passes.PhaseReadingItems)
				look()
				time.Sleep(3 * time.Second)
				req.Reached(passes.PhaseMatching)
				look()
				time.Sleep(4 * time.Second)
				if !req.Publishing() {
					t.Error("Publishing = false for a pass nobody cancelled")
				}
				look()
				err := f.st.Write(ctx, opPublish, func(tx *store.Tx) error {
					time.Sleep(5 * time.Second)
					return req.FinishIn(tx, &passes.Finish{Result: passes.ResultOK})
				})
				if err != nil {
					t.Errorf("publish: %v", err)
				}
				return passes.Outcome{OK: true}
			})
			tk := submit(t, ex, passes.KindEntry)
			time.Sleep(time.Minute)
			result(t, tk)
			want := []seen{
				{"started", passes.Step{N: 1, Of: 5}},
				{"fetching_entries", passes.Step{N: 2, Of: 5}},
				{"reading_items", passes.Step{N: 3, Of: 5}},
				{"matching", passes.Step{N: 4, Of: 5}},
				{"publishing", passes.Step{N: 5, Of: 5}},
			}
			if !slices.Equal(during, want) {
				t.Errorf("Work during the pass = %v, want %v", during, want)
			}
			rec := f.record(t, 1)
			wantDurations := []passes.PhaseDuration{
				{Phase: "started", Duration: time.Second},
				{Phase: "fetching_entries", Duration: 2 * time.Second},
				{Phase: "reading_items", Duration: 3 * time.Second},
				{Phase: "matching", Duration: 4 * time.Second},
				{Phase: "publishing", Duration: 5 * time.Second},
			}
			if got := rec.PhaseDurations(); !slices.Equal(got, wantDurations) {
				t.Errorf("phase durations = %v, want %v", got, wantDurations)
			}
			if rec.Phase != passes.PhasePublishing || rec.Step != (passes.Step{N: 5, Of: 5}) {
				t.Errorf("finished at %s %v, want publishing, step 5 of 5", rec.Phase, rec.Step)
			}
		})
	})

	t.Run("a phase outside the pipeline moves Work with no step and has no duration", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			var outside passes.Running
			var ex *passes.Executor
			ex = f.executor(t, func(_ context.Context, req passes.Request) passes.Outcome {
				req.Follow(passes.PipelineQuick)
				time.Sleep(time.Second)
				req.Reached(passes.PhaseProbing)
				time.Sleep(2 * time.Second)
				req.Reached("unlisted")
				outside = *ex.Work().Running
				time.Sleep(3 * time.Second)
				req.Reached(passes.PhaseCheckingMapping)
				time.Sleep(4 * time.Second)
				return passes.Outcome{OK: true}
			})
			tk := submit(t, ex, passes.KindQuick)
			time.Sleep(time.Minute)
			result(t, tk)
			if outside.Phase != "unlisted" || outside.Step != (passes.Step{Of: 6}) {
				t.Errorf("Work at a phase outside the pipeline = %s %v, want unlisted with no step of 6", outside.Phase, outside.Step)
			}
			rec := f.record(t, tk.ID)
			want := []passes.PhaseDuration{
				{Phase: "probing", Duration: 2 * time.Second}, {Phase: "checking_mapping", Duration: 4 * time.Second},
			}
			if got := rec.PhaseDurations(); !slices.Equal(got, want) {
				t.Errorf("phase durations = %v, want %v: started is no quick check step, and unlisted none at all", got, want)
			}
		})
	})

	t.Run("a pass that follows no pipeline records no step and no duration", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			ex := f.executor(t, func(_ context.Context, req passes.Request) passes.Outcome {
				time.Sleep(time.Second)
				req.Reached(passes.PhaseProbing)
				time.Sleep(time.Second)
				return passes.Outcome{OK: true}
			})
			tk := submit(t, ex, passes.KindQuick)
			time.Sleep(time.Minute)
			result(t, tk)
			rec := f.record(t, tk.ID)
			if rec.Phase != passes.PhaseProbing || rec.Step != (passes.Step{}) || len(rec.Durations) != 0 {
				t.Errorf("run = %s %v %v, want probing with no step and no durations", rec.Phase, rec.Step, rec.Durations)
			}
		})
	})

	t.Run("a cancelled pass keeps the phase and step it reached, timed to the cancel", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			ex := f.executor(t, func(ctx context.Context, req passes.Request) passes.Outcome {
				req.Follow(passes.PipelineFull)
				time.Sleep(time.Second)
				req.Reached(passes.PhaseWalkingSonarr)
				time.Sleep(2 * time.Second)
				req.Reached(passes.PhaseWalkingRadarr)
				<-ctx.Done()
				return passes.Outcome{OK: true}
			})
			tk := submit(t, ex, passes.KindFull)
			time.Sleep(10 * time.Second)
			if stopping, err := ex.Cancel(ownerCtx(t), tk.ID); err != nil || !stopping {
				t.Fatalf("Cancel = (%t, %v), want stopping", stopping, err)
			}
			synctest.Wait()
			rec := f.record(t, tk.ID)
			if rec.Result != passes.ResultCancelled || rec.Phase != passes.PhaseWalkingRadarr || rec.Step != (passes.Step{N: 3, Of: 8}) {
				t.Errorf("run = %s at %s %v, want cancelled walking_radarr, step 3 of 8", rec.Result, rec.Phase, rec.Step)
			}
			want := []passes.PhaseDuration{
				{Phase: "started", Duration: time.Second},
				{Phase: "walking_sonarr", Duration: 2 * time.Second},
				{Phase: "walking_radarr", Duration: 7 * time.Second},
			}
			if got := rec.PhaseDurations(); !slices.Equal(got, want) {
				t.Errorf("phase durations = %v, want %v", got, want)
			}
		})
	})
}

func TestRecordPhaseDurations(t *testing.T) {
	t.Run("durations come in the order of Phases, an unknown phase last", func(t *testing.T) {
		rec := passes.Record{Durations: map[passes.Phase]time.Duration{
			"publishing": 5 * time.Millisecond, "zz_unknown": time.Millisecond, "aa_unknown": 2 * time.Millisecond,
			"walking_sonarr": 3 * time.Millisecond, "started": 4 * time.Millisecond,
		}}
		want := []passes.PhaseDuration{
			{Phase: "started", Duration: 4 * time.Millisecond},
			{Phase: "walking_sonarr", Duration: 3 * time.Millisecond},
			{Phase: "publishing", Duration: 5 * time.Millisecond},
			{Phase: "aa_unknown", Duration: 2 * time.Millisecond},
			{Phase: "zz_unknown", Duration: time.Millisecond},
		}
		if got := rec.PhaseDurations(); !slices.Equal(got, want) {
			t.Errorf("PhaseDurations() = %v, want %v", got, want)
		}
	})
	t.Run("a run with none has none", func(t *testing.T) {
		if got := (&passes.Record{}).PhaseDurations(); len(got) != 0 {
			t.Errorf("PhaseDurations() = %v, want none", got)
		}
	})
}
