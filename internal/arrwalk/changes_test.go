package arrwalk

import (
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/seadex-scout/internal/library"
)

func TestChangedSince(t *testing.T) {
	since := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	fs := &fakeSonarr{history: []sonarr.HistoryRecord{
		{ID: 1, SeriesID: 5, Date: since.Add(-time.Second), EventType: sonarr.EventDownloadImported},
		{ID: 2, SeriesID: 5, Date: since, EventType: sonarr.EventDownloadImported},
		{ID: 3, SeriesID: 6, Date: since, EventType: sonarr.EventGrabbed},
		{ID: 4, SeriesID: 7, Date: since, EventType: sonarr.EventFileDeleted},
		{ID: 5, SeriesID: 8, Date: since, EventType: sonarr.EventFolderImported},
	}}
	fr := &fakeRadarr{history: []radarr.HistoryRecord{
		{ID: 2, MovieID: 1, Date: since, EventType: radarr.EventDownloadImported},
		{ID: 3, MovieID: 2, Date: since, EventType: radarr.EventGrabbed},
		{ID: 4, MovieID: 3, Date: since, EventType: radarr.EventFileDeleted},
		{ID: 5, MovieID: 4, Date: since, EventType: radarr.EventFolderImported},
	}}
	w := NewWalker(&Config{Sonarr: onePass{fs}, Radarr: fr, Logger: slog.New(slog.DiscardHandler)})
	for arr, want := range map[string][]int{
		library.ArrSonarr: {5, 7, 8},
		library.ArrRadarr: {1, 3, 4},
	} {
		if got, err := w.ChangedSince(t.Context(), arr, since); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: ids %v, %v; want %v", arr, got, err, want)
		}
	}

	fs.listErr, fr.listErr = errors.New("down"), errors.New("down")
	for _, arr := range w.EnabledArrs() {
		if got, err := w.ChangedSince(t.Context(), arr, since); err == nil || got != nil {
			t.Errorf("%s down: ids %v, %v; want an error", arr, got, err)
		}
	}
}
