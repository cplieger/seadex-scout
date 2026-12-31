package indexer

import (
	"maps"
	"sync"
	"time"
)

// Class is the arr a read came from, read from its categories and search
// type.
type Class string

// The classes: Sonarr reads TV, Radarr movies.
const (
	classTV     Class = "tv"
	classMovies Class = "movies"
)

// noticeKept is how long a refused request or a cut answer counts.
const noticeKept = 24 * time.Hour

// Facts are what the feed's requests told since the process started. They
// are never stored. A nil Facts keeps nothing; every method is safe for
// concurrent use.
type Facts struct {
	reads       map[Class]time.Time
	used        map[uint64]time.Time
	lastRefused time.Time
	lastCut     time.Time
	news        chan struct{}
	refused     int
	mu          sync.Mutex
}

// NewFacts returns the facts of a process that has answered no request.
func NewFacts() *Facts {
	return &Facts{reads: map[Class]time.Time{}, used: map[uint64]time.Time{}, news: make(chan struct{}, 1)}
}

func (f *Facts) update(fn func()) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

// News wakes whoever waits for the first use of a key and the first request
// with no known one, which somebody setting the feed up looks for. Every later
// one waits for the next look.
func (f *Facts) News() <-chan struct{} { return f.news }

func (f *Facts) first(first bool) {
	if first {
		select {
		case f.news <- struct{}{}:
		default:
		}
	}
}

// use notes that key id was presented at.
func (f *Facts) use(id uint64, at time.Time) {
	f.update(func() {
		f.first(f.used[id].IsZero())
		f.used[id] = later(f.used[id], at)
	})
}

// refuse notes a request with no known key at.
func (f *Facts) refuse(at time.Time) {
	f.update(func() {
		f.first(f.refused == 0)
		f.refused, f.lastRefused = f.refused+1, later(f.lastRefused, at)
	})
}

// read notes that c's arr got a feed at. A request of no class proves no arr
// reads.
func (f *Facts) read(c Class, at time.Time) {
	f.update(func() {
		if c != "" {
			f.reads[c] = later(f.reads[c], at)
		}
	})
}

// cut notes an answer that left items out at.
func (f *Facts) cut(at time.Time) {
	f.update(func() { f.lastCut = later(f.lastCut, at) })
}

// later is the later of two requests' times, which end in another order than
// they began.
func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// LastReads is each arr's last answered RSS check or search.
func (f *Facts) LastReads() (out map[Class]time.Time) {
	f.update(func() { out = maps.Clone(f.reads) })
	return out
}

// LastUses is when each feed key was last presented, by its id.
func (f *Facts) LastUses() (out map[uint64]time.Time) {
	f.update(func() { out = maps.Clone(f.used) })
	return out
}

// Refused is how many requests presented no known key, and when the last
// one did, zero with none.
func (f *Facts) Refused() (n int, last time.Time) {
	f.update(func() { n, last = f.refused, f.lastRefused })
	return n, last
}

// RefusedLately reports a request with no known key in the 24 hours before
// now, and CutLately an answer that left items out in them.
func (f *Facts) RefusedLately(now time.Time) (lately bool) {
	f.update(func() { lately = within(f.lastRefused, now) })
	return lately
}

// CutLately is RefusedLately for an answer that left items out.
func (f *Facts) CutLately(now time.Time) (lately bool) {
	f.update(func() { lately = within(f.lastCut, now) })
	return lately
}

func within(at, now time.Time) bool { return !at.IsZero() && now.Sub(at) < noticeKept }
