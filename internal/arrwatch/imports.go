package arrwatch

import (
	"context"
	"slices"

	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/store"
)

// tellImports has the entries checked anew whose titles arr imported files
// for since the tick before, so a finding goes when it is settled. The first
// tick of a process looks back to the last full check. What Recheck does not
// take is told again by the next tick.
func (w *Watch) tellImports(ctx context.Context, arr string, history []grablog.HistoryRecord) error {
	if w.src.Recheck == nil {
		return nil
	}
	w.mu.Lock()
	last, known := w.imports[arr]
	w.mu.Unlock()
	readAt := w.src.LibraryRead()
	newest := last
	var items []int
	for i := range history {
		h := &history[i]
		if h.Event != grablog.EventImported {
			continue
		}
		newest = max(newest, h.ID)
		isNew := h.ID > last
		if !known {
			isNew = !readAt.IsZero() && h.Date.After(readAt)
		}
		if isNew && !slices.Contains(items, h.Item) {
			items = append(items, h.Item)
		}
	}
	ids, err := w.entriesOf(ctx, arr, items)
	if err != nil || len(ids) > 0 && !w.src.Recheck(ids) {
		return err
	}
	w.mu.Lock()
	w.imports[arr] = newest
	w.mu.Unlock()
	return nil
}

// entriesOf are the AniList ids of the copies of arr's items.
func (w *Watch) entriesOf(ctx context.Context, arr string, items []int) (ids []int, err error) {
	if len(items) == 0 {
		return nil, nil
	}
	err = w.st.View(ctx, func(r *store.ReadTx) error {
		ids = nil
		for _, item := range items {
			if item < 1 {
				continue
			}
			keys, kerr := w.src.Copies.ItemKeys(r, arr, uint64(item))
			if kerr != nil {
				return kerr
			}
			for _, k := range keys {
				ids = append(ids, k.AniListID)
			}
		}
		return nil
	})
	return ids, err
}
