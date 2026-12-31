package passes_test

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// newExecutor builds an executor over a new store of its own.
func newExecutor(t *testing.T, run passes.RunFunc) *passes.Executor {
	t.Helper()
	f := openRuns(t)
	return passes.NewExecutor(run, f.st, f.runs)
}

var opTestPublish = store.Op{Name: "test.publish"}

type runsFixture struct {
	st   *store.Store
	runs *passes.Tables
}

func openRuns(t *testing.T, with ...func(*store.Options)) *runsFixture {
	t.Helper()
	return &runsFixture{st: storetest.Open(t, with...), runs: runsAt(time.Now)}
}

// runsAt are runs whose own stamps are now's.
func runsAt(now func() time.Time) *passes.Tables {
	return passes.New(now, func(s string) string { return s })
}

func (f *runsFixture) write(t *testing.T, fn func(tx *store.Tx) error) {
	t.Helper()
	storetest.Write(t, f.st, fn)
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

func (f *runsFixture) finishRecord(t *testing.T, rec *passes.Record) (l passes.Latest) {
	t.Helper()
	f.write(t, func(tx *store.Tx) (err error) {
		l, err = f.runs.Finish(tx, rec)
		return err
	})
	return l
}

// ran starts and finishes one pass of kind ending res at at.
func (f *runsFixture) ran(t *testing.T, kind passes.Kind, res passes.Result, at time.Time) uint64 {
	t.Helper()
	id := f.open(t, kind, at.Add(-2*time.Minute), at.Add(-time.Minute))
	f.finish(t, id, &passes.Finish{At: at, Result: res})
	return id
}

func (f *runsFixture) run(t *testing.T, id uint64) (rec passes.Record, found bool) {
	t.Helper()
	storetest.Read(t, f.st, func(r *store.ReadTx) (err error) {
		rec, found, err = f.runs.Run(r, id)
		return err
	})
	return rec, found
}

func (f *runsFixture) record(t *testing.T, id uint64) passes.Record {
	t.Helper()
	rec, found := f.run(t, id)
	if !found {
		t.Fatalf("run %d not found", id)
	}
	return rec
}

func (f *runsFixture) found(t *testing.T, id uint64) bool {
	t.Helper()
	_, found := f.run(t, id)
	return found
}

func (f *runsFixture) latest(t *testing.T) (l passes.Latest) {
	t.Helper()
	storetest.Read(t, f.st, func(r *store.ReadTx) (err error) {
		l, err = f.runs.Latest(r)
		return err
	})
	return l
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
		if rec.Phase != passes.PhaseStarted || !rec.At.IsZero() || rec.Result != "" {
			t.Errorf("record = %+v, want phase started, not finished", rec)
		}
	})

	t.Run("a finish writes the phase and step the run reached and closes it", func(t *testing.T) {
		f := openRuns(t)
		id := f.open(t, passes.KindFull, t0, t0.Add(time.Second))
		before := storetest.Rev(t, f.st)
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
		if rev := storetest.Rev(t, f.st); rev != before+1 {
			t.Errorf("revision = %d, want %d: an open page hears of the finish once", rev, before+1)
		}
		if rec.Result != passes.ResultDegraded || !rec.At.Equal(t0.Add(time.Minute)) {
			t.Errorf("record = %+v, want degraded after a minute", rec)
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

	t.Run("a skipped arr's failure keeps the arr's words as the rule gives them", func(t *testing.T) {
		const secret = "sentinel-passkey-6c2e"
		f := openRuns(t)
		f.runs = passes.New(time.Now, func(s string) string { return strings.ReplaceAll(s, secret, "[redacted]") })
		id := f.open(t, passes.KindFull, t0, t0)
		f.finish(t, id, &passes.Finish{At: t0, Result: passes.ResultDegraded, Skipped: []passes.Skip{{Arr: "sonarr", Failure: arrwalk.ArrFailure{
			Code: arrwalk.FailureUnsupported, Reason: "unknown", Detail: "failed: " + secret,
			App: "Sonarr " + secret, Version: "4.0 " + secret, Current: "v3 " + secret,
		}}}})
		if storetest.Count(t, f.st, "runs", "body like '%[redacted]%' and body not like ?", "%"+secret+"%") != 1 {
			t.Error("the row holds the secret, or not the rule's text")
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
		if l := openRuns(t).latest(t); l != (passes.Latest{}) {
			t.Errorf("latest = %+v, want zero", l)
		}
	})

	for name, res := range map[string]passes.Result{
		"a completed full check moves the finished, full and completed full times": passes.ResultOK,
		"a degraded full check is completed":                                       passes.ResultDegraded,
	} {
		t.Run(name, func(t *testing.T) {
			f := openRuns(t)
			id := f.ran(t, passes.KindFull, res, t0)
			want := passes.Latest{Finished: t0, FinishedRun: id, Full: t0, CompletedFull: t0}
			if res == passes.ResultDegraded {
				want.FailedFulls = 1
			}
			if l := f.latest(t); l != want {
				t.Errorf("latest = %+v, want %+v", l, want)
			}
		})
	}

	t.Run("a full check a settings save overtook leaves the next one due", func(t *testing.T) {
		f := openRuns(t)
		f.ran(t, passes.KindFull, passes.ResultOK, t0)
		day := t0.Add(24 * time.Hour)
		skipped := f.ran(t, passes.KindFull, passes.ResultSkipped, day)
		want := passes.Latest{Finished: day, FinishedRun: skipped, Full: t0, CompletedFull: t0}
		if l := f.latest(t); l != want {
			t.Errorf("latest = %+v, want %+v", l, want)
		}
	})

	t.Run("a failed full check counts as finished and not as completed", func(t *testing.T) {
		f := openRuns(t)
		f.ran(t, passes.KindFull, passes.ResultOK, t0)
		day := t0.Add(24 * time.Hour)
		failed := f.ran(t, passes.KindFull, passes.ResultFailed, day)
		want := passes.Latest{Finished: day, FinishedRun: failed, Full: day, CompletedFull: t0, FailedFulls: 1}
		if l := f.latest(t); l != want {
			t.Errorf("latest = %+v, want %+v", l, want)
		}
	})

	t.Run("a known fault asks for no repeat, and one after it counts from there", func(t *testing.T) {
		f := openRuns(t)
		for n, tc := range []struct {
			known bool
			want  int
		}{{false, 1}, {false, 2}, {true, 0}, {true, 0}, {false, 1}, {false, 2}} {
			at := t0.Add(time.Duration(n) * time.Hour)
			id := f.open(t, passes.KindFull, at, at)
			f.finish(t, id, &passes.Finish{At: at.Add(time.Minute), Result: passes.ResultDegraded, Known: tc.known})
			if l := f.latest(t); l.FailedFulls != tc.want {
				t.Errorf("after check %d FailedFulls = %d, want %d", n+1, l.FailedFulls, tc.want)
			}
		}
	})

	// A skipped pass that started did finish: a settings save overtook it.
	for name, res := range map[string]passes.Result{
		"a quick check moves the finished time and not the full check's": passes.ResultFailed,
		"a skipped pass finished and moves the finished time":            passes.ResultSkipped,
	} {
		t.Run(name, func(t *testing.T) {
			f := openRuns(t)
			f.ran(t, passes.KindFull, passes.ResultOK, t0)
			at := t0.Add(15 * time.Minute)
			quick := f.ran(t, passes.KindQuick, res, at)
			want := passes.Latest{Finished: at, FinishedRun: quick, Full: t0, CompletedFull: t0}
			if l := f.latest(t); l != want {
				t.Errorf("latest = %+v, want %+v", l, want)
			}
		})
	}

	t.Run("a run still open, never started, cancelled or interrupted moves nothing", func(t *testing.T) {
		f := openRuns(t)
		full := f.ran(t, passes.KindFull, passes.ResultOK, t0)
		f.finishRecord(t, &passes.Record{
			ID: f.nextID(t), Kind: passes.KindQuick, Trigger: passes.SourceTimer, Queued: t0, Phase: passes.PhaseQueued,
			At: t0.Add(time.Minute), Result: passes.ResultSkipped, Reasons: []string{"covered"},
		})
		f.ran(t, passes.KindFull, passes.ResultCancelled, t0.Add(time.Hour))
		f.ran(t, passes.KindQuick, passes.ResultInterrupted, t0.Add(2*time.Hour))
		f.open(t, passes.KindFull, t0.Add(3*time.Hour), t0.Add(3*time.Hour))
		want := passes.Latest{Finished: t0, FinishedRun: full, Full: t0, CompletedFull: t0}
		if l := f.latest(t); l != want {
			t.Errorf("latest = %+v, want %+v", l, want)
		}
	})

	t.Run("the finish returns the latest it wrote", func(t *testing.T) {
		f := openRuns(t)
		f.ran(t, passes.KindFull, passes.ResultOK, t0)
		id := f.open(t, passes.KindQuick, t0.Add(time.Minute), t0.Add(time.Minute))
		at := t0.Add(2 * time.Minute)
		got := f.finish(t, id, &passes.Finish{At: at, Result: passes.ResultOK})
		if want := (passes.Latest{Finished: at, FinishedRun: id, Full: t0, CompletedFull: t0}); got != want {
			t.Errorf("Finish returned %+v, want %+v", got, want)
		}
	})
}

// TestLastFulls: another kind of pass, one cut short and one that never ran are no
// full checks that ran.
func TestLastFulls(t *testing.T) {
	f := openRuns(t)
	at, ran := t0, []uint64{}
	for _, p := range []struct {
		kind passes.Kind
		res  passes.Result
		full bool
	}{
		{passes.KindFull, passes.ResultOK, true},
		{passes.KindFull, passes.ResultDegraded, true},
		{passes.KindQuick, passes.ResultOK, false},
		{passes.KindFull, passes.ResultInterrupted, false},
		{passes.KindFull, passes.ResultOK, true},
		{passes.KindFull, passes.ResultSkipped, false},
	} {
		at = at.Add(time.Hour)
		if id := f.ran(t, p.kind, p.res, at); p.full {
			ran = append(ran, id)
		}
	}
	storetest.Read(t, f.st, func(r *store.ReadTx) error {
		got, err := f.runs.LastFulls(r)
		if len(got) != 2 || got[0].ID != ran[2] || got[1].ID != ran[1] {
			t.Errorf("the last full checks %+v, want runs %d and %d", got, ran[2], ran[1])
		}
		return err
	})
}

func TestCutShort(t *testing.T) {
	full, quick := passes.KindFull, passes.KindQuick
	cut, ok := passes.ResultInterrupted, passes.ResultOK
	type run struct {
		kind passes.Kind
		res  passes.Result
	}
	for name, tc := range map[string]struct {
		ran []run
		of  int // the run whose begin is answered, from the end, 0 for none
	}{
		"none":                    {nil, 0},
		"one":                     {[]run{{full, cut}}, 0},
		"two":                     {[]run{{full, cut}, {full, cut}}, 2},
		"three":                   {[]run{{full, cut}, {full, cut}, {full, cut}}, 2},
		"quick checks between":    {[]run{{full, cut}, {quick, cut}, {full, cut}, {quick, ok}}, 4},
		"the last one ended":      {[]run{{full, cut}, {full, cut}, {full, ok}}, 0},
		"the one before ended":    {[]run{{full, ok}, {full, cut}}, 0},
		"a person cancelled one":  {[]run{{full, passes.ResultCancelled}, {full, cut}}, 0},
		"only quick were cut off": {[]run{{quick, cut}, {quick, cut}}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := openRuns(t)
			var began []time.Time
			for i, r := range tc.ran {
				id := f.ran(t, r.kind, r.res, t0.Add(time.Duration(i)*time.Hour))
				began = append(began, f.record(t, id).Started)
			}
			var want time.Time
			if tc.of > 0 {
				want = began[len(began)-tc.of]
			}
			storetest.Read(t, f.st, func(r *store.ReadTx) error {
				got, err := f.runs.CutShort(r)
				if !got.Equal(want) {
					t.Errorf("CutShort = %v, want %v", got, want)
				}
				return err
			})
		})
	}
}

// TestRunPlaces: the activity log walks the finished runs from any place, by
// their finish and then their id, whatever order they started in.
func TestRunPlaces(t *testing.T) {
	f := openRuns(t)
	late := f.ran(t, passes.KindFull, passes.ResultOK, t0.Add(2*time.Hour))
	early := f.ran(t, passes.KindQuick, passes.ResultOK, t0)
	twinA := f.open(t, passes.KindQuick, t0, t0)
	twinB := f.open(t, passes.KindQuick, t0, t0)
	f.open(t, passes.KindQuick, t0, t0)
	for _, id := range []uint64{twinA, twinB} {
		f.finish(t, id, &passes.Finish{At: t0.Add(time.Hour), Result: passes.ResultOK, Counts: passes.Counts{Removed: 2}})
	}
	end := passes.Place{At: t0.Add(1000 * time.Hour)}
	for name, tc := range map[string]struct {
		below, above []uint64
		at           passes.Place
		limit        int
	}{
		"above everything":       {at: end, limit: 9, below: []uint64{late, twinB, twinA, early}},
		"a limit":                {at: end, limit: 2, below: []uint64{late, twinB}},
		"below everything":       {at: passes.Place{}, limit: 3, above: []uint64{early, twinA, twinB}},
		"at the lower of a pair": {at: passes.Place{At: t0.Add(time.Hour), ID: twinA}, limit: 9, below: []uint64{early}, above: []uint64{twinB, late}},
		"at the upper of a pair": {at: passes.Place{At: t0.Add(time.Hour), ID: twinB}, limit: 9, below: []uint64{twinA, early}, above: []uint64{late}},
	} {
		t.Run(name, func(t *testing.T) {
			storetest.Read(t, f.st, func(r *store.ReadTx) error {
				for way, w := range map[string]struct {
					read func(*store.ReadTx, passes.Place, int) ([]passes.Record, error)
					want []uint64
				}{"below": {f.runs.Below, tc.below}, "above": {f.runs.Above, tc.above}} {
					recs, err := w.read(r, tc.at, tc.limit)
					if err != nil {
						return err
					}
					var ids []uint64
					for i := range recs {
						ids = append(ids, recs[i].ID)
					}
					if !slices.Equal(ids, w.want) {
						t.Errorf("%s = %v, want %v", way, ids, w.want)
					}
				}
				return nil
			})
		})
	}

	at := passes.Place{At: t0.Add(time.Hour), ID: twinA}
	for name, tc := range map[string]struct {
		since time.Time
		want  passes.Tally
	}{
		"every finished run":        {want: passes.Tally{Total: 4, Above: 2, Below: 1, Removed: 4}},
		"those after a mark's time": {since: t0, want: passes.Tally{Total: 3, Above: 2, Removed: 4}},
		"none after the newest one": {since: t0.Add(2 * time.Hour)},
	} {
		t.Run("tally of "+name, func(t *testing.T) {
			storetest.Read(t, f.st, func(r *store.ReadTx) error {
				got, err := f.runs.Tally(r, tc.since, at)
				if got != tc.want {
					t.Errorf("tally = %+v, want %+v", got, tc.want)
				}
				return err
			})
		})
	}
}

func TestCloseInterrupted(t *testing.T) {
	f := openRuns(t)
	done := f.ran(t, passes.KindFull, passes.ResultOK, t0)
	quick := f.open(t, passes.KindQuick, t0.Add(time.Minute), t0.Add(time.Minute))
	full := f.open(t, passes.KindFull, t0.Add(2*time.Minute), t0.Add(3*time.Minute))
	before := f.latest(t)
	lines := capture.Default(t)

	f.write(t, f.runs.CloseInterrupted)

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
		}
	})

	t.Run("a finished run is left as it was", func(t *testing.T) {
		if rec := f.record(t, done); rec.Result != passes.ResultOK || !rec.At.Equal(t0) {
			t.Errorf("run %d = %+v, want its ok finish", done, rec)
		}
	})

	t.Run("the latest runs do not move", func(t *testing.T) {
		if l := f.latest(t); l != before {
			t.Errorf("latest = %+v, want %+v", l, before)
		}
	})

	t.Run("a second start closes nothing", func(t *testing.T) {
		rev := storetest.Rev(t, f.st)
		f.write(t, f.runs.CloseInterrupted)
		if got := storetest.Rev(t, f.st); got != rev {
			t.Errorf("revision = %d, want %d", got, rev)
		}
	})
}

