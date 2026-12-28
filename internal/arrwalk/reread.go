package arrwalk

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/cplieger/arrapi/v3/radarr"
	"github.com/cplieger/arrapi/v3/sonarr"
	"github.com/cplieger/seadex-scout/internal/library"
)

// History is how far an arr's history was read: every record up to id Newest,
// at Read by this host's clock.
type History struct {
	Read   time.Time
	Newest int
}

// clockSlack is how far apart the clocks of this host and an arr may be. The
// records of that hour read before are told by their ids.
const clockSlack = time.Hour

// Reread reads anew each of arr's items its history names an import or a
// deleted file of after h, and returns them with how far it read. An item the
// tag filters leave out and one that is gone are left to the next full walk; a
// read that fails fails the whole, so the same records are read again.
func (w *Walker) Reread(ctx context.Context, arr string, h History) ([]library.Item, History, error) {
	next := History{Read: time.Now(), Newest: h.Newest}
	read := w.rereadRadarr
	if arr == library.ArrSonarr {
		read = w.rereadSonarr
	}
	items, err := read(ctx, h, &next)
	if err != nil {
		return nil, h, &walkSideError{arr: arr, err: err}
	}
	return items, next, nil
}

func (w *Walker) rereadSonarr(ctx context.Context, h History, next *History) ([]library.Item, error) {
	pass, err := w.sonarr.Pin(ctx)
	if err != nil {
		return nil, err
	}
	records, err := pass.HistorySince(ctx, h.Read.Add(-clockSlack), sonarr.EventDownloadImported, sonarr.EventFolderImported, sonarr.EventFileDeleted)
	if err != nil {
		return nil, err
	}
	var changed changedItems
	for i := range records {
		changed.add(h, next, records[i].ID, records[i].SeriesID)
	}
	series, err := readEach(ctx, changed.ids, pass.SeriesByID)
	if err != nil || len(series) == 0 {
		return nil, err
	}
	include, exclude, err := w.resolveTags(ctx, pass.Tags)
	if err != nil {
		return nil, err
	}
	fan := w.fetchEpisodeItems(ctx, pass, filterSeriesByTags(series, include, exclude))
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case fan.changed != nil:
		return nil, fmt.Errorf("sonarr changed version during the read: %w", fan.changed)
	case fan.readFailed:
		return nil, fmt.Errorf("the episodes of %d changed series could not all be read", len(fan.results))
	}
	items := make([]library.Item, len(fan.results))
	for i, item := range fan.results {
		items[i] = *item
	}
	return items, nil
}

func (w *Walker) rereadRadarr(ctx context.Context, h History, next *History) ([]library.Item, error) {
	records, err := w.radarr.HistorySince(ctx, h.Read.Add(-clockSlack), radarr.EventDownloadImported, radarr.EventFolderImported, radarr.EventFileDeleted)
	if err != nil {
		return nil, err
	}
	var changed changedItems
	for i := range records {
		changed.add(h, next, records[i].ID, records[i].MovieID)
	}
	movies, err := readEach(ctx, changed.ids, w.radarr.MovieByID)
	if err != nil || len(movies) == 0 {
		return nil, err
	}
	include, exclude, err := w.resolveTags(ctx, w.radarr.Tags)
	if err != nil {
		return nil, err
	}
	var items []library.Item
	for i := range movies {
		if keepByTags(movies[i].Tags, include, exclude) {
			items = append(items, w.comparableMovie(&movies[i]))
		}
	}
	return items, nil
}

// changedItems is the items named by the records after a History, each once.
type changedItems struct{ ids []int }

func (s *changedItems) add(h History, next *History, record, item int) {
	next.Newest = max(next.Newest, record)
	if record > h.Newest && !slices.Contains(s.ids, item) {
		s.ids = append(s.ids, item)
	}
}

// readEach reads each of ids, leaving out those the arr no longer has.
func readEach[T any](ctx context.Context, ids []int, read func(context.Context, int) (T, bool, error)) ([]T, error) {
	var out []T
	for _, id := range ids {
		v, found, err := read(ctx, id)
		if err != nil {
			return nil, err
		}
		if found {
			out = append(out, v)
		}
	}
	return out, nil
}
