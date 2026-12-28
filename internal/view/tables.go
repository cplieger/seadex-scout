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

// selectCopies reads copies with their offerings: one row per release the
// feed has an offering of, or one with none.
const selectCopies = `select c.al_id, c.arr, c.body, coalesce(o.item, ''), coalesce(o.title, ''), coalesce(o.withheld, ''), coalesce(o.category, 0)
	from copies c
	left join copy_items i on i.al_id = c.al_id and i.arr = c.arr
	left join feed_offers o on o.item = i.item and o.arr = c.arr `

const inKeyOrder = " order by c.al_id, c.arr, o.item"

// each calls fn for each copy of query, a selectCopies in key order, until
// it returns false.
func each(r *store.ReadTx, fn func(Key, *Copy) bool, query string, args ...any) error {
	var key Key
	var text string
	var offers map[string]FeedOffering
	flush := func() (bool, error) {
		if key == (Key{}) {
			return true, nil
		}
		var row copyRow
		if err := json.Unmarshal([]byte(text), &row); err != nil {
			return false, err
		}
		c := copyOf(&row)
		for i := range c.Judged.Releases {
			rel := &c.Judged.Releases[i]
			if o, ok := offers[rel.Item]; ok {
				o.Release = rel.Release
				c.Judged.Feed = append(c.Judged.Feed, o)
			}
		}
		return fn(key, &c), nil
	}
	err := store.Each(r, func(scan store.Scan) error {
		var k Key
		var body string
		var o FeedOffering
		if err := scan(&k.AniListID, &k.Arr, &body, &o.Item, &o.Title, &o.Withheld, &o.Category); err != nil {
			return err
		}
		if k != key {
			if more, err := flush(); err != nil || !more {
				key = Key{}
				return errors.Join(err, errEnough)
			}
			key, text, offers = k, body, map[string]FeedOffering{}
		}
		if o.Item != "" {
			offers[o.Item] = o
		}
		return nil
	}, query, args...)
	switch {
	case err == errEnough: //nolint:errorlint // returned as it is
		return nil
	case err != nil:
		return err
	}
	_, err = flush()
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
	}, selectCopies+"where c.al_id = ? and c.arr = ?"+inKeyOrder, k.AniListID, k.Arr)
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
	return Meta{Parts: row.Parts, Build: row.Build, Overrides: row.Overrides}, err
}

// PutMeta writes m when it changed.
func (*Tables) PutMeta(tx *store.Tx, m *Meta) error {
	_, err := tx.ExecFor([]string{store.TopicSettings}, `insert into view_inputs (id, body) values (1, ?)
		on conflict (id) do update set body = excluded.body where body <> excluded.body`,
		store.JSON(metaRow{Parts: m.Parts, Build: m.Build, Overrides: m.Overrides}))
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
