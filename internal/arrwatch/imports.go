package arrwatch

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/store"
)

// askAgain is how long an asked check has to read its title before the watch
// asks once more. It doubles with each time, so a title no check can read
// costs a few checks in the week its import is told.
const askAgain = 10 * time.Minute

// ask is a check the watch asked for: at when, how often before, and for the
// title's import at imported by the arr's clock.
type ask struct {
	at, imported time.Time
	before       int
}

// settled reports whether a title read at readAt was read after its newest
// import. An arr whose clock runs ahead dates the import after every read, so
// a read after the ask for this very import settles it too.
func (a ask) settled(imported, readAt time.Time) bool {
	return !imported.After(readAt) || a.imported.Equal(imported) && readAt.After(a.at)
}

// waits reports whether the check asked for imported still has time at now.
func (a ask) waits(imported, now time.Time) bool {
	return a.imported.Equal(imported) && now.Before(a.at.Add(askAgain<<min(a.before, 10)))
}

// tellImports asks for a check of the entries of each title arr imported a
// file for since the library last read it, so that a finding goes when it is
// settled. What was read when is stored with the title, so neither a restart
// nor a check that failed loses an import.
func (w *Watch) tellImports(ctx context.Context, now time.Time, arr string, history []grablog.HistoryRecord) error {
	if w.src.Recheck == nil {
		return nil
	}
	newest := map[int]time.Time{}
	for i := range history {
		if h := &history[i]; h.Event == grablog.EventImported && h.Item > 0 && h.Date.After(newest[h.Item]) {
			newest[h.Item] = h.Date
		}
	}
	w.mu.Lock()
	asked := maps.Clone(w.asked[arr])
	w.mu.Unlock()
	next := map[int]ask{}
	var ids []int
	err := w.st.View(ctx, func(r *store.ReadTx) error {
		ids = nil
		clear(next)
		read, err := w.src.ReadTimes(r, arr, slices.Collect(maps.Keys(newest)))
		if err != nil {
			return err
		}
		for _, item := range slices.Sorted(maps.Keys(read)) {
			a, imported := asked[item], newest[item]
			switch {
			case a.settled(imported, read[item]), a.waits(imported, now):
				if !a.at.IsZero() {
					next[item] = a
				}
				continue
			case a.imported.Equal(imported):
				a.before++
			default:
				a.before = 0
			}
			keys, err := w.src.Copies.ItemKeys(r, arr, uint64(item)) //nolint:gosec // G115: h.Item > 0 above
			if err != nil {
				return err
			}
			for _, k := range keys {
				ids = append(ids, k.AniListID)
			}
			a.at, a.imported = now, imported
			next[item] = a
		}
		return nil
	})
	if err != nil || len(ids) > 0 && !w.src.Recheck(ids) {
		return err
	}
	w.mu.Lock()
	w.asked[arr] = next
	w.mu.Unlock()
	return nil
}
