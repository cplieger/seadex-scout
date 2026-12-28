package arrwalk

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v3"
	"github.com/cplieger/arrapi/v3/radarr"
	"github.com/cplieger/arrapi/v3/sonarr"
)

func TestReread(t *testing.T) {
	since := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	imported := func(id int, at time.Time) sonarr.HistoryRecord {
		return sonarr.HistoryRecord{SeriesID: id, Date: at, EventType: sonarr.EventDownloadImported}
	}
	library := func() *fakeSonarr {
		return &fakeSonarr{
			series: []sonarr.Series{{ID: 1, Title: "One"}, {ID: 2, Title: "Two", Tags: []int{9}}, {ID: 3, Title: "Three"}},
			files: map[int][]sonarr.EpisodeFile{
				1: {{ID: 1, Season: 1, ReleaseGroup: "New"}}, 2: {{ID: 2, Season: 1, ReleaseGroup: "Two"}}, 3: {{ID: 3, Season: 1, ReleaseGroup: "Three"}},
			},
			tags: []arrapi.Tag{{ID: 9, Label: "live"}},
		}
	}
	reread := func(t *testing.T, fs *fakeSonarr, fr *fakeRadarr) (map[string][]string, error) {
		t.Helper()
		w := NewWalker(&Config{Sonarr: onePass{fs}, Radarr: fr, Logger: slog.New(slog.DiscardHandler), ExcludeTags: []string{"live"}})
		items, err := w.Reread(t.Context(), since)
		got := map[string][]string{}
		for i := range items {
			got[items[i].Arr+" "+items[i].Title] = items[i].Groups
		}
		return got, err
	}

	t.Run("imports and deleted files name what is read, each once", func(t *testing.T) {
		fs := library()
		fs.history = []sonarr.HistoryRecord{
			imported(1, since.Add(time.Minute)), imported(1, since.Add(time.Minute)),
			{SeriesID: 3, Date: since.Add(time.Minute), EventType: sonarr.EventFileDeleted},
			{SeriesID: 2, Date: since.Add(time.Minute), EventType: sonarr.EventGrabbed},
		}
		fr := &fakeRadarr{
			movies: []radarr.Movie{
				{ID: 5, Title: "Film", HasFile: true, File: &radarr.MovieFile{ReleaseGroup: "FilmGroup"}},
				{ID: 6, Title: "Other", HasFile: true, File: &radarr.MovieFile{ReleaseGroup: "Other"}},
			},
			history: []radarr.HistoryRecord{{MovieID: 5, Date: since.Add(time.Minute), EventType: radarr.EventDownloadImported}},
		}
		got, err := reread(t, fs, fr)
		if err != nil || len(got) != 3 || got["sonarr One"] == nil || got["sonarr Three"] == nil || got["radarr Film"] == nil {
			t.Errorf("read %v, %v; want One, Three and Film", got, err)
		}
		if fs.seriesCalls != 0 {
			t.Errorf("the whole series list was read %d times, want never", fs.seriesCalls)
		}
	})

	t.Run("two minutes before the last read count too, more do not", func(t *testing.T) {
		fs := library()
		fs.history = []sonarr.HistoryRecord{imported(1, since.Add(-time.Minute)), imported(3, since.Add(-3*time.Minute))}
		if got, err := reread(t, fs, &fakeRadarr{}); err != nil || len(got) != 1 || got["sonarr One"] == nil {
			t.Errorf("read %v, %v; want One alone", got, err)
		}
	})

	t.Run("a tag that leaves a series out and a series that is gone read nothing", func(t *testing.T) {
		fs := library()
		fs.history = []sonarr.HistoryRecord{imported(2, since), imported(77, since)}
		if got, err := reread(t, fs, &fakeRadarr{}); err != nil || len(got) != 0 {
			t.Errorf("read %v, %v; want nothing", got, err)
		}
	})

	t.Run("a series whose files cannot be read fails the whole, to be tried again", func(t *testing.T) {
		fs := library()
		fs.history = []sonarr.HistoryRecord{imported(1, since), imported(3, since)}
		fs.epErr = map[int]error{3: errors.New("boom")}
		if got, err := reread(t, fs, &fakeRadarr{}); err == nil || len(got) != 0 || !strings.Contains(err.Error(), "1 of 2") {
			t.Errorf("read %v, %v; want an error naming one of two", got, err)
		}
	})

	t.Run("an arr that does not answer is an error naming it", func(t *testing.T) {
		if _, err := reread(t, library(), &fakeRadarr{listErr: errors.New("down")}); err == nil || WalkErrArr(err) != "radarr" {
			t.Errorf("= %v, want radarr's error", err)
		}
	})
}
