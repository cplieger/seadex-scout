package arrwalk

import (
	"context"
	"fmt"
	"time"

	"github.com/cplieger/arrapi/v3/radarr"
	"github.com/cplieger/arrapi/v3/sonarr"
	"github.com/cplieger/seadex-scout/internal/library"
)

// clockSlack is how far apart the clocks of this host and an arr may be, so a
// record dated by the arr is not missed at the edge of two reads.
const clockSlack = 2 * time.Minute

// Reread reads anew every item whose files changed since then: each series and
// movie an arr's history names an import or a deleted file of. An item the tag
// filters leave out and one that is gone are left to the next full walk.
// Without such a change it costs one small call per arr.
func (w *Walker) Reread(ctx context.Context, since time.Time) ([]library.Item, error) {
	since = since.Add(-clockSlack)
	var items []library.Item
	if w.sonarr != nil {
		series, err := w.rereadSonarr(ctx, since)
		if err != nil {
			return nil, &walkSideError{arr: library.ArrSonarr, err: err}
		}
		items = series
	}
	if w.radarr != nil {
		movies, err := w.rereadRadarr(ctx, since)
		if err != nil {
			return nil, &walkSideError{arr: library.ArrRadarr, err: err}
		}
		items = append(items, movies...)
	}
	return items, nil
}

func (w *Walker) rereadSonarr(ctx context.Context, since time.Time) ([]library.Item, error) {
	pass, err := w.sonarr.Pin(ctx)
	if err != nil {
		return nil, err
	}
	records, err := pass.HistorySince(ctx, since, sonarr.EventDownloadImported, sonarr.EventFolderImported, sonarr.EventFileDeleted)
	if err != nil || len(records) == 0 {
		return nil, err
	}
	ids := make([]int, len(records))
	for i := range records {
		ids[i] = records[i].SeriesID
	}
	changed, err := readEach(ctx, ids, pass.SeriesByID)
	if err != nil {
		return nil, err
	}
	include, exclude, err := w.resolveTags(ctx, pass.Tags)
	if err != nil {
		return nil, err
	}
	fan := w.fetchEpisodeItems(ctx, pass, filterSeriesByTags(changed, include, exclude))
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case fan.changed != nil:
		return nil, fmt.Errorf("sonarr changed version during the read: %w", fan.changed)
	case fan.failed > 0:
		return nil, fmt.Errorf("episode fetches: %d of %d changed series failed", fan.failed, len(fan.results))
	}
	items := make([]library.Item, len(fan.results))
	for i, item := range fan.results {
		items[i] = *item
	}
	return items, nil
}

func (w *Walker) rereadRadarr(ctx context.Context, since time.Time) ([]library.Item, error) {
	records, err := w.radarr.HistorySince(ctx, since, radarr.EventDownloadImported, radarr.EventFolderImported, radarr.EventFileDeleted)
	if err != nil || len(records) == 0 {
		return nil, err
	}
	ids := make([]int, len(records))
	for i := range records {
		ids[i] = records[i].MovieID
	}
	changed, err := readEach(ctx, ids, w.radarr.MovieByID)
	if err != nil {
		return nil, err
	}
	include, exclude, err := w.resolveTags(ctx, w.radarr.Tags)
	if err != nil {
		return nil, err
	}
	var items []library.Item
	for i := range changed {
		if item := w.comparableMovie(&changed[i]); keepByTags(changed[i].Tags, include, exclude) && !item.Failed {
			items = append(items, item)
		}
	}
	return items, nil
}

// readEach reads each of ids once, leaving out those the arr no longer has.
func readEach[T any](ctx context.Context, ids []int, read func(context.Context, int) (T, bool, error)) ([]T, error) {
	seen := make(map[int]bool, len(ids))
	var out []T
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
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
