package inputs

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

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

// LibraryChange counts the titles that came, went and are not as they were.
type LibraryChange struct{ Added, Removed, Changed int }

// SumLibrary tells what changed of arr's titles since the last call, given items, the library
// a full check read. A title that this check could not read whole is held against its last
// whole reading by the next that can.
func (*Tables) SumLibrary(tx *store.Tx, arr string, items []library.Item) (c LibraryChange, err error) {
	type summed struct {
		digest string
		id     int
	}
	rows, err := store.All(tx.Read(), func(scan store.Scan) (s summed, err error) { return s, scan(&s.id, &s.digest) },
		"select id, digest from library_summed where arr = ?", arr)
	if err != nil {
		return c, err
	}
	before := make(map[int]string, len(rows))
	for _, r := range rows {
		before[r.id] = r.digest
	}
	ids := make([]int, len(items))
	for i := range items {
		it := &items[i]
		ids[i] = it.ArrID
		was, had := before[it.ArrID]
		is := was
		if it.ReadWhole() {
			body, merr := json.Marshal(it)
			if merr != nil {
				return c, merr
			}
			sum := sha256.Sum256(body)
			is = hex.EncodeToString(sum[:8])
		}
		switch {
		case !had:
			c.Added++
		case is == was:
			continue
		case was != "":
			c.Changed++
		}
		if _, err = tx.Exec("insert into library_summed (arr, id, digest) values (?, ?, ?) on conflict (arr, id) do update set digest = excluded.digest", arr, it.ArrID, is); err != nil {
			return c, err
		}
	}
	c.Removed = len(rows) + c.Added - len(ids)
	_, err = deleteAbsent(tx, nil, "delete from library_summed where arr = ? and id not in (select value from json_each(?))", ids, arr)
	return c, err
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

// MarkListed stores that arr's present address listed each of arr's stored
// items: only a full walk's save knows it.
func (*Tables) MarkListed(tx *store.Tx, arr string) error {
	_, err := tx.Exec("insert into library_reads (arr, id, read_at) select arr, id, 0 from library_items where arr = ? on conflict do nothing", arr)
	return err
}

// MarkRead stores that those of arr's items ids that arr's present address has
// listed were read whole by a read that began at.
func (*Tables) MarkRead(tx *store.Tx, arr string, ids []int, at time.Time) error {
	_, err := tx.Exec("update library_reads set read_at = ? where arr = ? and id in (select value from json_each(?))", store.MillisOf(at), arr, store.JSON(ids))
	return err
}

// ForgetReads forgets when arr's titles were read, for an arr whose address
// changed: whether what answers there is the same library, the next full check
// finds out.
func (*Tables) ForgetReads(tx *store.Tx, arr string) error {
	_, err := tx.Exec("delete from library_reads where arr = ?", arr)
	return err
}

// ReadTimes is when the last whole read of each of arr's stored items ids
// began, 1970 for one listed and never read whole; one that arr's present
// address has not listed (MarkListed) is left out.
func (*Tables) ReadTimes(r *store.ReadTx, arr string, ids []int) (map[int]time.Time, error) {
	type readTime struct {
		id int
		at store.Millis
	}
	rows, err := store.All(r, func(scan store.Scan) (t readTime, err error) {
		err = scan(&t.id, &t.at)
		return t, err
	}, "select id, read_at from library_reads where arr = ? and id in (select value from json_each(?))", arr, store.JSON(ids))
	out := make(map[int]time.Time, len(rows))
	for _, t := range rows {
		out[t.id] = t.at.Time()
	}
	return out, err
}

// SameItem reports whether a and b store as the same library row.
func SameItem(a, b *library.Item) bool {
	ja, erra := json.Marshal(a)
	jb, errb := json.Marshal(b)
	return erra == nil && errb == nil && bytes.Equal(ja, jb)
}
