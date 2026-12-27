package activity_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/activity"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// grab writes a grab record of Sonarr's copy of alID through the arr's
// history, its title, guid and download id all named after title; firstRead
// makes it a first read's baseline record.
func (f *fixture) grab(tx *store.Tx, title string, alID int, firstRead bool) error {
	_, err := f.g.Apply(tx, grablog.HistoryGrab{
		Date: t0, TickStart: t0, Arr: "sonarr", Copy: view.Key{Arr: "sonarr", AniListID: alID},
		GUID: "guid-" + title, DownloadID: "dl-" + title, Title: title, Release: "release-" + title,
		FirstRead: firstRead,
	})
	return err
}

// pages reads q page by page to the end and returns every row's label.
func (f *fixture) pages(t *testing.T, q activity.Query) []string {
	t.Helper()
	var got []string
	for range 20 {
		p, err := f.read(t, q)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Rows) > q.Limit {
			t.Fatalf("a limit %d page holds %d rows", q.Limit, len(p.Rows))
		}
		got = append(got, f.labels(&p)...)
		if p.Next() == nil {
			return got
		}
		q.At = p.Next()
	}
	t.Fatalf("no last page after 20 reads: %q", got)
	return nil
}

func TestReadGrabsAcrossAPageEdge(t *testing.T) {
	f := openStore(t)
	f.write(t, func(tx *store.Tx) error {
		for _, title := range []string{"a", "b", "c"} {
			if err := f.grab(tx, title, 1, false); err != nil {
				return err
			}
		}
		return f.walk(tx, "sonarr", true)
	})
	oneSeq := []string{"1 grab c", "1 grab b", "1 grab a", "1 problem sonarr open"}

	t.Run("one transaction's rows come once each over pages of two, grabs above the problem", func(t *testing.T) {
		if got := f.pages(t, activity.Query{Limit: 2}); !slices.Equal(got, oneSeq) {
			t.Errorf("paged rows = %q, want %q", got, oneSeq)
		}
	})

	t.Run("a commit between two page reads shifts no page", func(t *testing.T) {
		first, err := f.read(t, activity.Query{Limit: 2})
		if err != nil {
			t.Fatal(err)
		}
		f.write(t, func(tx *store.Tx) error {
			if err := f.grab(tx, "d", 1, false); err != nil {
				return err
			}
			return f.finish(tx, "E", 0)
		})
		rest := f.pages(t, activity.Query{Limit: 2, At: first.Next()})
		if got := append(f.labels(&first), rest...); !slices.Equal(got, oneSeq) {
			t.Errorf("rows across the commit = %q, want %q", got, oneSeq)
		}
		head := append([]string{"2 grab d", "2 run E"}, oneSeq...)
		if got := f.pages(t, activity.Query{Limit: 2}); !slices.Equal(got, head) {
			t.Errorf("rows read again from the head = %q, want %q", got, head)
		}
	})

	kinds := []struct {
		want  []string
		kinds []activity.Kind
	}{
		{kinds: []activity.Kind{activity.KindGrab}, want: []string{"2 grab d", "1 grab c", "1 grab b", "1 grab a"}},
		{kinds: []activity.Kind{activity.KindPass}, want: []string{"2 run E"}},
		{kinds: []activity.Kind{activity.KindProblem}, want: []string{"1 problem sonarr open"}},
		{kinds: []activity.Kind{activity.KindGrab, activity.KindPass}, want: []string{"2 grab d", "2 run E", "1 grab c", "1 grab b", "1 grab a"}},
	}
	for _, tc := range kinds {
		t.Run(fmt.Sprintf("kind %v keeps those kinds", tc.kinds), func(t *testing.T) {
			if got := f.pages(t, activity.Query{Kinds: tc.kinds, Limit: 2}); !slices.Equal(got, tc.want) {
				t.Errorf("rows = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReadGrabsOfAnEntry(t *testing.T) {
	f := openStore(t)
	f.write(t, func(tx *store.Tx) error {
		if err := f.grab(tx, "a", 1, false); err != nil {
			return err
		}
		if err := f.grab(tx, "b", 2, false); err != nil {
			return err
		}
		return f.finish(tx, "A", 0)
	})
	f.write(t, func(tx *store.Tx) error { return f.grab(tx, "c", 1, false) })

	t.Run("entry keeps that entry's grab records", func(t *testing.T) {
		if got, want := f.pages(t, activity.Query{Entry: 1, Limit: 1}), []string{"2 grab c", "1 grab a"}; !slices.Equal(got, want) {
			t.Errorf("rows = %q, want %q", got, want)
		}
	})
	t.Run("entry with kind pass keeps nothing", func(t *testing.T) {
		if got := f.pages(t, activity.Query{Entry: 1, Kinds: []activity.Kind{activity.KindPass}, Limit: 50}); len(got) != 0 {
			t.Errorf("rows = %q, want none", got)
		}
	})
}

// A first read's baseline record is a row only under entry= without
// since=mark, and since=mark never counts one.
func TestReadSkipsBaselineGrabs(t *testing.T) {
	f := openStore(t)
	f.write(t, func(tx *store.Tx) error { return f.finish(tx, "A", 0) })
	f.write(t, func(tx *store.Tx) error {
		for _, title := range []string{"x", "y"} {
			if err := f.grab(tx, title, 1, true); err != nil {
				return err
			}
		}
		return f.grab(tx, "z", 2, false)
	})
	f.write(t, func(tx *store.Tx) error { return f.grab(tx, "w", 1, false) })

	cases := []struct {
		name   string
		want   []string
		totals *activity.Totals
		q      activity.Query
	}{
		{name: "the head lists no baseline record", q: activity.Query{Limit: 50}, want: []string{"3 grab w", "2 grab z", "1 run A"}},
		{name: "pages of one step over them", q: activity.Query{Limit: 1}, want: []string{"3 grab w", "2 grab z", "1 run A"}},
		{name: "entry lists them one by one", q: activity.Query{Entry: 1, Limit: 1}, want: []string{"3 grab w", "2 grab y", "2 grab x"}},
		{
			name: "since the mark neither lists nor counts them", q: activity.Query{SinceMark: true, Mark: 1, Limit: 50},
			want: []string{"3 grab w", "2 grab z"}, totals: &activity.Totals{Grabs: 2},
		},
		{
			name: "since the mark with entry lists none", q: activity.Query{SinceMark: true, Mark: 1, Entry: 1, Limit: 50},
			want: []string{"3 grab w"}, totals: &activity.Totals{Grabs: 2},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := f.pages(t, tc.q); !slices.Equal(got, tc.want) {
				t.Errorf("rows = %q, want %q", got, tc.want)
			}
			if tc.totals == nil {
				return
			}
			p, err := f.read(t, tc.q)
			if err != nil {
				t.Fatal(err)
			}
			if p.Totals == nil || *p.Totals != *tc.totals {
				t.Errorf("totals = %+v, want %+v", p.Totals, *tc.totals)
			}
		})
	}
}
