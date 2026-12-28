package inputs

import (
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Memo reads the stored AniList title fallback memo.
func (*Tables) Memo(r *store.ReadTx) (match.Memo, error) {
	var m match.Memo
	err := store.Each(r, func(scan store.Scan) error {
		var id int
		var e match.MemoEntry
		if err := scan(&id, store.JSON(&e)); err != nil {
			return err
		}
		if m.Entries == nil {
			m.Entries = map[int]match.MemoEntry{}
		}
		m.Entries[id] = e
		return nil
	}, "select al_id, body from anilist_memo")
	return m, err
}

// ReplaceMemo stores m: entries it no longer holds are deleted.
func (*Tables) ReplaceMemo(tx *store.Tx, m *match.Memo) error {
	ids := make([]int, 0, len(m.Entries))
	for id := range m.Entries {
		ids = append(ids, id)
		if _, err := tx.Exec(`insert into anilist_memo (al_id, body) values (?, ?)
			on conflict (al_id) do update set body = excluded.body where body <> excluded.body`, id, store.JSON(m.Entries[id])); err != nil {
			return err
		}
	}
	_, err := deleteAbsent(tx, nil, "delete from anilist_memo where al_id not in (select value from json_each(?))", ids)
	return err
}
