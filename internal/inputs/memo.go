package inputs

import (
	"fmt"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Memo reads the stored AniList title fallback memo.
func (t *Tables) Memo(r *bolttable.ReadTx) (match.Memo, error) {
	var m match.Memo
	err := t.memo.Scan(r, bolttable.Range{}, func(id uint64, row *memoRow) (bool, error) {
		if m.Entries == nil {
			m.Entries = map[int]match.MemoEntry{}
		}
		e := match.MemoEntry{Expiry: timeOf(row.Expiry), Format: row.Format, Year: row.Year, NotFound: row.NotFound}
		for _, ti := range row.Titles {
			e.Titles = append(e.Titles, ti.Title)
		}
		m.Entries[idOf(id)] = e
		return true, nil
	})
	return m, err
}

// ReplaceMemo stores m: entries it no longer holds are deleted.
func (t *Tables) ReplaceMemo(tx *store.Tx, m *match.Memo) error {
	for id, e := range m.Entries {
		if id <= 0 {
			return fmt.Errorf("inputs: memo entry with AniList id %d", id)
		}
		row := memoRow{Format: e.Format, Expiry: millisOf(e.Expiry), Year: e.Year, NotFound: e.NotFound}
		for i, title := range e.Titles {
			row.Titles = append(row.Titles, titleAt{Title: title, Pos: i})
		}
		if err := t.memo.Put(tx.Tx, keyOf(id), &row); err != nil {
			return err
		}
	}
	_, err := deleteAbsent(tx, t.memo, &bolttable.Range{}, func(id uint64) bool {
		_, ok := m.Entries[idOf(id)]
		return ok
	})
	return err
}
