package activity_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/activity"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
)

var t0 = time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)

type fixture struct {
	t     *testing.T
	st    *store.Store
	runs  *passes.Tables
	grabs *grablog.Log
	log   *activity.Log
	names map[uint64]string
	// downloads is what sonarr last said.
	downloads []grablog.Download
	now       time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	same := func(s string) string { return s }
	f := &fixture{t: t, st: storetest.Open(t), names: map[uint64]string{}, now: t0}
	now := func() time.Time { return f.now }
	f.runs, f.grabs = passes.New(now, same), grablog.New(same, now)
	f.log = activity.New(f.runs, f.grabs)
	return f
}

// finish stores a full check named name that finished at at and removed
// removed copies.
func (f *fixture) finish(name string, at time.Time, removed int) {
	f.t.Helper()
	id := uint64(len(f.names) + 1)
	f.names[id] = name
	storetest.Write(f.t, f.st, func(tx *store.Tx) error {
		_, err := f.runs.Finish(tx, &passes.Record{
			ID: id, Kind: passes.KindFull, Trigger: passes.SourceTimer, Queued: t0, Started: t0,
			At: at, Result: passes.ResultOK, Counts: passes.Counts{Removed: removed},
		})
		return err
	})
}

// grab has sonarr say that title was grabbed at at for AniList entry entry.
func (f *fixture) grab(title string, at time.Time, entry int) {
	f.downloads = append(slices.Clone(f.downloads), grablog.Download{
		At: at, GrabbedAt: at, State: grablog.Imported, Title: title, DownloadID: title, RecordID: len(f.downloads) + 11,
		Copy: view.Key{Arr: "sonarr", AniListID: entry},
	})
	f.grabs.Heard("sonarr", f.downloads)
}

// history is four runs and four grabs, two of them at one time, one at a
// run's, and one an attempt of the web UI. A check still runs, and sonarr
// still lists a download older than a week.
func history(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	f.finish("A", t0, 0)
	f.finish("B", t0.Add(2*time.Hour), 0)
	f.finish("C", t0.Add(3*time.Hour), 2)
	f.finish("D", t0.Add(5*time.Hour), 3)
	f.grab("x", t0.Add(2*time.Hour), 1)
	f.grab("y", t0.Add(4*time.Hour), 1)
	f.grab("z", t0.Add(4*time.Hour), 2)
	f.grab("old", time.Time{}, 1)
	f.now = t0.Add(time.Hour)
	storetest.Write(t, f.st, func(tx *store.Tx) error {
		if err := f.runs.Begin(tx, &passes.Record{ID: 99, Kind: passes.KindQuick, Queued: t0, Started: t0}); err != nil {
			return err
		}
		_, err := f.grabs.Request(tx, &grablog.Attempt{Copy: view.Key{Arr: "radarr", AniListID: 1}, GUID: "w", Title: "w"})
		return err
	})
	return f
}

var newestFirst = []string{"run D", "grab z", "grab y", "run C", "grab x", "run B", "grab w", "run A"}

func (f *fixture) read(q activity.Query) (p activity.Page) {
	f.t.Helper()
	storetest.Read(f.t, f.st, func(r *store.ReadTx) (err error) { p, err = f.log.Read(r, &q); return err })
	return p
}

func (f *fixture) labels(p *activity.Page) []string {
	var out []string
	for _, r := range p.Rows {
		switch {
		case r.Run != nil && r.Grab == nil:
			out = append(out, "run "+f.names[r.Run.ID])
		case r.Grab != nil && r.Run == nil:
			out = append(out, "grab "+r.Grab.Title)
		default:
			out = append(out, fmt.Sprintf("malformed row %+v", r))
		}
	}
	return out
}

