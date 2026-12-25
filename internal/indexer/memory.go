package indexer

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/bolttable/v2"
)

// Memory is the feed's part of the app's store.
//
// What was told and what stands in the feed belong together: with the list of
// told releases lost, everything SeaDex lists would be offered again as new.
// They are in one group that is kept as a whole. The search index and the
// trackers' answers can be worked out again, so an update may empty them; the
// feed then says that it is not ready.
type Memory struct {
	items   *bolttable.Table[string, journalItem] // by tracker key
	told    *bolttable.Table[string, mark]        // by identity signal, for good
	begun   *bolttable.Table[string, mark]        // one record: when the feed began
	owners  *bolttable.Table[int64, listings]     // by AniList id
	answers *bolttable.Table[string, trackerAnswer]
}

// mark is a moment something happened.
type mark struct {
	At time.Time `json:"at"`
}

// listings is what one entry of SeaDex contributes to the search index.
type listings struct {
	Releases []ownedRelease `json:"releases"`
}

const theFeed = "feed" // the one record of begun

// Define puts the feed's tables into the app's store. kept keeps its records
// in every update and copy, fetched may be emptied.
func Define(kept, fetched *bolttable.Namespace) (*Memory, error) {
	m := &Memory{}
	var errs [5]error
	m.items, errs[0] = table[string, journalItem](kept, "feed_items", bolttable.StringKey{})
	m.told, errs[1] = table[string, mark](kept, "feed_told", bolttable.StringKey{})
	m.begun, errs[2] = table[string, mark](kept, "feed_begun", bolttable.StringKey{})
	m.owners, errs[3] = table[int64, listings](fetched, "feed_owners", bolttable.Int64Key{})
	m.answers, errs[4] = table[string, trackerAnswer](fetched, "feed_answers", bolttable.StringKey{})
	return m, cmp.Or(errs[:]...)
}

func table[K, V any](ns *bolttable.Namespace, name string, key bolttable.KeyCodec[K]) (*bolttable.Table[K, V], error) {
	return bolttable.DefineTable(ns, name, key, bolttable.JSON[V](), bolttable.TableOptions{ID: "scout." + name})
}

// load reads the whole feed as the last save left it. A feed that never began
// is one whose baseline is still to come.
func (m *Memory) load(r *bolttable.ReadTx) (snapshot, error) {
	s := snapshot{Owners: map[string][]ownedRelease{}, Published: map[string]bool{}, Answers: map[string]trackerAnswer{}}
	_, begun, err := m.begun.Get(r, theFeed)
	if err != nil {
		return s, err
	}
	s.Baseline = !begun
	err = cmp.Or(
		each(r, m.items, func(_ string, it *journalItem) {
			if scopeOfKey(it.Key) == upstreamAB {
				s.ABFeed = append(s.ABFeed, *it)
			} else {
				s.NyaaFeed = append(s.NyaaFeed, *it)
			}
		}),
		each(r, m.told, func(id string, _ *mark) { s.Published[id] = true }),
		each(r, m.owners, func(id int64, l *listings) {
			for i := range l.Releases {
				l.Releases[i].dropUnapprovedTitles()
			}
			s.Owners[ownerKey(int(id))] = l.Releases
		}),
		each(r, m.answers, func(key string, a *trackerAnswer) { s.Answers[key] = *a }),
	)
	s.NyaaFeed, s.ABFeed = sortFeed(s.NyaaFeed), sortFeed(s.ABFeed)
	return s, err
}

func each[K, V any](r *bolttable.ReadTx, t *bolttable.Table[K, V], fn func(K, *V)) error {
	return t.Scan(r, bolttable.Range{}, func(k K, v *V) (bool, error) {
		fn(k, v)
		return true, nil
	})
}

// save writes s in place of the feed before it. told are the releases told
// since; that list only grows.
func (m *Memory) save(tx *bolttable.Tx, s *snapshot, told map[string]bool, now time.Time) error {
	at := mark{At: now.UTC()}
	if s.Baseline {
		if err := m.begun.Put(tx, theFeed, &at); err != nil {
			return err
		}
	}
	for _, id := range slices.Sorted(maps.Keys(told)) {
		if s.Published[id] {
			continue
		}
		if err := m.told.Put(tx, id, &at); err != nil {
			return err
		}
	}
	items := make(map[string]journalItem, len(s.NyaaFeed)+len(s.ABFeed))
	for _, feed := range [][]journalItem{s.NyaaFeed, s.ABFeed} {
		for i := range feed {
			it := feed[i]
			it.DownloadURL = "" // made when it is served; AnimeBytes' holds the passkey
			items[it.Key] = it
		}
	}
	owners := make(map[int64]listings, len(s.Owners))
	for id, releases := range s.Owners {
		owners[int64(ownerAniListID(id))] = listings{Releases: releases}
	}
	return cmp.Or(replace(tx, m.items, items), replace(tx, m.owners, owners), replace(tx, m.answers, s.Answers))
}

// replace makes rows the whole content of t.
func replace[K cmp.Ordered, V any](tx *bolttable.Tx, t *bolttable.Table[K, V], rows map[K]V) error {
	var gone []K
	if err := each(tx.Read(), t, func(k K, _ *V) {
		if _, stays := rows[k]; !stays {
			gone = append(gone, k)
		}
	}); err != nil {
		return err
	}
	for _, k := range gone {
		if _, err := t.Delete(tx, k); err != nil {
			return err
		}
	}
	for _, k := range slices.Sorted(maps.Keys(rows)) {
		v := rows[k]
		if err := t.Put(tx, k, &v); err != nil {
			return err
		}
	}
	return nil
}

// snapshot is the whole feed at one moment.
type snapshot struct {
	// Owners is the search index: what each entry of SeaDex lists, by ownerKey.
	Owners map[string][]ownedRelease
	// Published is every release ever told, by its identity signals.
	Published map[string]bool
	// Answers is what the trackers said, by tracker key.
	Answers map[string]trackerAnswer
	// NyaaFeed and ABFeed are the two feeds, the newest first.
	NyaaFeed, ABFeed []journalItem
	// Baseline: the feed never began. All that SeaDex lists now counts as told.
	Baseline bool
}

// Renewal is a feed worked out anew and not yet saved.
type Renewal struct {
	w    *FeedWriter
	snap snapshot
	told map[string]bool
	log  func()
}

// Save writes the renewal inside tx. The feed serves it once tx is on the
// disk, and never otherwise.
func (r *Renewal) Save(tx *bolttable.Tx) error {
	if err := r.w.memory.save(tx, &r.snap, r.told, r.w.now()); err != nil {
		return err
	}
	return tx.AfterCommit(func(context.Context) {
		if r.w.cache != nil {
			r.w.cache.publish(&r.snap)
		}
		r.log()
	})
}