func TestPruneRuns(t *testing.T) {
	now := t0.Add(200 * 24 * time.Hour)
	prune := func(t *testing.T, f *runsFixture) (more bool) {
		t.Helper()
		f.write(t, func(tx *store.Tx) (err error) {
			more, err = passes.Prune(func(*store.ReadTx) (time.Duration, error) { return 90 * 24 * time.Hour, nil })(tx, now)
			return err
		})
		return more
	}

	t.Run("a run finished exactly 90 days ago is kept, an older one pruned, an open one never", func(t *testing.T) {
		f := openRuns(t)
		kept := f.ran(t, passes.KindQuick, passes.ResultOK, now.Add(-90*24*time.Hour))
		old := f.ran(t, passes.KindQuick, passes.ResultOK, now.Add(-90*24*time.Hour-time.Millisecond))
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
		f.write(t, func(tx *store.Tx) error {
			for i := range 1001 {
				rec := passes.Record{
					ID: uint64(i + 1), Kind: passes.KindQuick, Trigger: passes.SourceTimer, Queued: t0, Started: t0,
					At: t0.Add(time.Duration(i) * time.Second), Result: passes.ResultOK,
				}
				if _, err := f.runs.Finish(tx, &rec); err != nil {
					return err
				}
			}
			return nil
		})
		if more := prune(t, f); !more {
			t.Error("first call more = false, want true")
		}
		if left := storetest.Count(t, f.st, "runs", ""); left != 1 {
			t.Errorf("%d runs left after one call, want 1", left)
		}
		if !f.found(t, 1001) {
			t.Error("the newest run was pruned before the older ones")
		}
		if more := prune(t, f); more {
			t.Error("second call more = true, want false")
		}
		if f.found(t, 1001) {
			t.Error("the last expired run survived the second call")
		}
	})
}
