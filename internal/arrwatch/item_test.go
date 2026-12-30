package arrwatch_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/view"
)

// itemHistory is a's history of item through the watch, by download id.
func (f *fixture) itemHistory(a *arrFake, item int) (map[string]grablog.Download, error) {
	f.t.Helper()
	ds, err := f.watch.ItemHistory(f.t.Context(), []arrwatch.Target{{Name: a.w.arr, Arr: a.client(f.t)}}, a.w.arr, item)
	out := map[string]grablog.Download{}
	for i := range ds {
		out[ds[i].DownloadID] = ds[i]
	}
	return out, err
}

const month = 30 * 24 * time.Hour

func TestItemHistory(t *testing.T) {
	for _, tc := range []struct {
		wire arrWire
		copy view.Key
		item int
		read string
	}{
		{sonarr4Wire, sonarr1, seriesItem, seriesRead},
		{sonarr5Wire, sonarr1, seriesItem, seriesRead},
		{radarrWire, radarr3, movieItem, movieRead},
	} {
		t.Run(tc.wire.app+" "+tc.wire.version, func(t *testing.T) {
			f, a := newFixture(t), newArrFake(t, tc.wire)
			f.putCopy(tc.copy, tc.item, view.Judged{})
			a.set([]download{{id: "SLOW", state: "downloading", episodes: []int{1}, size: 100, left: 25}},
				grabbed(1, t0.Add(-month), "OLD", 1), imported(2, t0.Add(-month+time.Hour), "OLD", 1),
				grabbed(3, t0.Add(-month), "SLOW", 1), grabbed(4, t0.Add(-month), "LOST", 1))
			f.tick(a, 0)
			got, err := f.itemHistory(a, tc.item)
			if err != nil {
				t.Fatal(err)
			}
			for id, want := range map[string]grablog.State{"OLD": grablog.Imported, "SLOW": grablog.Downloading, "LOST": grablog.NotInQueue} {
				if d := got[id]; d.State != want || !d.GrabbedAt.Equal(t0.Add(-month)) || d.Copy != tc.copy {
					t.Errorf("%s = %s, grabbed at %v, of %+v; want %s, a month ago, of %+v", id, d.State, d.GrabbedAt, d.Copy, want, tc.copy)
				}
			}
			if len(got) != 3 || a.reads(tc.read) != 1 {
				t.Errorf("%d downloads from %d reads of %s, want 3 from 1", len(got), a.reads(tc.read), tc.read)
			}
		})
	}
}

// Each of a series' copies gets its own season's downloads, also those no tick
// has seen.
func TestItemHistoryOfSeveralSeasons(t *testing.T) {
	f, a := newFixture(t), newArrFake(t, sonarr4Wire)
	f.putCopy(sonarr1, seriesItem, judged(1))
	f.putCopy(sonarr2, seriesItem, judged(2))
	a.episodes = []view.Episode{{Season: 1, Episode: 1}, {Season: 2, Episode: 1}}
	a.set(nil, grabbed(1, t0.Add(-month), "S1", 1), grabbed(2, t0.Add(-month), "S2", 2))
	f.tick(a, 0)
	got, err := f.itemHistory(a, seriesItem)
	if err != nil || got["S1"].Copy != sonarr1 || got["S2"].Copy != sonarr2 {
		t.Errorf("the downloads = %+v, %v; want S1 of %+v and S2 of %+v", got, err, sonarr1, sonarr2)
	}
}

func TestItemHistoryUnavailable(t *testing.T) {
	t.Run("before the first tick and after a failed one it asks nobody", func(t *testing.T) {
		f, a := newFixture(t), newArrFake(t, sonarr4Wire)
		if _, err := f.itemHistory(a, seriesItem); !errors.Is(err, arrwatch.ErrUnheard) {
			t.Errorf("before a tick = %v, want ErrUnheard", err)
		}
		f.tick(a, 0)
		a.fail(queueRead, readFailure{status: http.StatusInternalServerError})
		f.tick(a, 1)
		if _, err := f.itemHistory(a, seriesItem); !errors.Is(err, arrwatch.ErrUnheard) {
			t.Errorf("after a failed tick = %v, want ErrUnheard", err)
		}
		if n := a.reads(seriesRead); n != 0 {
			t.Errorf("the history was asked %d times, want none", n)
		}
	})
	t.Run("an arr that is turned off", func(t *testing.T) {
		f, a := newFixture(t), newArrFake(t, sonarr4Wire)
		f.tick(a, 0)
		if _, err := f.watch.ItemHistory(t.Context(), nil, "sonarr", seriesItem); !errors.Is(err, arrwatch.ErrUnheard) {
			t.Errorf("ItemHistory = %v, want ErrUnheard", err)
		}
	})
	for _, read := range []string{seriesRead, episodesRead} {
		t.Run("a failed read of "+read, func(t *testing.T) {
			f, a := newFixture(t), newArrFake(t, sonarr4Wire)
			f.putCopy(sonarr1, seriesItem, judged(1))
			f.tick(a, 0)
			a.set(nil, grabbed(1, t0.Add(-month), "S1", 1))
			a.fail(read, readFailure{status: http.StatusInternalServerError})
			if got, err := f.itemHistory(a, seriesItem); err == nil || len(got) != 0 {
				t.Errorf("ItemHistory = %+v, %v; want the failure and no download", got, err)
			}
		})
	}
	t.Run("an arr that hangs is left after 10 seconds", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFixture(t)
			slow := slowArr{time.Minute}
			if err := f.watch.Tick(t.Context(), t0, arrwatch.Target{Name: "sonarr", Arr: slow}, func() {}); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			_, err := f.watch.ItemHistory(t.Context(), []arrwatch.Target{{Name: "sonarr", Arr: slow}}, "sonarr", seriesItem)
			if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took != 10*time.Second {
				t.Errorf("ItemHistory = %v after %v, want its deadline after 10s", err, took)
			}
		})
	})
}
