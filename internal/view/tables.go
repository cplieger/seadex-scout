package view

import (
	"encoding/json"
	"errors"
	"log/slog"
	"slices"

	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Tables is the one writer of the copies.
type Tables struct{}

// selectCopies reads each copy with what the feed offers its app for each
// feed item the copy names, by item.
const selectCopies = `select c.al_id, c.arr, c.body, (
		select json_group_object(o.item, json_object('Title', o.title, 'Withheld', o.withheld, 'Category', o.category))
		from copy_items i join feed_offers o on o.item = i.item and o.arr = i.arr
		where i.al_id = c.al_id and i.arr = c.arr)
	from copies c `

const inKeyOrder = " order by c.al_id, c.arr"

// each calls fn for each copy of query, a selectCopies, until it returns
// false.
func each(r *store.ReadTx, fn func(Key, *Copy) bool, query string, args ...any) error {
	err := store.Each(r, func(scan store.Scan) error {
		var k Key
		var row copyRow
		var offers map[string]FeedOffering
		if err := scan(&k.AniListID, &k.Arr, store.JSON(&row), store.JSON(&offers)); err != nil {
			return err
		}
		c := copyOf(&row)
		for _, rel := range c.Judged.Releases {
			if o, ok := offers[rel.Item]; ok {
				o.Release, o.Item = rel.Release, rel.Item
				c.Judged.Feed = append(c.Judged.Feed, o)
			}
		}
		if !fn(k, &c) {
			return errEnough
		}
		return nil
	}, query, args...)
	if errors.Is(err, errEnough) {
		return nil
	}
	return err
}

// Each calls fn for every copy in key order until fn returns false.
func (*Tables) Each(r *store.ReadTx, fn func(Key, *Copy) bool) error {
	return each(r, fn, selectCopies+inKeyOrder)
}

// Entry returns the copies of one AniList id.
func (*Tables) Entry(r *store.ReadTx, aniListID int) (map[Key]Copy, error) {
	out := map[Key]Copy{}
	err := each(r, func(k Key, c *Copy) bool {
		out[k] = *c
		return true
	}, selectCopies+"where c.al_id = ?"+inKeyOrder, aniListID)
	return out, err
}

// Get reads k's row.
func (*Tables) Get(r *store.ReadTx, k Key) (out Copy, found bool, err error) {
	err = each(r, func(_ Key, c *Copy) bool {
		out, found = *c, true
		return true
	}, selectCopies+"where c.al_id = ? and c.arr = ?", k.AniListID, k.Arr)
	return out, found, err
}

// row reads k's stored row and its text.
func (*Tables) row(r *store.ReadTx, k Key) (row copyRow, text string, found bool, err error) {
	text, found, err = store.One(r, store.Column[string], "select body from copies where al_id = ? and arr = ?", k.AniListID, k.Arr)
	if err == nil && found {
		err = json.Unmarshal([]byte(text), &row)
	}
	return row, text, found, err
}

// Put writes next as k's row and sets its state fields by the stored row: an
// equal row writes nothing, and a kept row stays as it was written.
func (t *Tables) Put(tx *store.Tx, k Key, next *Copy, o PutOptions) (Change, error) {
	if err := validKey(k); err != nil {
		return Change{}, err
	}
	row, err := rowOf(next)
	if err != nil {
		return Change{}, err
	}
	old, oldText, found, err := t.row(tx.Read(), k)
	if err != nil {
		return Change{}, err
	}
	var ch Change
	if found && old.Shape == ShapeKept && row.Shape == ShapeKept {
		row = old
	}
	row.Judged.canonicalize()
	if ch.StateChanged, err = stamp(tx, &row, &old, found, o); err != nil {
		return Change{}, err
	}
	row.Version = old.Version
	same, err := json.Marshal(&row)
	if err != nil || found && string(same) == oldText {
		return ch, err
	}
	row.Version++
	if err := t.write(tx, k, &row); err != nil {
		return Change{}, err
	}
	ch.Wrote = true
	if ch.StateChanged && !o.Baseline {
		stateLine(tx, k, &row)
	}
	return ch, nil
}

// write stores row as k's and the feed items its releases are.
func (*Tables) write(tx *store.Tx, k Key, row *copyRow) error {
	if _, err := tx.Exec(`insert into copies (al_id, arr, item, body) values (?, ?, ?, ?)
		on conflict (al_id, arr) do update set item = excluded.item, body = excluded.body`,
		k.AniListID, k.Arr, row.Item, store.JSON(row)); err != nil {
		return err
	}
	tx.Changed(store.TopicCopy, store.TopicDismissal)
	items := []string{}
	for i := range row.Judged.Releases {
		if item := row.Judged.Releases[i].Item; item != "" && !slices.Contains(items, item) {
			items = append(items, item)
		}
	}
	if _, err := tx.Exec("delete from copy_items where al_id = ? and arr = ? and item not in (select value from json_each(?))",
		k.AniListID, k.Arr, store.JSON(items)); err != nil {
		return err
	}
	_, err := tx.Exec("insert into copy_items (item, al_id, arr) select value, ?, ? from json_each(?) where true on conflict do nothing",
		k.AniListID, k.Arr, store.JSON(items))
	return err
}

// Delete deletes k's row.
func (t *Tables) Delete(tx *store.Tx, k Key) (Change, error) {
	old, _, found, err := t.row(tx.Read(), k)
	if err != nil || !found {
		return Change{}, err
	}
	if _, err := tx.ExecFor([]string{store.TopicCopy, store.TopicDismissal}, "delete from copies where al_id = ? and arr = ?", k.AniListID, k.Arr); err != nil {
		return Change{}, err
	}
	tx.Line(slog.LevelInfo, "copy removed", "al_id", k.AniListID, "arr", logattr.Text(k.Arr), "title", logattr.Text(old.Title))
	return Change{Wrote: true}, nil
}

// Empty reports whether the view holds no copy.
func (*Tables) Empty(r *store.ReadTx) (bool, error) {
	return store.Value[bool](r, "select not exists (select 1 from copies)")
}

// Meta reads what the copies were last judged from, zero before the first
// publish.
func (*Tables) Meta(r *store.ReadTx) (Meta, error) {
	row, _, err := store.One(r, store.Body[metaRow], "select body from view_inputs")
	return Meta(row), err
}

// PutMeta writes m when it changed.
func (*Tables) PutMeta(tx *store.Tx, m *Meta) error {
	_, err := tx.ExecFor([]string{store.TopicSettings}, `insert into view_inputs (id, body) values (1, ?)
		on conflict (id) do update set body = excluded.body where body <> excluded.body`,
		store.JSON(metaRow(*m)))
	return err
}

// ItemKeys is the key of each copy whose row names that arr item, in key
// order.
func (*Tables) ItemKeys(r *store.ReadTx, arr string, item uint64) ([]Key, error) {
	return store.All(r, scanKey, "select al_id, arr from copies where arr = ? and item = ? and item > 0 order by al_id", arr, item)
}

// NamesFeedItem reports whether a stored copy has a release naming the feed
// item key.
func (*Tables) NamesFeedItem(r *store.ReadTx, key string) (bool, error) {
	return store.Value[bool](r, "select exists (select 1 from copy_items where item = ?)", key)
}

func scanKey(scan store.Scan) (k Key, err error) {
	err = scan(&k.AniListID, &k.Arr)
	return k, err
}

var errEnough = errors.New("view: enough copies read")
