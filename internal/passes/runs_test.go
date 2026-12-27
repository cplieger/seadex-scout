package passes_test

import (
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
)

// newExecutor builds an executor over a new store of its own.
func newExecutor(t *testing.T, run passes.RunFunc) *passes.Executor {
	t.Helper()
	f := openRuns(t)
	return passes.NewExecutor(run, f.st, f.runs)
}

var opTestPublish = store.Op{Name: "test.publish", Kind: store.KindPublish}

type runsFixture struct {
	st   *store.Store
	runs *passes.Tables
}

func openRuns(t *testing.T) *runsFixture {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	runs, err := passes.Declare(s, time.Now, func(s string) string { return s })
	if err != nil {
		t.Fatalf("Declare: %v", err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "seadex-scout.db"), s, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &runsFixture{st: st, runs: runs}
}

func (f *runsFixture) write(t *testing.T, fn func(tx *store.Tx) error) {
	t.Helper()
	if err := f.st.Write(t.Context(), passes.OpRunStart, fn); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// nextID is the first run id the store holds no row for.
func (f *runsFixture) nextID(t *testing.T) uint64 {
	t.Helper()
	id := uint64(1)
	for f.found(t, id) {
		id++
	}
	return id
}

// open writes the start row of a timer pass of kind queued at queued and
// started at started, and returns its id.
func (f *runsFixture) open(t *testing.T, kind passes.Kind, queued, started time.Time) uint64 {
	t.Helper()
	rec := passes.Record{ID: f.nextID(t), Kind: kind, Trigger: passes.SourceTimer, Queued: queued, Started: started, Phase: passes.PhaseStarted}
	f.write(t, func(tx *store.Tx) error { return f.runs.Begin(tx, &rec) })
	return rec.ID
}

// finish finishes open run id with fin.
func (f *runsFixture) finish(t *testing.T, id uint64, fin *passes.Finish) passes.Latest {
	t.Helper()
	rec := f.record(t, id)
	rec.Finish = *fin
	return f.finishRecord(t, &rec)
}

func (f *runsFixture) finishRecord(t *testing.T, rec *passes.Record) passes.Latest {
	t.Helper()
	var l passes.Latest
	f.write(t, func(tx *store.Tx) error {
		var err error
		l, err = f.runs.Finish(tx, rec)
		return err
	})
	return l
}

// never writes the one row of a timer request of kind queued at queued that
// never started and finished with fin, and returns its id.
func (f *runsFixture) never(t *testing.T, kind passes.Kind, queued time.Time, fin *passes.Finish) uint64 {
	t.Helper()
	rec := passes.Record{ID: f.nextID(t), Kind: kind, Trigger: passes.SourceTimer, Queued: queued, Phase: passes.PhaseQueued, Finish: *fin}
	f.finishRecord(t, &rec)
	return rec.ID
}

// ran starts and finishes one pass of kind ending res at at.
func (f *runsFixture) ran(t *testing.T, kind passes.Kind, res passes.Result, at time.Time) uint64 {
	t.Helper()
	id := f.open(t, kind, at.Add(-2*time.Minute), at.Add(-time.Minute))
	f.finish(t, id, &passes.Finish{At: at, Result: res})
	return id
}

func (f *runsFixture) record(t *testing.T, id uint64) passes.Record {
	t.Helper()
	var rec passes.Record
	var found bool
	f.read(t, func(r *bolttable.ReadTx) error {
		var err error
		rec, found, err = f.runs.Run(r, id)
		return err
	})
	if !found {
		t.Fatalf("run %d not found", id)
	}
	return rec
}

func (f *runsFixture) found(t *testing.T, id uint64) bool {
	t.Helper()
	var found bool
	f.read(t, func(r *bolttable.ReadTx) error {
		var err error
		_, found, err = f.runs.Run(r, id)
		return err
	})
	return found
}

func (f *runsFixture) latest(t *testing.T) passes.Latest {
	t.Helper()
	var l passes.Latest
	f.read(t, func(r *bolttable.ReadTx) error {
		var err error
		l, err = f.runs.Latest(r)
		return err
	})
	return l
}

func (f *runsFixture) head(t *testing.T) uint64 {
	t.Helper()
	var h uint64
	f.read(t, func(r *bolttable.ReadTx) error {
		var err error
		h, err = f.st.SeqHead(r)
		return err
	})
	return h
}

func (f *runsFixture) read(t *testing.T, fn func(r *bolttable.ReadTx) error) {
	t.Helper()
	if err := f.st.View(t.Context(), fn); err != nil {
		t.Fatalf("read: %v", err)
	}
}

var t0 = time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)

func TestRunRows(t *testing.T) {
	t.Run("a start row holds its kind, trigger, queue and start times and no finish", func(t *testing.T) {
		f := openRuns(t)
		id := f.open(t, passes.KindFull, t0, t0.Add(time.Second))
		rec := f.record(t, id)
		if rec.Kind != passes.KindFull || rec.Trigger != passes.SourceTimer || !rec.Queued.Equal(t0) || !rec.Started.Equal(t0.Add(time.Second)) {
			t.Errorf("record = %+v, want full from the timer queued at %v, started a second later", rec, t0)
		}
		if rec.Phase != passes.PhaseStarted || !rec.At.IsZero() || rec.Result != "" || rec.Seq != 0 {
			t.Errorf("record = %+v, want phase started, not finished", rec)
		}
	})

	t.Run("a finish writes the phase and step the run reached and closes it with its seq", func(t *testing.T) {
		f := openRuns(t)
		id := f.open(t, passes.KindFull, t0, t0.Add(time.Second))
		before := f.head(t)
		rec := f.record(t, id)
		rec.Phase, rec.Step = "arrs_walked", passes.Step{N: 3, Of: 8}
		rec.Finish = passes.Finish{
			At: t0.Add(time.Minute), Result: passes.ResultDegraded,
			Reasons: []string{"walk-empty", "anilist-degraded", "mapping-stale"},
			Skipped: []passes.Skip{
				{Arr: "sonarr", Reason: "walk-failed", Failure: arrwalk.ArrFailure{Code: "arr_unreachable", Cause: "refused"}},
				{Arr: "radarr", Reason: "walk-empty"},
			},
			Partial:   map[string]int{"sonarr": 3},
			Counts:    passes.Counts{Judged: 700, Changed: 4},
			Feed:      passes.FeedCounts{New: 2, PerTracker: map[string]int{"nyaa": 2}, HeldAB: 1},
			Durations: map[passes.Phase]time.Duration{"arrs_walked": 1500 * time.Millisecond},
			FetchAt:   t0.Add(2 * time.Second), Compared: true, Baseline: true,
		}
		f.finishRecord(t, &rec)
		rec = f.record(t, id)
		if rec.Seq != before+1 || f.head(t) != before+1 {
			t.Errorf("seq = %d, head = %d, want both %d", rec.Seq, f.head(t), before+1)
		}
		if rec.Phase != "arrs_walked" || rec.Step != (passes.Step{N: 3, Of: 8}) {
			t.Errorf("phase = %q %v, want the phase and step it reached, arrs_walked 3 of 8", rec.Phase, rec.Step)
		}
		if !slices.Equal(rec.Reasons, []string{"walk-empty", "anilist-degraded", "mapping-stale"}) {
			t.Errorf("reasons = %q, want them in the order given, most severe first", rec.Reasons)
		}
		wantSkipped := []passes.Skip{
			{Arr: "radarr", Reason: "walk-empty"},
			{Arr: "sonarr", Reason: "walk-failed", Failure: arrwalk.ArrFailure{Code: "arr_unreachable", Cause: "refused"}},
		}
		if !slices.Equal(rec.Skipped, wantSkipped) {
			t.Errorf("skipped = %+v, want %+v", rec.Skipped, wantSkipped)
		}
		if rec.Partial["sonarr"] != 3 || rec.Counts.Judged != 700 || rec.Counts.Changed != 4 {
			t.Errorf("partial %v counts %+v, want sonarr 3 and 700 judged, 4 changed", rec.Partial, rec.Counts)
		}
		if rec.Feed.New != 2 || rec.Feed.PerTracker["nyaa"] != 2 || rec.Feed.HeldAB != 1 {
			t.Errorf("feed = %+v", rec.Feed)
		}
		if rec.Durations["arrs_walked"] != 1500*time.Millisecond {
			t.Errorf("durations = %v", rec.Durations)
		}
		if !rec.FetchAt.Equal(t0.Add(2*time.Second)) || !rec.Compared || !rec.Baseline {
			t.Errorf("record = %+v, want fetch at +2s, compared, baseline", rec)
		}
	})

	t.Run("a skipped arr's episode budget keeps its counts", func(t *testing.T) {
		f := openRuns(t)
		id := f.open(t, passes.KindFull, t0, t0.Add(time.Second))
		budget := passes.Skip{Arr: "sonarr", Reason: "walk-failed", Failure: arrwalk.ArrFailure{Code: arrwalk.FailureEpisodesFailed, Failed: 5, Kept: 40}}
		f.finish(t, id, &passes.Finish{At: t0.Add(time.Minute), Result: passes.ResultDegraded, Reasons: []string{"walk-failed"}, Skipped: []passes.Skip{budget}})
		if got := f.record(t, id).Skipped; !slices.Equal(got, []passes.Skip{budget}) {
			t.Errorf("skipped = %+v, want %+v", got, []passes.Skip{budget})
		}
	})

	t.Run("two finishes in two transactions take rising seqs", func(t *testing.T) {
		f := openRuns(t)
		a, b := f.ran(t, passes.KindQuick, passes.ResultOK, t0), f.ran(t, passes.KindQuick, passes.ResultOK, t0.Add(time.Minute))
		if sa, sb := f.record(t, a).Seq, f.record(t, b).Seq; sa == 0 || sb <= sa {
			t.Errorf("seqs = %d, %d, want rising and set", sa, sb)
		}
	})

	t.Run("a start write stamps no seq", func(t *testing.T) {
		f := openRuns(t)
		before := f.head(t)
		f.open(t, passes.KindQuick, t0, t0)
		if h := f.head(t); h != before {
			t.Errorf("head = %d, want %d: only the finish is an activity row", h, before)
		}
	})

	t.Run("a second finish and a second start of a run are refused", func(t *testing.T) {
		f := openRuns(t)
		id := f.ran(t, passes.KindQuick, passes.ResultOK, t0)
		again := f.record(t, id)
		again.Finish = passes.Finish{At: t0.Add(time.Hour), Result: passes.ResultFailed}
		err := f.st.Write(t.Context(), passes.OpRunFinish, func(tx *store.Tx) error {
			_, err := f.runs.Finish(tx, &again)
			return err
		})
		if err == nil {
			t.Error("a second finish committed, want it refused")
		}
		if rec := f.record(t, id); rec.Result != passes.ResultOK || !rec.At.Equal(t0) {
			t.Errorf("record = %+v, want the first finish kept", rec)
		}
		err = f.st.Write(t.Context(), passes.OpRunStart, func(tx *store.Tx) error {
			return f.runs.Begin(tx, &passes.Record{ID: id, Kind: passes.KindFull, Queued: t0, Started: t0})
		})
		if err == nil {
			t.Error("a start of a run that has a row committed, want it refused")
		}
		if rec := f.record(t, id); rec.Kind != passes.KindQuick || rec.Result != passes.ResultOK {
			t.Errorf("record = %+v, want the finished quick check kept", rec)
		}
	})
}

func TestLatest(t *testing.T) {
	t.Run("an empty store has no latest run", func(t *testing.T) {
		f := openRuns(t)
		if l := f.latest(t); l != (passes.Latest{}) {
			t.Errorf("latest = %+v, want zero", l)
		}
	})

	t.Run("a completed full check moves the finished, full and completed full times", func(t *testing.T) {
		f := openRuns(t)
		id := f.ran(t, passes.KindFull, passes.ResultOK, t0)
		want := passes.Latest{Finished: t0, FinishedRun: id, Full: t0, FullRun: id, CompletedFull: t0, CompletedFullRun: id}
		if l := f.latest(t); l != want {
			t.Errorf("latest = %+v, want %+v", l, want)
		}
	})

	t.Run("a degraded full check is completed", func(t *testing.T) {
		f := openRuns(t)
		id := f.ran(t, passes.KindFull, passes.ResultDegraded, t0)
		if l := f.latest(t); l.CompletedFullRun != id || !l.CompletedFull.Equal(t0) {
			t.Errorf("latest = %+v, want completed full %d at %v", l, id, t0)
		}
	})

	t.Run("a failed full check counts as finished and not as completed", func(t *testing.T) {
		f := openRuns(t)
		ok := f.ran(t, passes.KindFull, passes.ResultOK, t0)
		failed := f.ran(t, passes.KindFull, passes.ResultFailed, t0.Add(24*time.Hour))
		l := f.latest(t)
		if l.FullRun != failed || !l.Full.Equal(t0.Add(24*time.Hour)) {
			t.Errorf("full = %d at %v, want the failed one %d", l.FullRun, l.Full, failed)
		}
		if l.CompletedFullRun != ok || !l.CompletedFull.Equal(t0) {
			t.Errorf("completed full = %d at %v, want the ok one %d", l.CompletedFullRun, l.CompletedFull, ok)
		}
	})

	t.Run("a quick check moves the finished time and not the full check's", func(t *testing.T) {
		f := openRuns(t)
		full := f.ran(t, passes.KindFull, passes.ResultOK, t0)
		quick := f.ran(t, passes.KindQuick, passes.ResultFailed, t0.Add(15*time.Minute))
		l := f.latest(t)
		if l.FinishedRun != quick || !l.Finished.Equal(t0.Add(15*time.Minute)) || l.FullRun != full {
			t.Errorf("latest = %+v, want finished %d and full %d", l, quick, full)
		}
	})

	t.Run("a skipped pass finished and moves the finished time", func(t *testing.T) {
		f := openRuns(t)
		id := f.ran(t, passes.KindQuick, passes.ResultSkipped, t0)
		if l := f.latest(t); l.FinishedRun != id {
			t.Errorf("latest = %+v, want finished %d", l, id)
		}
	})

	t.Run("a run that never started moves nothing, whatever its result", func(t *testing.T) {
		f := openRuns(t)
		full := f.ran(t, passes.KindFull, passes.ResultOK, t0)
		f.never(t, passes.KindQuick, t0, &passes.Finish{At: t0.Add(time.Minute), Result: passes.ResultSkipped, Reasons: []string{"covered"}})
		want := passes.Latest{Finished: t0, FinishedRun: full, Full: t0, FullRun: full, CompletedFull: t0, CompletedFullRun: full}
		if l := f.latest(t); l != want {
			t.Errorf("latest = %+v, want %+v", l, want)
		}
	})

	t.Run("a cancelled or interrupted pass moves nothing", func(t *testing.T) {
		f := openRuns(t)
		full := f.ran(t, passes.KindFull, passes.ResultOK, t0)
		f.ran(t, passes.KindFull, passes.ResultCancelled, t0.Add(time.Hour))
		f.ran(t, passes.KindQuick, passes.ResultInterrupted, t0.Add(2*time.Hour))
		want := passes.Latest{Finished: t0, FinishedRun: full, Full: t0, FullRun: full, CompletedFull: t0, CompletedFullRun: full}
		if l := f.latest(t); l != want {
			t.Errorf("latest = %+v, want %+v", l, want)
		}
	})

	t.Run("the finish returns the latest it wrote", func(t *testing.T) {
		f := openRuns(t)
		f.ran(t, passes.KindFull, passes.ResultOK, t0)
		id := f.open(t, passes.KindQuick, t0.Add(time.Minute), t0.Add(time.Minute))
		got := f.finish(t, id, &passes.Finish{At: t0.Add(2 * time.Minute), Result: passes.ResultOK})
		if want := f.latest(t); got != want {
			t.Errorf("Finish returned %+v, the store holds %+v", got, want)
		}
	})
}

func TestCloseInterrupted(t *testing.T) {
	f := openRuns(t)
	done := f.ran(t, passes.KindFull, passes.ResultOK, t0)
	quick := f.open(t, passes.KindQuick, t0.Add(time.Minute), t0.Add(time.Minute))
	full := f.open(t, passes.KindFull, t0.Add(2*time.Minute), t0.Add(3*time.Minute))
	before := f.latest(t)
	head := f.head(t)
	lines := capture.Default(t)

	if err := f.st.Start(t.Context(), store.RestoreSteps{}, f.runs.CloseInterrupted); err != nil {
		t.Fatalf("Start: %v", err)
	}

	t.Run("each closed run logs one pass finished line with outcome interrupted", func(t *testing.T) {
		if got := lines.AttrValuesExact("pass finished", "outcome"); !slices.Equal(got, []string{"interrupted", "interrupted"}) {
			t.Errorf("pass finished outcomes = %q, want one interrupted per open run", got)
		}
	})

	t.Run("each closed run's line names that run as run_id", func(t *testing.T) {
		want := []string{strconv.FormatUint(quick, 10), strconv.FormatUint(full, 10)}
		if got := lines.AttrValuesExact("pass finished", "run_id"); !slices.Equal(got, want) {
			t.Errorf("pass finished run_id = %q, want %q", got, want)
		}
		if got := lines.AttrValuesExact("pass finished", "run"); len(got) != 0 {
			t.Errorf("pass finished run = %q, want none", got)
		}
	})

	t.Run("every open run is finished interrupted at its start row's phase", func(t *testing.T) {
		for _, id := range []uint64{quick, full} {
			rec := f.record(t, id)
			if rec.Result != passes.ResultInterrupted || rec.At.IsZero() || rec.Phase != passes.PhaseStarted {
				t.Errorf("run %d = %+v, want interrupted at phase %s", id, rec, passes.PhaseStarted)
			}
			if rec.Seq != head+1 {
				t.Errorf("run %d seq = %d, want the start transaction's %d", id, rec.Seq, head+1)
			}
		}
	})

	t.Run("a finished run is left as it was", func(t *testing.T) {
		if rec := f.record(t, done); rec.Result != passes.ResultOK || !rec.At.Equal(t0) {
			t.Errorf("run %d = %+v, want its ok finish", done, rec)
		}
	})

	t.Run("runs_latest does not move", func(t *testing.T) {
		if l := f.latest(t); l != before {
			t.Errorf("latest = %+v, want %+v", l, before)
		}
	})

	t.Run("a second start closes nothing", func(t *testing.T) {
		h := f.head(t)
		if err := f.st.Start(t.Context(), store.RestoreSteps{}, f.runs.CloseInterrupted); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if got := f.head(t); got != h {
			t.Errorf("head = %d, want %d", got, h)
		}
	})
}

func TestPruneRuns(t *testing.T) {
	now := t0.Add(200 * 24 * time.Hour)
	prune := func(t *testing.T, f *runsFixture) bool {
		t.Helper()
		var more bool
		f.write(t, func(tx *store.Tx) error {
			var err error
			more, err = f.runs.Prune(tx, now)
			return err
		})
		return more
	}

	t.Run("a run finished exactly 90 days ago is kept, an older one pruned, an open one never", func(t *testing.T) {
		f := openRuns(t)
		kept := f.ran(t, passes.KindQuick, passes.ResultOK, now.Add(-passes.RunsKept))
		old := f.ran(t, passes.KindQuick, passes.ResultOK, now.Add(-passes.RunsKept-time.Millisecond))
		open := f.open(t, passes.KindQuick, t0, t0)
		if more := prune(t, f); more {
			t.Error("more = true, want false")
		}
		if !f.found(t, kept) || f.found(t, old) || !f.found(t, open) {
			t.Errorf("kept %v, old %v, open %v; want true, false, true", f.found(t, kept), f.found(t, old), f.found(t, open))
		}
	})

	t.Run("one call deletes at most 1,000 runs and says more remain", func(t *testing.T) {
		f := openRuns(t)
		var ids []uint64
		f.write(t, func(tx *store.Tx) error {
			for i := range 1001 {
				id := uint64(i + 1)
				rec := passes.Record{
					ID: id, Kind: passes.KindQuick, Trigger: passes.SourceTimer, Queued: t0, Started: t0,
					At: t0.Add(time.Duration(i) * time.Second), Result: passes.ResultOK,
				}
				if _, err := f.runs.Finish(tx, &rec); err != nil {
					return err
				}
				ids = append(ids, id)
			}
			return nil
		})
		if more := prune(t, f); !more {
			t.Error("first call more = false, want true")
		}
		left := 0
		for _, id := range ids {
			if f.found(t, id) {
				left++
			}
		}
		if left != 1 {
			t.Errorf("%d runs left after one call, want 1", left)
		}
		if !f.found(t, ids[len(ids)-1]) {
			t.Error("the newest run was pruned before the older ones")
		}
		if more := prune(t, f); more {
			t.Error("second call more = true, want false")
		}
		if f.found(t, ids[len(ids)-1]) {
			t.Error("the last expired run survived the second call")
		}
	})
}
