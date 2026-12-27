package arrwatch

import (
	"slices"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// copyOf is the copy grabbed record h of arr joins: the one copy of its
// item; of two or more, the one whose placed episodes hold h's episode,
// else the one whose releases name feed item item, else none.
func (t *Tables) copyOf(r *bolttable.ReadTx, arr string, h *HistoryRecord, item string, eps map[int]view.Episode) (view.Key, view.Copy, bool, error) {
	if h.Item < 1 {
		return view.Key{}, view.Copy{}, false, nil
	}
	keys, err := t.src.Copies.ItemKeys(r, arr, uint64(h.Item))
	if err != nil || len(keys) == 0 {
		return view.Key{}, view.Copy{}, false, err
	}
	copies := make([]view.Copy, len(keys))
	for i, k := range keys {
		if copies[i], _, err = t.src.Copies.Get(r, k); err != nil {
			return view.Key{}, view.Copy{}, false, err
		}
	}
	if len(keys) == 1 {
		return keys[0], copies[0], true, nil
	}
	if ep, ok := eps[h.Episode]; ok {
		if i, ok := only(copies, func(c *view.Copy) bool { return places(&c.Judged.Scope, ep) }); ok {
			return keys[i], copies[i], true, nil
		}
	}
	if item != "" {
		if i, ok := only(copies, func(c *view.Copy) bool { return names(c, item) }); ok {
			return keys[i], copies[i], true, nil
		}
	}
	return view.Key{}, view.Copy{}, false, nil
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
