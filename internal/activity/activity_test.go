package activity_test

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/activity"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
)

var opTest = store.Op{Name: "test.activity", Kind: store.KindPublish}

var t0 = time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)

type fixture struct {
	st    *store.Store
	runs  *passes.Tables
	h     *healthstate.Tables
	g     *grablog.Tables
	log   *activity.Log
	names map[uint64]string
	// folds are the first-read summaries the log reads.
	folds []activity.Backfill
}

func openStore(t *testing.T) *fixture {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	runs, err := passes.Declare(s, time.Now, func(s string) string { return s })
	if err != nil {
		t.Fatal(err)
	}
	h, err := healthstate.Declare(s, func(*bolttable.ReadTx) (bool, error) { return false, nil }, func(s string) string { return s })
	if err != nil {
		t.Fatal(err)
	}
	g, err := grablog.Declare(s, time.Now, func(s string) string { return s })
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "seadex-scout.db"), s, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{st: st, runs: runs, h: h, g: g, names: map[uint64]string{}}
	f.log = activity.New(runs, h, g, func(*bolttable.ReadTx) ([]activity.Backfill, error) { return f.folds, nil })
	return f
}

func (f *fixture) write(t *testing.T, fn func(tx *store.Tx) error) {
	t.Helper()
	if err := f.st.Write(t.Context(), opTest, fn); err != nil {
		t.Fatal(err)
	}
}

// finish writes a finished full check named name that removed removed
// copies.
func (f *fixture) finish(tx *store.Tx, name string, removed int) error {
	rec := passes.Record{
		Queued: t0, Started: t0, Kind: passes.KindFull, Trigger: passes.SourceTimer, Phase: passes.PhaseStarted,
		ID: uint64(len(f.names) + 1),
	}
	if err := f.runs.Begin(tx, &rec); err != nil {
		return err
	}
	f.names[rec.ID] = name
	rec.Finish = passes.Finish{At: t0, Result: passes.ResultOK, Counts: passes.Counts{Removed: removed}}
	_, err := f.runs.Finish(tx, &rec)
	return err
}

// walk observes arr's full check walk: failed opens its problem episode,
// and a complete walk ends it.
func (f *fixture) walk(tx *store.Tx, arr string, failed bool) error {
	facts := healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkComplete}
	var fail *arrwalk.ArrFailure
	if failed {
		facts.Walk = healthstate.WalkFailed
		fail = &arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable}
	}
	_, err := f.h.ObserveArr(tx, arr, facts, fail, t0)
	return err
}

// history commits six transactions, seq 1 to 6:
//
//	1 run A; 2 sonarr's episode opens; 3 run B and radarr's episode opens;
//	4 run C removing 2; 5 sonarr's episode ends; 6 run D removing 3.
func (f *fixture) history(t *testing.T) {
	t.Helper()
	f.write(t, func(tx *store.Tx) error { return f.finish(tx, "A", 0) })
	f.write(t, func(tx *store.Tx) error { return f.walk(tx, "sonarr", true) })
	f.write(t, func(tx *store.Tx) error {
		if err := f.finish(tx, "B", 0); err != nil {
			return err
		}
		return f.walk(tx, "radarr", true)
	})
	f.write(t, func(tx *store.Tx) error { return f.finish(tx, "C", 2) })
	f.write(t, func(tx *store.Tx) error { return f.walk(tx, "sonarr", false) })
	f.write(t, func(tx *store.Tx) error { return f.finish(tx, "D", 3) })
}

func (f *fixture) read(t *testing.T, q activity.Query) (activity.Page, error) {
	t.Helper()
	var p activity.Page
	err := f.st.View(t.Context(), func(r *bolttable.ReadTx) (err error) { p, err = f.log.Read(r, &q); return err })
	return p, err
}

// label names a row "<seq> run A" or "<seq> problem sonarr".
func (f *fixture) label(r *activity.Row) string {
	switch {
	case r.Source == activity.SourceRun && r.Run != nil && r.Run.ID == r.ID:
		return fmt.Sprintf("%d run %s", r.Seq, f.names[r.ID])
	case r.Source == activity.SourceProblem && r.Problem != nil && r.Problem.ID == r.ID:
		state := "open"
		if !r.Problem.Ended.IsZero() {
			state = "ended"
		}
		return fmt.Sprintf("%d problem %s %s", r.Seq, r.Problem.Arr, state)
	case r.Source == activity.SourceGrab && r.Backfill != nil && r.Grab == nil && r.Backfill.TopID == r.ID && r.Backfill.Seq == r.Seq:
		return fmt.Sprintf("%d backfill %s %d", r.Seq, r.Backfill.Arr, r.Backfill.Count)
	case r.Source == activity.SourceGrab && r.Grab != nil && r.Backfill == nil && r.Grab.ID == r.ID && r.Grab.Seq == r.Seq:
		return fmt.Sprintf("%d grab %s", r.Seq, r.Grab.Title)
	}
	return fmt.Sprintf("malformed row %+v", *r)
}

func (f *fixture) labels(p *activity.Page) []string {
	out := make([]string, 0, len(p.Rows))
	for i := range p.Rows {
		out = append(out, f.label(&p.Rows[i]))
	}
	return out
}

var newestFirst = []string{
	"6 run D", "5 problem sonarr ended", "4 run C", "3 problem radarr open", "3 run B", "1 run A",
}

