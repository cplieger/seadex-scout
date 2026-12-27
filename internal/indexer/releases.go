package indexer

import (
	"bytes"
	"fmt"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Release is one served feed.items row as the Releases read lists it, its
// text raw as stored.
type Release struct {
	FirstSeen time.Time
	Key       string
	Title     string
	Size      int64
	AniListID int
	Best      bool
	// Radarr and Sonarr are the arrs whose copy of the entry the item is
	// for: Radarr a film's, Sonarr a series' or a film's twin.
	Radarr bool
	Sonarr bool
}

// Tracker is the tracker scope the release is from (nyaa, ab).
func (r *Release) Tracker() string { return scopeOfKey(r.Key) }

func releaseOf(it *journalItem) Release {
	return Release{
		FirstSeen: it.FirstSeen, Key: it.Key, Title: it.Title, Size: it.Size, AniListID: it.AniListID,
		Best:   it.DownloadVolumeFactor == dvfBest,
		Radarr: !it.NonFilm, Sonarr: it.NonFilm || it.SonarrTitle != "",
	}
}

// ReleaseQuery is one page of the Releases read. Before and After are
// by_first_seen keys, at most one of them: Before pages the matching items
// older than it, After those newer. Now is the feed window's clock.
type ReleaseQuery struct {
	Now    time.Time
	Before []byte
	After  []byte
	Limit  int
}

// ReleasePage is one page of matching releases, newest first. Newer and
// Older are its first and last row's by_first_seen keys, nil on an empty
// page; Total counts every matching release, Offset those newer than the
// page's first row.
type ReleasePage[T any] struct {
	Rows   []T
	Newer  []byte
	Older  []byte
	Total  int
	Offset int
}

// errMissingItem is a by_first_seen entry naming no feed.items row. Its
// text carries bolttable's ": table <name>," shape, which store.View reads
// to mark feed.items corrupt (store corruptTable).
var errMissingItem = fmt.Errorf("%w: table %s.%s, an index entry names no row", bolttable.ErrCorrupt, store.FeedItems.Namespace.Name, store.FeedItems.Name)

// Releases reads one page of the releases the feed serves at q.Now, newest
// first, in one scan of feed.items by first seen. match decides whether a
// release is listed and answers its row; total and offset count the same
// matches, so they agree with the pages. An index entry whose row is gone
// fails the read with bolttable.ErrCorrupt naming feed.items.
func Releases[T any](t *Tables, r *bolttable.ReadTx, q *ReleaseQuery, match func(*Release) (T, bool, error)) (ReleasePage[T], error) {
	p := releasePager[T]{q: q}
	err := t.byFirstSeen.Scan(r, bolttable.Range{Reverse: true}, func(ikey, key, _ []byte) (bool, error) {
		row, found, err := t.items.Get(r, key)
		if err != nil {
			return false, err
		}
		if !found {
			return false, errMissingItem
		}
		it := row.journalItem(string(key))
		if !it.servedAt(q.Now) {
			return true, nil
		}
		rel := releaseOf(&it)
		v, ok, err := match(&rel)
		if err != nil || !ok {
			return err == nil, err
		}
		p.add(v, ikey)
		return true, nil
	})
	if err != nil {
		return ReleasePage[T]{}, err
	}
	return p.result(), nil
}

// releasePager keeps the page of one Releases scan, newest first, and
// counts its total and offset.
type releasePager[T any] struct {
	q     *ReleaseQuery
	page  []keptRelease[T]
	out   ReleasePage[T]
	above int
}

type keptRelease[T any] struct {
	row T
	key []byte
}

// add counts the match v at ikey and keeps it when it falls on the page.
func (p *releasePager[T]) add(v T, ikey []byte) {
	p.out.Total++
	switch {
	case p.q.After != nil:
		// The page is the Limit matches nearest above After; a newer one
		// pushes the oldest kept out.
		if bytes.Compare(ikey, p.q.After) > 0 {
			p.above++
			if p.page = append(p.page, keptRelease[T]{v, ikey}); len(p.page) > p.q.Limit {
				p.page = p.page[1:]
			}
		}
	case p.q.Before != nil && bytes.Compare(ikey, p.q.Before) >= 0:
		p.out.Offset++
	case len(p.page) < p.q.Limit:
		p.page = append(p.page, keptRelease[T]{v, ikey})
	}
}

func (p *releasePager[T]) result() ReleasePage[T] {
	out := p.out
	if p.q.After != nil {
		out.Offset = p.above - len(p.page)
	}
	for _, k := range p.page {
		out.Rows = append(out.Rows, k.row)
	}
	if len(p.page) > 0 {
		out.Newer, out.Older = p.page[0].key, p.page[len(p.page)-1].key
	}
	return out
}
