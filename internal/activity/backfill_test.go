package activity_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/activity"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// firstRead commits, seq 1 to 3: run A; Sonarr's first read, baseline
// records x and y of entry 1 and z of entry 2, the web UI attempt the read
// joined, which is not baseline; and grab w of entry 1. Sonarr's summary
// names x and y, and Radarr's first read found no grab. It returns y's id,
// the summary's top id.
func firstRead(t *testing.T, f *fixture) uint64 {
	t.Helper()
	f.write(t, func(tx *store.Tx) error { return f.finish(tx, "A", 0) })
	var top uint64
	f.write(t, func(tx *store.Tx) error {
		for _, title := range []string{"x", "y"} {
			id, err := f.g.Apply(tx, grablog.HistoryGrab{
				Date: t0, TickStart: t0, Arr: "sonarr", Copy: view.Key{Arr: "sonarr", AniListID: 1},
				GUID: "guid-" + title, DownloadID: "dl-" + title, Title: title, FirstRead: true,
			})
			if err != nil {
				return err
			}
			top = max(top, id)
		}
		return f.grab(tx, "z", 2, false)
	})
	f.write(t, func(tx *store.Tx) error { return f.grab(tx, "w", 1, false) })
	f.folds = []activity.Backfill{
		{Arr: "radarr", At: t0, Count: 0},
		{Arr: "sonarr", At: t0, Oldest: t0.Add(-80 * 24 * time.Hour), Seq: 2, TopID: top, Count: 2},
	}
	return top
}

func TestReadFoldsAFirstRead(t *testing.T) {
	f := openStore(t)
	top := firstRead(t, f)
	head := []string{"3 grab w", "2 grab z", "2 backfill sonarr 2", "1 run A"}

	cases := []struct {
		name   string
		want   []string
		totals *activity.Totals
		q      activity.Query
	}{
		{name: "the head answers the read as one row in the place of its top id", q: activity.Query{Limit: 50}, want: head},
		{name: "pages of one continue below the row and list no baseline record", q: activity.Query{Limit: 1}, want: head},
		{name: "kind grab keeps the row", q: activity.Query{Kinds: []activity.Kind{activity.KindGrab}, Limit: 50}, want: head[:3]},
		{name: "kind pass drops it", q: activity.Query{Kinds: []activity.Kind{activity.KindPass}, Limit: 50}, want: head[3:]},
		{name: "entry lists the entry's backfilled records one by one", q: activity.Query{Entry: 1, Limit: 50}, want: []string{"3 grab w", "2 grab y", "2 grab x"}},
		{
			name: "since a mark below the read answers no row and counts no backfilled record",
			q:    activity.Query{SinceMark: true, Mark: 1, Limit: 50}, want: []string{"3 grab w", "2 grab z"}, totals: &activity.Totals{Grabs: 2},
		},
		{
			name: "since a mark with kind grab answers no row either",
			q:    activity.Query{SinceMark: true, Mark: 1, Kinds: []activity.Kind{activity.KindGrab}, Limit: 50}, want: []string{"3 grab w", "2 grab z"},
			totals: &activity.Totals{Grabs: 2},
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

	t.Run("a page that ends on the row names its place as the cursor", func(t *testing.T) {
		p, err := f.read(t, activity.Query{Limit: 3})
		if err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf("2.grab.%d", top); p.Next() == nil || p.Next().String() != want {
			t.Errorf("next = %v, want %q", p.Next(), want)
		}
	})

	t.Run("the row carries the summary", func(t *testing.T) {
		p, err := f.read(t, activity.Query{Kinds: []activity.Kind{activity.KindGrab}, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(p.Rows, func(r activity.Row) bool { return r.Backfill != nil })
		if i < 0 {
			t.Fatalf("no backfill row in %q", f.labels(&p))
		}
		if got, want := *p.Rows[i].Backfill, f.folds[1]; got != want {
			t.Errorf("backfill = %+v, want %+v", got, want)
		}
	})
}

// A backfilled record that a later write changes is a grab row of its own,
// while the row keeps the summary's count.
func TestReadFoldKeepsItsCountWhenARecordMoves(t *testing.T) {
	f := openStore(t)
	firstRead(t, f)
	f.write(t, func(tx *store.Tx) error {
		_, err := f.g.Apply(tx, grablog.HistoryEnd{Date: t0.Add(time.Hour), Arr: "sonarr", DownloadID: "dl-y", End: grablog.EndFailed})
		return err
	})
	want := []string{"4 grab y", "3 grab w", "2 grab z", "2 backfill sonarr 2", "1 run A"}
	if got := f.pages(t, activity.Query{Limit: 2}); !slices.Equal(got, want) {
		t.Errorf("rows = %q, want %q", got, want)
	}
	if got, want := f.pages(t, activity.Query{SinceMark: true, Mark: 3, Limit: 50}), []string{"4 grab y"}; !slices.Equal(got, want) {
		t.Errorf("rows since the mark = %q, want %q", got, want)
	}
}
