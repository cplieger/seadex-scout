package arrwalk

import (
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v3"
	"github.com/cplieger/arrapi/v3/radarr"
	"github.com/cplieger/arrapi/v3/sonarr"
	"github.com/cplieger/seadex-scout/internal/library"
)

func TestReread(t *testing.T) {
	read := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	imported := func(record, series int, at time.Time) sonarr.HistoryRecord {
		return sonarr.HistoryRecord{ID: record, SeriesID: series, Date: at, EventType: sonarr.EventDownloadImported}
	}
	shows := func() *fakeSonarr {
		return &fakeSonarr{
			series: []sonarr.Series{{ID: 1, Title: "One"}, {ID: 2, Title: "Two", Tags: []int{9}}, {ID: 3, Title: "Three"}},
			files: map[int][]sonarr.EpisodeFile{
				1: {{ID: 1, Season: 1, ReleaseGroup: "New"}}, 2: {{ID: 2, Season: 1, ReleaseGroup: "Two"}}, 3: {{ID: 3, Season: 1, ReleaseGroup: "Three"}},
			},
			tags: []arrapi.Tag{{ID: 9, Label: "live"}},
		}
	}
	titles := func(items []library.Item) []string {
		var out []string
		for i := range items {
			out = append(out, items[i].Title)
		}
		return out
	}
	walker := func(fs *fakeSonarr, fr *fakeRadarr) *Walker {
		return NewWalker(&Config{Sonarr: onePass{fs}, Radarr: fr, Logger: slog.New(slog.DiscardHandler), ExcludeTags: []string{"live"}})
	}

	t.Run("a pack's records name their series once, and each record counts once", func(t *testing.T) {
		fs := shows()
		fs.history = []sonarr.HistoryRecord{
			imported(11, 1, read.Add(time.Minute)), imported(12, 1, read.Add(time.Minute)),
			{ID: 13, SeriesID: 3, Date: read.Add(time.Minute), EventType: sonarr.EventFileDeleted},
			{ID: 14, SeriesID: 2, Date: read.Add(time.Minute), EventType: sonarr.EventGrabbed},
		}
		w := walker(fs, &fakeRadarr{})
		items, next, err := w.Reread(t.Context(), library.ArrSonarr, History{Read: read, Newest: 10})
		if got := titles(items); err != nil || !slices.Equal(got, []string{"One", "Three"}) || next.Newest != 13 {
			t.Errorf("read %v up to record %d, %v; want One and Three up to 13", got, next.Newest, err)
		}
		if fs.seriesCalls != 0 {
			t.Errorf("the whole series list was read %d times, want never", fs.seriesCalls)
		}
		again, _, err := w.Reread(t.Context(), library.ArrSonarr, History{Read: read, Newest: next.Newest})
		if err != nil || len(again) != 0 {
			t.Errorf("the same records read again gave %v, %v; want nothing", titles(again), err)
		}
	})

	t.Run("an arr whose clock runs behind loses no import", func(t *testing.T) {
		fs := shows()
		fs.history = []sonarr.HistoryRecord{imported(11, 1, read.Add(-50*time.Minute)), imported(10, 3, read.Add(-50*time.Minute))}
		items, _, err := walker(fs, &fakeRadarr{}).Reread(t.Context(), library.ArrSonarr, History{Read: read, Newest: 10})
		if got := titles(items); err != nil || !slices.Equal(got, []string{"One"}) {
			t.Errorf("read %v, %v; want One, whose record is new", got, err)
		}
	})

	t.Run("a tag that leaves a series out and a series that is gone read nothing", func(t *testing.T) {
		fs := shows()
		fs.history = []sonarr.HistoryRecord{imported(11, 2, read), imported(12, 77, read)}
		items, next, err := walker(fs, &fakeRadarr{}).Reread(t.Context(), library.ArrSonarr, History{Read: read})
		if err != nil || len(items) != 0 || next.Newest != 12 {
			t.Errorf("read %v up to %d, %v; want nothing up to 12", titles(items), next.Newest, err)
		}
	})

	t.Run("a failed read of files or episodes leaves the records for the next time", func(t *testing.T) {
		for name, broken := range map[string]func(*fakeSonarr){
			"files":    func(fs *fakeSonarr) { fs.epErr = map[int]error{3: errors.New("boom")} },
			"episodes": func(fs *fakeSonarr) { fs.episodesErr = map[int]error{3: errors.New("boom")} },
			"history":  func(fs *fakeSonarr) { fs.listErr = errors.New("down") },
		} {
			fs := shows()
			fs.history = []sonarr.HistoryRecord{imported(11, 1, read), imported(12, 3, read)}
			broken(fs)
			h := History{Read: read, Newest: 10}
			items, next, err := walker(fs, &fakeRadarr{}).Reread(t.Context(), library.ArrSonarr, h)
			if err == nil || len(items) != 0 || next != h || WalkErrArr(err) != library.ArrSonarr {
				t.Errorf("%s: read %v up to %+v, %v; want sonarr's error and the history where it was", name, titles(items), next, err)
			}
		}
	})

	t.Run("films, one of them without its file's facts", func(t *testing.T) {
		fr := &fakeRadarr{
			movies: []radarr.Movie{
				{ID: 5, Title: "Film", HasFile: true, File: &radarr.MovieFile{ReleaseGroup: "FilmGroup"}},
				{ID: 6, Title: "Unknown", HasFile: true},
				{ID: 7, Title: "Other"},
			},
			history: []radarr.HistoryRecord{
				{ID: 1, MovieID: 5, Date: read, EventType: radarr.EventDownloadImported}, {ID: 2, MovieID: 6, Date: read, EventType: radarr.EventDownloadImported},
			},
		}
		items, _, err := walker(shows(), fr).Reread(t.Context(), library.ArrRadarr, History{Read: read})
		if got := titles(items); err != nil || !slices.Equal(got, []string{"Film", "Unknown"}) || items[0].Failed || !items[1].Failed {
			t.Errorf("read %+v, %v; want Film, and Unknown marked as not readable", items, err)
		}
	})
}
