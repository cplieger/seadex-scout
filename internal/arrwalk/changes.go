package arrwalk

import (
	"context"
	"time"

	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/seadex-scout/internal/library"
)

// ChangedSince reads the ids of the series or movies arr imported or deleted a
// file of since a time by that arr's own clock.
func (w *Walker) ChangedSince(ctx context.Context, arr string, since time.Time) ([]int, error) {
	read := w.radarrChanges
	if arr == library.ArrSonarr {
		read = w.sonarrChanges
	}
	ids, err := read(ctx, since)
	if err != nil {
		return nil, &walkSideError{arr: arr, err: err}
	}
	return ids, nil
}

func (w *Walker) sonarrChanges(ctx context.Context, since time.Time) ([]int, error) {
	pass, err := w.sonarr.Pin(ctx)
	if err != nil {
		return nil, err
	}
	records, err := pass.HistorySince(ctx, since, sonarr.EventDownloadImported, sonarr.EventFolderImported, sonarr.EventFileDeleted)
	ids := make([]int, len(records))
	for i := range records {
		ids[i] = records[i].SeriesID
	}
	return ids, err
}

func (w *Walker) radarrChanges(ctx context.Context, since time.Time) ([]int, error) {
	records, err := w.radarr.HistorySince(ctx, since, radarr.EventDownloadImported, radarr.EventFolderImported, radarr.EventFileDeleted)
	ids := make([]int, len(records))
	for i := range records {
		ids[i] = records[i].MovieID
	}
	return ids, err
}