func TestRead(t *testing.T) {
	f := history(t)
	grab, pass := []activity.Kind{activity.KindGrab}, []activity.Kind{activity.KindPass}
	since := func(d time.Duration) *time.Time { return new(t0.Add(d)) }
	for name, tc := range map[string]struct {
		totals *activity.Totals
		want   []string
		q      activity.Query
	}{
		"both sources newest first, a grab above a run at one time": {want: newestFirst},
		"kind grab":              {q: activity.Query{Kinds: grab}, want: []string{"grab z", "grab y", "grab x", "grab w"}},
		"kind pass":              {q: activity.Query{Kinds: pass}, want: []string{"run D", "run C", "run B", "run A"}},
		"both kinds":             {q: activity.Query{Kinds: slices.Concat(grab, pass)}, want: newestFirst},
		"an entry's grabs":       {q: activity.Query{Entry: 1}, want: []string{"grab y", "grab x", "grab w"}},
		"no run is an entry's":   {q: activity.Query{Entry: 1, Kinds: pass}},
		"an entry with no grabs": {q: activity.Query{Entry: 154587}},
		"since a time, whose own rows are not after it": {
			q: activity.Query{Since: since(2 * time.Hour)}, want: newestFirst[:4], totals: &activity.Totals{Grabs: 2, CopiesRemoved: 5},
		},
		"since a time, only the passes": {
			q: activity.Query{Since: since(time.Hour), Kinds: pass}, want: []string{"run D", "run C", "run B"}, totals: &activity.Totals{Grabs: 3, CopiesRemoved: 5},
		},
		"since a time, one entry": {
			q: activity.Query{Since: since(3 * time.Hour), Entry: 2}, want: []string{"grab z"}, totals: &activity.Totals{Grabs: 2, CopiesRemoved: 3},
		},
		"since the newest row": {q: activity.Query{Since: since(5 * time.Hour)}, totals: &activity.Totals{}},
	} {
		for limit := 1; limit <= len(newestFirst)+1; limit++ {
			t.Run(fmt.Sprintf("%s, %d to a page", name, limit), func(t *testing.T) {
				q := tc.q
				q.Limit = limit
				f.wantPages(t, q, tc.want, tc.totals)
			})
		}
	}
}

