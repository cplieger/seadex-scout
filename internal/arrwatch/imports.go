package arrwatch

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/audit"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/store"
)

// askAgain is how long an asked check has to read its title before the watch
// asks once more. It doubles with each time, so a title no check can read
// costs a few checks in the week its import is told.
const askAgain = 10 * time.Minute

// maxEntries is the most entries one check is asked for: more go with the
// ticks after it, since SeaDex answers a check for 100 at once and no more.
const maxEntries = 100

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

// again is the ask made at now for the title's import at imported.
func (a ask) again(imported, now time.Time) ask {
	next := ask{at: now, imported: imported}
	if a.imported.Equal(imported) {
		next.before = a.before + 1
	}
	return next
}

// tellImports asks for a check of the entries of each title arr imported or
// deleted a file of since the library last read it, so that a finding goes when
// it is settled. What was read when is stored, so neither a restart nor a check that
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
		ids, next, err = w.unread(r, now, arr, newestChanges(history), asked)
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

// newestChanges is when each item's files last changed by history.
func newestChanges(history []grablog.HistoryRecord) map[int]time.Time {
	newest := map[int]time.Time{}
	for i := range history {
		if h := &history[i]; (h.Event == grablog.EventImported || h.Event == grablog.EventFilesChanged) && h.Item > 0 && h.Date.After(newest[h.Item]) {
			newest[h.Item] = h.Date
		}
	}
	return newest
}

// unread are the entries to ask a check for now, those of the items of newest
// not read since, and the asks that stand once it is taken.
func (w *Watch) unread(r *store.ReadTx, now time.Time, arr string, newest map[int]time.Time, asked map[int]ask) (ids []int, next map[int]ask, err error) {
	read, err := w.src.ReadTimes(r, arr, slices.Collect(maps.Keys(newest)))
	if err != nil {
		return nil, nil, err
	}
	next = map[int]ask{}
	for _, item := range slices.Sorted(maps.Keys(read)) {
		a, imported := asked[item], newest[item]
		if !a.at.IsZero() {
			next[item] = a
		}
		if a.settled(imported, read[item]) || a.waits(imported, now) {
			continue
		}
		entries, err := w.entriesOf(r, arr, item)
		if err != nil {
			return nil, nil, err
		}
		if len(entries) == 0 || len(ids) > 0 && len(ids)+len(entries) > maxEntries {
			continue
		}
		ids, next[item] = append(ids, entries...), a.again(imported, now)
	}
	return ids, next, nil
}

// entriesOf are the AniList ids of the copies of arr's item, but for one SeaDex
// does not list: a check of it reads no item, so the next full check tells.
func (w *Watch) entriesOf(r *store.ReadTx, arr string, item int) (ids []int, err error) {
	keys, err := w.src.Copies.ItemKeys(r, arr, uint64(item)) //nolint:gosec // G115: a stored item's id is over 0
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		c, _, err := w.src.Copies.Get(r, k)
		if err != nil {
			return nil, err
		}
		if c.Judged.Verdict != string(audit.VerdictNotOnSeaDex) {
			ids = append(ids, k.AniListID)
		}
	}
	return ids, nil
}