func TestRead(t *testing.T) {
	f := openStore(t)
	f.history(t)

	t.Run("the head page merges both sources newest first, a problem above a run in one seq", func(t *testing.T) {
		p, err := f.read(t, activity.Query{Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		if got := f.labels(&p); !slices.Equal(got, newestFirst) {
			t.Errorf("rows = %q, want %q", got, newestFirst)
		}
		if p.Next() != nil || p.Prev() != nil || p.Totals != nil || p.Offset != 0 || p.Total != len(newestFirst) {
			t.Errorf("a whole page answered next %v, prev %v, totals %+v, offset %d of %d; want neither, 0 of %d",
				p.Next(), p.Prev(), p.Totals, p.Offset, p.Total, len(newestFirst))
		}
	})

	t.Run("the cursor is the last row's seq, source and id", func(t *testing.T) {
		p, err := f.read(t, activity.Query{Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Rows) != 1 {
			t.Fatalf("a limit 1 page holds %d rows", len(p.Rows))
		}
		if want := (activity.Cursor{Seq: 6, Source: activity.SourceRun, ID: p.Rows[0].ID}); p.Next() == nil || *p.Next() != want {
			t.Errorf("next = %v, want %+v", p.Next(), want)
		}
	})

	for limit := 1; limit <= len(newestFirst); limit++ {
		t.Run(fmt.Sprintf("pages of %d neither repeat nor skip a row, forward or back", limit), func(t *testing.T) {
			var got []string
			var pages []activity.Page
			q := activity.Query{Limit: limit}
			for range len(newestFirst) + 1 {
				p, err := f.read(t, q)
				if err != nil {
					t.Fatal(err)
				}
				if len(p.Rows) > limit {
					t.Fatalf("a limit %d page holds %d rows", limit, len(p.Rows))
				}
				if p.Offset != len(got) || p.Total != len(newestFirst) {
					t.Errorf("page %d is at offset %d of %d, want %d of %d", len(pages), p.Offset, p.Total, len(got), len(newestFirst))
				}
				got = append(got, f.labels(&p)...)
				pages = append(pages, p)
				if p.Next() == nil {
					break
				}
				q.At = p.Next()
			}
			if !slices.Equal(got, newestFirst) {
				t.Errorf("paged rows = %q, want %q", got, newestFirst)
			}
			for i := len(pages) - 1; i > 0; i-- {
				back, err := f.read(t, activity.Query{Limit: limit, At: pages[i].Prev(), Backward: true})
				if err != nil {
					t.Fatal(err)
				}
				if want := pages[i-1]; !slices.Equal(f.labels(&back), f.labels(&want)) || back.Offset != want.Offset {
					t.Errorf("the page before page %d = %q at %d, want %q at %d", i, f.labels(&back), back.Offset, f.labels(&want), want.Offset)
				}
			}
		})
	}

	t.Run("the page above a place with fewer rows above it than the limit is the head page", func(t *testing.T) {
		head, err := f.read(t, activity.Query{Limit: 4})
		if err != nil {
			t.Fatal(err)
		}
		third := &head.Rows[2]
		at := &activity.Cursor{Seq: third.Seq, Source: third.Source, ID: third.ID}
		back, err := f.read(t, activity.Query{Limit: 4, At: at, Backward: true})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := f.labels(&back), newestFirst[:4]; !slices.Equal(got, want) || back.Offset != 0 || back.Prev() != nil {
			t.Errorf("rows = %q at offset %d, prev %v; want %q at 0 with no prev", got, back.Offset, back.Prev(), want)
		}
	})

	t.Run("a kind filter keeps that source", func(t *testing.T) {
		p, err := f.read(t, activity.Query{Kinds: []activity.Kind{activity.KindProblem}, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := f.labels(&p), []string{"5 problem sonarr ended", "3 problem radarr open"}; !slices.Equal(got, want) {
			t.Errorf("rows = %q, want %q", got, want)
		}
	})

	t.Run("an entry filter keeps no run or problem", func(t *testing.T) {
		p, err := f.read(t, activity.Query{Entry: 154587, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Rows) != 0 {
			t.Errorf("rows = %q, want none", f.labels(&p))
		}
	})

	marks := []struct {
		want   []string
		totals activity.Totals
		mark   uint64
	}{
		{mark: 3, want: newestFirst[:3], totals: activity.Totals{ProblemsEnded: 1, CopiesRemoved: 5}},
		{mark: 2, want: newestFirst[:5], totals: activity.Totals{ProblemsOpen: 1, ProblemsEnded: 1, CopiesRemoved: 5}},
		{mark: 6, totals: activity.Totals{}},
	}
	for _, tc := range marks {
		t.Run(fmt.Sprintf("since the mark at %d keeps the rows above it and totals them", tc.mark), func(t *testing.T) {
			p, err := f.read(t, activity.Query{SinceMark: true, Mark: tc.mark, Limit: 50})
			if err != nil {
				t.Fatal(err)
			}
			if got := f.labels(&p); !slices.Equal(got, tc.want) {
				t.Errorf("rows = %q, want %q", got, tc.want)
			}
			if p.Totals == nil || *p.Totals != tc.totals {
				t.Errorf("totals = %+v, want %+v", p.Totals, tc.totals)
			}
		})
	}

	t.Run("the totals count past the page", func(t *testing.T) {
		p, err := f.read(t, activity.Query{SinceMark: true, Mark: 2, Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		if want := (activity.Totals{ProblemsOpen: 1, ProblemsEnded: 1, CopiesRemoved: 5}); p.Totals == nil || *p.Totals != want {
			t.Errorf("totals = %+v, want %+v", p.Totals, want)
		}
	})
}