// wantPages reads q page by page to its end and back again, and checks that
// the pages hold exactly want, each at its offset and with totals.
func (f *fixture) wantPages(t *testing.T, q activity.Query, want []string, totals *activity.Totals) {
	t.Helper()
	var got []string
	var pages []activity.Page
	for range len(want) + 1 {
		p := f.read(q)
		if len(p.Rows) > q.Limit || p.Offset != len(got) || p.Total != len(want) {
			t.Errorf("page %d holds %d rows at offset %d of %d, want at most %d at %d of %d", len(pages), len(p.Rows), p.Offset, p.Total, q.Limit, len(got), len(want))
		}
		if (p.Totals == nil) != (totals == nil) || totals != nil && *p.Totals != *totals {
			t.Errorf("page %d's totals = %+v, want %+v", len(pages), p.Totals, totals)
		}
		if (p.Prev() == nil) != (len(got) == 0) {
			t.Errorf("page %d at offset %d has the previous place %v", len(pages), p.Offset, p.Prev())
		}
		got, pages = append(got, f.labels(&p)...), append(pages, p)
		if q.At = p.Next(); q.At == nil {
			break
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("rows = %q, want %q", got, want)
	}
	q.Backward = true
	for i := len(pages) - 1; i > 0; i-- {
		q.At = pages[i].Prev()
		back := f.read(q)
		if before := pages[i-1]; !slices.Equal(f.labels(&back), f.labels(&before)) || back.Offset != before.Offset || back.Total != before.Total {
			t.Errorf("the page before page %d = %q at %d, want %q at %d", i, f.labels(&back), back.Offset, f.labels(&before), before.Offset)
		}
	}
}

func TestReadBackwardNearTheHead(t *testing.T) {
	f := history(t)
	first := f.read(activity.Query{Limit: 4})
	third := first.Rows[2].Place()
	back := f.read(activity.Query{Limit: 4, At: &third, Backward: true})
	if got := f.labels(&back); !slices.Equal(got, newestFirst[:4]) || back.Offset != 0 || back.Prev() != nil {
		t.Errorf("rows = %q at offset %d, prev %v; want the head page %q", got, back.Offset, back.Prev(), newestFirst[:4])
	}
}

// Rows that arrive between two page reads shift no page, and a place whose
// own row is gone still splits the rest.
func TestReadWhileTheLogMoves(t *testing.T) {
	f := history(t)
	first := f.read(activity.Query{Limit: 3})
	next := first.Next()
	f.finish("E", t0.Add(6*time.Hour), 0)
	f.grab("new", t0.Add(7*time.Hour), 1)
	f.downloads = slices.DeleteFunc(slices.Clone(f.downloads), func(d grablog.Download) bool { return d.Title == "y" })
	f.grabs.Heard("sonarr", f.downloads)
	rest := f.read(activity.Query{Limit: 50, At: next})
	if got := f.labels(&rest); !slices.Equal(got, newestFirst[3:]) || rest.Offset != 4 || rest.Total != 9 {
		t.Errorf("the rest = %q at %d of %d, want %q at 4 of 9", got, rest.Offset, rest.Total, newestFirst[3:])
	}
	above := f.read(activity.Query{Limit: 3, At: next, Backward: true})
	if got, want := f.labels(&above), []string{"run E", "run D", "grab z"}; !slices.Equal(got, want) || above.Offset != 1 {
		t.Errorf("the page above = %q at %d, want %q at 1", got, above.Offset, want)
	}
}

func TestCursor(t *testing.T) {
	f := history(t)
	page := f.read(activity.Query{Limit: 50})
	ms := func(d time.Duration) int64 { return t0.Add(d).UnixMilli() }
	want := []string{
		fmt.Sprintf("%d.run.4", ms(5*time.Hour)), fmt.Sprintf("%d.grab.sonarr-13", ms(4*time.Hour)), fmt.Sprintf("%d.grab.sonarr-12", ms(4*time.Hour)),
		fmt.Sprintf("%d.run.3", ms(3*time.Hour)), fmt.Sprintf("%d.grab.sonarr-11", ms(2*time.Hour)), fmt.Sprintf("%d.run.2", ms(2*time.Hour)),
		fmt.Sprintf("%d.grab.attempt-1", ms(time.Hour)), fmt.Sprintf("%d.run.1", ms(0)),
	}
	for i := range page.Rows {
		place := page.Rows[i].Place()
		if got := place.String(); got != want[i] {
			t.Errorf("row %d's cursor = %q, want %q", i, got, want[i])
		}
		back, err := activity.ParseCursor(want[i])
		if err != nil || !back.At.Equal(place.At) || back.Run != place.Run || back.Grab != place.Grab {
			t.Errorf("ParseCursor(%q) = %+v, %v; want %+v", want[i], back, err, place)
		}
	}
	for _, bad := range []string{"", "1", "1.run", "1.run.", "1.run.0", "1.run.-1", "1.run.x", "x.run.1", ".run.1", "1.problem.1", "1..1", "99999999999999999999.run.1"} {
		if c, err := activity.ParseCursor(bad); err == nil {
			t.Errorf("ParseCursor(%q) = %+v, want it refused", bad, c)
		}
	}
	if c, err := activity.ParseCursor("5.grab.sonarr-a.b"); err != nil || c.Grab != "sonarr-a.b" {
		t.Errorf("a grab's id with a point in it = %+v, %v", c, err)
	}
}

// FuzzParseCursor: what a client may send is refused or names a place that
// reads back as itself.
func FuzzParseCursor(f *testing.F) {
	for _, s := range []string{"1762516800000.run.4", "1762516800000.grab.sonarr-13", "-1.run.1", "9223372036854775807.grab.", "1.run.18446744073709551615", "1.run"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		c, err := activity.ParseCursor(s)
		if err != nil {
			return
		}
		again, err := activity.ParseCursor(c.String())
		if err != nil || again != c {
			t.Errorf("ParseCursor(%q) = %+v, read back as %+v, %v", s, c, again, err)
		}
	})
}
