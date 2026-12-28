package arrwatch

import (
	"context"
	"maps"
	"slices"

	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// join names in each of ds, arr's downloads, the feed item it is and the
// copy it belongs to.
func (w *Watch) join(ctx context.Context, arr string, ds []grablog.Download) error {
	return w.st.View(ctx, func(r *store.ReadTx) error {
		for i := range ds {
			if err := w.joinOne(r, arr, &ds[i]); err != nil {
				return err
			}
		}
		return nil
	})
}

func (w *Watch) joinOne(r *store.ReadTx, arr string, d *grablog.Download) (err error) {
	if d.FeedItem, err = w.src.FeedItem(r, arr, d); err != nil {
		return err
	}
	c, found, err := w.copyOf(r, arr, d)
	if err != nil || !found || d.FeedItem == "" {
		return err
	}
	for _, rel := range c.Judged.Releases {
		if rel.Item == d.FeedItem {
			d.Release, d.Tier = rel.Release, c.Judged.Tier
			break
		}
	}
	return nil
}

// copyOf sets the copy download d of arr belongs to: its item's one copy when
// that is the whole item's; else the copy whose placed episodes hold d's
// episode, else the one whose releases name its feed item, else none.
func (w *Watch) copyOf(r *store.ReadTx, arr string, d *grablog.Download) (view.Copy, bool, error) {
	if d.Item < 1 {
		return view.Copy{}, false, nil
	}
	keys, err := w.src.Copies.ItemKeys(r, arr, uint64(d.Item))
	if err != nil || len(keys) == 0 {
		return view.Copy{}, false, err
	}
	copies := make([]view.Copy, len(keys))
	for i, k := range keys {
		if copies[i], _, err = w.src.Copies.Get(r, k); err != nil {
			return view.Copy{}, false, err
		}
	}
	at, found := 0, len(keys) == 1 && !partial(&copies[0].Judged.Scope)
	if ep, known := w.episode(arr, d.Episode); !found && known {
		at, found = only(copies, func(c *view.Copy) bool { return places(&c.Judged.Scope, ep) })
	}
	if !found && d.FeedItem != "" {
		at, found = only(copies, func(c *view.Copy) bool { return names(c, d.FeedItem) })
	}
	if !found {
		return view.Copy{}, false, nil
	}
	d.Copy = keys[at]
	return copies[at], true, nil
}

func (w *Watch) episode(arr string, id int) (view.Episode, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	ep, known := w.episodes[arr][id]
	return ep, known
}

// readEpisodes reads the episodes of each series in ds whose copies are
// parts of it, for the downloads whose episode is not known yet.
func (w *Watch) readEpisodes(ctx context.Context, arr string, er episodeReader, ds []grablog.Download, call func(func() error) bool) error {
	series, err := w.partedSeries(ctx, arr, ds)
	if err != nil {
		return err
	}
	for _, id := range series {
		if !call(func() error { return w.learnEpisodes(ctx, arr, er, id, ds) }) {
			break
		}
	}
	return nil
}

func (w *Watch) partedSeries(ctx context.Context, arr string, ds []grablog.Download) ([]int, error) {
	var series []int
	err := w.st.View(ctx, func(r *store.ReadTx) error {
		for i := range ds {
			d := &ds[i]
			if _, known := w.episode(arr, d.Episode); known || d.Item < 1 || slices.Contains(series, d.Item) {
				continue
			}
			parted, err := w.parted(r, arr, d.Item)
			if err != nil {
				return err
			}
			if parted {
				series = append(series, d.Item)
			}
		}
		return nil
	})
	return series, err
}

// parted reports whether arr's item has several copies, or one that is a
// part of it.
func (w *Watch) parted(r *store.ReadTx, arr string, item int) (bool, error) {
	keys, err := w.src.Copies.ItemKeys(r, arr, uint64(item)) //nolint:gosec // both callers' items are above 0
	if err != nil || len(keys) != 1 {
		return len(keys) > 1, err
	}
	c, _, err := w.src.Copies.Get(r, keys[0])
	return partial(&c.Judged.Scope), err
}

// learnEpisodes keeps series' episodes as er lists them. An episode of ds the
// arr no longer lists is known to be nowhere, so it is not asked for again
// every minute.
func (w *Watch) learnEpisodes(ctx context.Context, arr string, er episodeReader, series int, ds []grablog.Download) error {
	eps, err := er.Episodes(ctx, series)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.episodes[arr] == nil {
		w.episodes[arr] = map[int]view.Episode{}
	}
	for i := range ds {
		if ds[i].Item == series {
			w.episodes[arr][ds[i].Episode] = view.Episode{Season: -1}
		}
	}
	maps.Copy(w.episodes[arr], eps)
	return nil
}

// only is the index of the one copy fn holds for, ok false for none or
// several.
func only(copies []view.Copy, fn func(*view.Copy) bool) (int, bool) {
	at := -1
	for i := range copies {
		if !fn(&copies[i]) {
			continue
		}
		if at >= 0 {
			return 0, false
		}
		at = i
	}
	return at, at >= 0
}

// partial reports whether a copy judged on scope sc is a part of its item, so
// a download of the item may be another part's.
func partial(sc *view.Scope) bool {
	return sc.Kind == string(wire.ScopeSeason) || sc.Kind == string(wire.ScopeEpisodes)
}

// places reports whether a copy judged on scope sc was placed on ep: a
// season scope holds its season, an episodes scope its episodes.
func places(sc *view.Scope, ep view.Episode) bool {
	switch sc.Kind {
	case string(wire.ScopeSeason):
		return sc.Season == ep.Season
	case string(wire.ScopeEpisodes):
		return slices.Contains(sc.Episodes, ep)
	}
	return false
}

// names reports whether c lists a release of feed item item.
func names(c *view.Copy, item string) bool {
	return slices.ContainsFunc(c.Judged.Releases, func(rel view.FeedRelease) bool { return rel.Item == item })
}
