package inputs

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/store"
)

var (
	itemTopics    = []string{store.TopicEntry}
	libraryTopics = []string{store.TopicArrTags, store.TopicUpstream}
)

// Library reads arr's stored items, ascending by arr item id.
func (*Tables) Library(r *store.ReadTx, arr string) ([]library.Item, error) {
	return store.All(r, store.Body[library.Item], "select body from library_items where arr = ? order by id", arr)
}

// LibraryTags reads arr's tag labels as the last walk that read them
// returned them; found is false before a walk of arr was stored.
func (*Tables) LibraryTags(r *store.ReadTx, arr string) (labels []string, found bool, err error) {
	return store.One(r, store.Body[[]string], "select tags from libraries where arr = ?", arr)
}

// ReplaceLibrary stores arr's whole list as returned: its items absent from
// items are deleted. Every item's Arr must be arr.
func (t *Tables) ReplaceLibrary(tx *store.Tx, arr string, items []library.Item) error {
	ids := make([]int, len(items))
	for i := range items {
		if items[i].Arr != arr {
			return fmt.Errorf("inputs: %s library holds item %s/%d", arr, items[i].Arr, items[i].ArrID)
		}
		if err := t.PutLibraryItem(tx, &items[i]); err != nil {
			return err
		}
		ids[i] = items[i].ArrID
	}
	if _, err := deleteAbsent(tx, itemTopics,
		"delete from library_items where arr = ? and id not in (select value from json_each(?))", ids, arr); err != nil {
		return err
	}
	_, err := tx.ExecFor(libraryTopics, "insert into libraries (arr) values (?) on conflict do nothing", arr)
	return err
}

// ReplaceArrTags stores labels as arr's tag list.
func (*Tables) ReplaceArrTags(tx *store.Tx, arr string, labels []string) error {
	if labels == nil {
		labels = []string{}
	}
	_, err := tx.ExecFor(libraryTopics, `insert into libraries (arr, tags) values (?, ?)
		on conflict (arr) do update set tags = excluded.tags where tags <> excluded.tags`, arr, store.JSON(labels))
	return err
}

// LibraryItem reads arr's stored item id; found is false when none is stored.
func (*Tables) LibraryItem(r *store.ReadTx, arr string, id int) (it library.Item, found bool, err error) {
	return store.One(r, store.Body[library.Item], "select body from library_items where arr = ? and id = ?", arr, id)
}

// PutLibraryItem stores it as its arr's item, keeping the arr's other items.
func (*Tables) PutLibraryItem(tx *store.Tx, it *library.Item) error {
	_, err := tx.ExecFor(itemTopics, `insert into library_items (arr, id, body) values (?, ?, ?)
		on conflict (arr, id) do update set body = excluded.body where body <> excluded.body`, it.Arr, it.ArrID, store.JSON(it))
	return err
}

// DeleteLibraryItem deletes arr's stored item id, keeping the arr's other
// items; it reports whether one was stored.
func (*Tables) DeleteLibraryItem(tx *store.Tx, arr string, id int) (bool, error) {
	n, err := tx.ExecFor(itemTopics, "delete from library_items where arr = ? and id = ?", arr, id)
	return n > 0, err
}

// SameItem reports whether a and b store as the same library row.
func SameItem(a, b *library.Item) bool {
	ja, erra := json.Marshal(a)
	jb, errb := json.Marshal(b)
	return erra == nil && errb == nil && bytes.Equal(ja, jb)
}
