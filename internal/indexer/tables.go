package indexer

import (
	"encoding/binary"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/cplieger/seadex-scout/internal/store"
)

// Tables is the one writer of the feed's tables and its announcement ledger.
type Tables struct{}

// firstSeenKey is an item's place in the Releases read: its first-seen time
// big-endian, then its item key, so two items first seen in one instant sort
// apart and a page cursor names exactly one row.
func firstSeenKey(it *journalItem) []byte {
	return append(binary.BigEndian.AppendUint64(nil, uint64(it.FirstSeen.UnixMilli())), it.Key...)
}

const selectItems = "select item, first_seen_at, body from feed_items "

func scanItem(scan store.Scan) (it journalItem, err error) {
	var key string
	var first store.Millis
	err = scan(&key, &first, store.JSON(&it))
	it.Key, it.FirstSeen = key, first.Time()
	return it, err
}

// load reads the previous pass's state. An empty ledger is the baseline: a
// first boot, or a store whose feed was reset.
func (t *Tables) load(r *store.ReadTx) (feedState, error) {
	gen, err := t.generation(r)
	if err != nil {
		return feedState{}, err
	}
	known, err := store.All(r, store.Column[string], "select identity from feed_ledger")
	if err != nil || len(known) == 0 {
		return feedState{gen: gen, baseline: true}, err
	}
	st := feedState{gen: gen, owners: map[string][]ownedRelease{}, published: make(map[string]bool, len(known))}
	for _, id := range known {
		st.published[id] = true
	}
	err = store.Each(r, func(scan store.Scan) error {
		var id string
		var releases []ownedRelease
		scanErr := scan(&id, store.JSON(&releases))
		st.owners[id] = releases
		return scanErr
	}, "select cast(al_id as text), body from feed_owners")
	if err != nil {
		return feedState{}, err
	}
	if st.titles, err = pairs(r, "select item, title from feed_titles"); err != nil {
		return feedState{}, err
	}
	if st.cursor, err = store.Value[string](r, "select harvest_cursor from feed_state"); err != nil {
		return feedState{}, err
	}
	items, err := store.All(r, scanItem, selectItems+"order by place")
	for i := range items {
		if scopeOfKey(items[i].Key) == upstreamAB {
			st.abFeed = append(st.abFeed, items[i])
		} else {
			st.nyaaFeed = append(st.nyaaFeed, items[i])
		}
	}
	return st, err
}

// pairs reads a query of two text columns as a map.
func pairs(r *store.ReadTx, query string) (map[string]string, error) {
	out := map[string]string{}
	err := store.Each(r, func(scan store.Scan) error {
		var k, v string
		err := scan(&k, &v)
		out[k] = v
		return err
	}, query)
	return out, err
}

// generation numbers the feed r holds, 0 before the first.
func (*Tables) generation(r *store.ReadTx) (uint64, error) {
	return store.Value[uint64](r, "select generation from feed_state")
}

// writeItems makes the stored items the journal's and reports whether any
// changed.
func (p *Publication) writeItems(tx *store.Tx) (bool, error) {
	changed := false
	keys := make([]string, 0, len(p.snap.NyaaFeed)+len(p.snap.ABFeed))
	for _, feed := range [][]journalItem{p.snap.NyaaFeed, p.snap.ABFeed} {
		for i := range feed {
			it := &feed[i]
			keys = append(keys, it.Key)
			n, err := tx.Exec(`insert into feed_items (item, first_seen_at, place, body) values (?, ?, ?, ?)
				on conflict (item) do update set first_seen_at = excluded.first_seen_at, place = excluded.place, body = excluded.body
				where (first_seen_at, place, body) <> (excluded.first_seen_at, excluded.place, excluded.body)`,
				it.Key, store.MillisOf(it.FirstSeen), i, store.JSON(it))
			if err != nil {
				return false, err
			}
			changed = changed || n > 0
		}
	}
	slices.Sort(keys)
	if len(slices.Compact(slices.Clone(keys))) != len(keys) {
		return false, fmt.Errorf("the feed journal holds one of its %d keys twice", len(keys))
	}
	n, err := tx.Exec("delete from feed_items where item not in (select value from json_each(?))", store.JSON(keys))
	return changed || n > 0, err
}

// writeOwners makes the stored entries' releases the pass's and reports
// whether any changed.
func (p *Publication) writeOwners(tx *store.Tx) (bool, error) {
	want := make(map[string]string, len(p.snap.Owners))
	for id, releases := range p.snap.Owners {
		text, err := store.Text(releases)
		if err != nil {
			return false, err
		}
		want[id] = text
	}
	have, err := pairs(tx.Read(), "select cast(al_id as text), body from feed_owners")
	if err != nil {
		return false, err
	}
	put := func(id, body string) error {
		n, err := strconv.Atoi(id)
		if err != nil {
			return fmt.Errorf("feed owner key %q: %w", id, err)
		}
		_, err = tx.Exec("insert into feed_owners (al_id, body) values (?, ?) on conflict (al_id) do update set body = excluded.body", n, body)
		return err
	}
	return replace(tx, have, want, put, "delete from feed_owners where al_id in (select cast(value as integer) from json_each(?))")
}

func (p *Publication) writeTitles(tx *store.Tx) error {
	have, err := pairs(tx.Read(), "select item, title from feed_titles")
	if err != nil {
		return err
	}
	_, err = replace(tx, have, p.snap.Titles, func(item, title string) error {
		_, putErr := tx.Exec("insert into feed_titles (item, title) values (?, ?) on conflict (item) do update set title = excluded.title", item, title)
		return putErr
	}, "delete from feed_titles where item in (select value from json_each(?))")
	return err
}

