package indexer

import (
	"sync/atomic"
	"time"
)

// Snapshot is one immutable served feed: what the publish that built it
// committed, numbered by its generation.
type Snapshot struct {
	cur  curation
	snap snapshot
	gen  uint64
}

// Generation is the feed.generations id of the publish that built s.
func (s *Snapshot) Generation() uint64 { return s.gen }

// Served counts the items scope's journal serves at now: first seen inside
// the feed's window, the count each run row and generation records. An
// AnimeBytes item is also linked under the request's passkey (feedFor). A
// scope the feed has no tree for serves none.
func (s *Snapshot) Served(scope string, now time.Time) int {
	switch scope {
	case upstreamNyaa:
		return servedCount(s.snap.NyaaFeed, now)
	case upstreamAB:
		return servedCount(s.snap.ABFeed, now)
	}
	return 0
}

// Feed holds the snapshot the Torznab handler serves.
type Feed struct {
	cur atomic.Pointer[Snapshot]
}

// Swap installs next unless the serving snapshot's generation is at least
// next's, so a late or repeated swap never regresses the feed. A nil next
// is ignored.
func (f *Feed) Swap(next *Snapshot) {
	if next == nil {
		return
	}
	for {
		cur := f.cur.Load()
		if cur != nil && cur.gen >= next.gen {
			return
		}
		if f.cur.CompareAndSwap(cur, next) {
			return
		}
	}
}

// Current returns the serving snapshot, nil before the first install.
func (f *Feed) Current() *Snapshot { return f.cur.Load() }

// unavailable reports whether no snapshot is installed to serve.
func (ix *Indexer) unavailable() bool {
	return ix.feed == nil || ix.feed.Current() == nil
}

// curation is the serving snapshot's search index.
func (ix *Indexer) curation() curation {
	if s := ix.current(); s != nil {
		return s.cur
	}
	return curation{}
}

// journal is the serving snapshot's journal for a tracker scope. Callers
// only read it: a snapshot is never mutated once swapped in.
func (ix *Indexer) journal(scope string) []journalItem {
	s := ix.current()
	if s == nil {
		return nil
	}
	switch scope {
	case upstreamNyaa:
		return s.snap.NyaaFeed
	case upstreamAB:
		return s.snap.ABFeed
	}
	return nil
}

func (ix *Indexer) current() *Snapshot {
	if ix.feed == nil {
		return nil
	}
	return ix.feed.Current()
}
