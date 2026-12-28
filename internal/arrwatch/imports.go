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
// settled. What was read when is stored, so neither a restart nor a check that
// failed loses an import. An ask nobody takes is made again by the next tick.
func (w *Watch) tellImports(ctx context.Context, now time.Time, arr string, history []grablog.HistoryRecord) error {
	if w.src.Recheck == nil {
		return nil
	}
	w.mu.Lock()
	asked := w.asked[arr]
	w.mu.Unlock()
	var ids []int
	var next map[int]ask
	err := w.st.View(ctx, func(r *store.ReadTx) (err error) {
		var due []int
		if due, next, err = w.unread(r, now, arr, newestImports(history), asked); err != nil {
			return err
		}
		ids, err = w.entriesOf(r, arr, due)
		return err
	})
	if err != nil || len(ids) > 0 && !w.src.Recheck(ids) {
		return err
	}
	w.mu.Lock()
	w.asked[arr] = next
	w.mu.Unlock()
	return nil
}

// newestImports is the time of each item's newest import in history.
func newestImports(history []grablog.HistoryRecord) map[int]time.Time {
	newest := map[int]time.Time{}
	for i := range history {
		if h := &history[i]; h.Event == grablog.EventImported && h.Item > 0 && h.Date.After(newest[h.Item]) {
			newest[h.Item] = h.Date
		}
	}
	return newest
}

// unread are the items of newest to ask a check for now, and the asks that
// stand once it is taken.
func (w *Watch) unread(r *store.ReadTx, now time.Time, arr string, newest map[int]time.Time, asked map[int]ask) (due []int, next map[int]ask, err error) {
	read, err := w.src.ReadTimes(r, arr, slices.Collect(maps.Keys(newest)))
	if err != nil {
		return nil, nil, err
	}
	next = map[int]ask{}
	for _, item := range slices.Sorted(maps.Keys(read)) {
		a, before := asked[item]
		imported := newest[item]
		if a.settled(imported, read[item]) || a.waits(imported, now) {
			if before {
				next[item] = a
			}
			continue
		}
		times := 0
		if a.imported.Equal(imported) {
			times = a.before + 1
		}
		due, next[item] = append(due, item), ask{at: now, imported: imported, before: times}
	}
	return due, next, nil
}

// entriesOf are the AniList ids of the copies of arr's items.
func (w *Watch) entriesOf(r *store.ReadTx, arr string, items []int) (ids []int, err error) {
	for _, item := range items {
		keys, err := w.src.Copies.ItemKeys(r, arr, uint64(item)) //nolint:gosec // G115: a stored item's id is over 0
		if err != nil {
			return nil, err
		}
		for _, k := range keys {
			ids = append(ids, k.AniListID)
		}
	}
	return ids, nil
}