// replace turns the stored rows have into want: put writes each new or
// changed one, and drop, over a JSON list of keys, deletes the others. It
// reports whether it changed any.
func replace[K, V comparable](tx *store.Tx, have, want map[K]V, put func(K, V) error, drop string) (bool, error) {
	changed := false
	for k, v := range want {
		if old, ok := have[k]; ok && old == v {
			continue
		}
		changed = true
		if err := put(k, v); err != nil {
			return false, err
		}
	}
	maps.DeleteFunc(have, func(k K, _ V) bool { _, ok := want[k]; return ok })
	if len(have) == 0 {
		return changed, nil
	}
	_, err := tx.Exec(drop, store.JSON(slices.Collect(maps.Keys(have))))
	return true, err
}

// writeOffers writes every offering the pass decided and deletes each stored
// one of a scope that is off, or of a release it did not decide that no stored
// copy names, so a copy naming a release SeaDex dropped keeps the last
// offering.
func (p *Publication) writeOffers(tx *store.Tx) error {
	have := map[offerKey]ReleaseOffer{}
	err := store.Each(tx.Read(), func(scan store.Scan) error {
		var k offerKey
		var o ReleaseOffer
		err := scan(&k.item, &k.arr, &o.Title, &o.Withheld, &o.Category)
		have[k] = o
		return err
	}, "select item, arr, title, withheld, category from feed_offers")
	if err != nil {
		return err
	}
	want := p.offered
	changed := false
	for k, o := range want {
		if old, ok := have[k]; ok && old == o {
			continue
		}
		changed = true
		if _, err = tx.Exec(`insert into feed_offers (item, arr, title, withheld, category) values (?, ?, ?, ?, ?)
			on conflict (item, arr) do update set title = excluded.title, withheld = excluded.withheld, category = excluded.category`,
			k.item, k.arr, o.Title, string(o.Withheld), o.Category); err != nil {
			return err
		}
	}
	off, gone := []string{}, []string{}
	for k := range have {
		if _, ok := want[k]; ok {
			continue
		}
		if p.info.Switches.On(scopeOfKey(k.item)) {
			gone = append(gone, k.item)
		} else {
			off = append(off, k.item)
		}
	}
	n, err := tx.Exec(`delete from feed_offers where item in (select value from json_each(?))
		or item in (select value from json_each(?)) and item not in (select item from copy_items)`, store.JSON(off), store.JSON(gone))
	if changed || n > 0 {
		tx.Changed(store.TopicCopy)
	}
	return err
}

// writeLedger adds every identity the pass recorded that the ledger lacks,
// then deletes the ones gone reports.
func (p *Publication) writeLedger(tx *store.Tx, gone Pruner) error {
	ids := map[bool][]string{}
	for id := range p.published {
		forfeited := p.baseline || p.forfeited[id]
		ids[forfeited] = append(ids[forfeited], id)
	}
	for forfeited, list := range ids {
		if _, err := tx.Exec(`insert into feed_ledger (identity, published_at, forfeited)
			select value, ?, ? from json_each(?) where true on conflict do nothing`, store.MillisOf(p.now), forfeited, store.JSON(list)); err != nil {
			return err
		}
	}
	if gone == nil {
		return nil
	}
	known, err := store.All(tx.Read(), store.Column[string], "select identity from feed_ledger")
	if err != nil {
		return err
	}
	known = slices.DeleteFunc(known, func(id string) bool { return !gone.Has(id) })
	if len(known) == 0 {
		return nil
	}
	_, err = tx.Exec("delete from feed_ledger where identity in (select value from json_each(?))", store.JSON(known))
	return err
}

// Offering is the offering to arr's copies of the release whose feed key is
// key, as the last feed pass that decided it wrote it; found is false when
// none did.
func (*Tables) Offering(r *store.ReadTx, key, arr string) (ReleaseOffer, bool, error) {
	return store.One(r, func(scan store.Scan) (o ReleaseOffer, err error) {
		err = scan(&o.Title, &o.Withheld, &o.Category)
		return o, err
	}, "select title, withheld, category from feed_offers where item = ? and arr = ?", key, arr)
}

// Grabbed is what an arr's grabbed history record says of its release.
type Grabbed struct {
	GUID    string
	InfoURL string
	Title   string
	Sonarr  bool
}

// GrabItem is the feed key of the release g names when the arr took it from
// this feed, "" otherwise. The guid must be the item's, or on Sonarr its
// twin's, and the record must carry a mark only this feed serves: the twin's
// guid, or the item's SeaDex entry page as its info URL, which the RSS
// item's comments link sets. A record with no guid matches by that entry
// page and the title served.
func (*Tables) GrabItem(r *store.ReadTx, g *Grabbed) (string, error) {
	if g.GUID == "" {
		if g.InfoURL == "" || g.Title == "" {
			return "", nil
		}
		return store.Value[string](r, `select item from feed_items where body ->> 'info_url' = ?1
			and (body ->> 'title' = ?2 or (?3 and body ->> 'sonarr_title' = ?2)) limit 1`, g.InfoURL, g.Title, g.Sonarr)
	}
	key := trackerKeyFromURL(g.GUID)
	it, found, err := store.One(r, scanItem, selectItems+"where item = ?", key)
	if err != nil || !found {
		return "", err
	}
	twin := g.Sonarr && it.SonarrGUID != "" && g.GUID == it.SonarrGUID
	if twin || (g.GUID == it.GUID && it.InfoURL != "" && g.InfoURL == it.InfoURL) {
		return key, nil
	}
	return "", nil
}
