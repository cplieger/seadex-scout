package passes

import (
	"sync"
	"time"
)

// CadenceSource is the one holder of the live cadence: RunTimer and
// Executor.Deadline read it, and a settings save stores into it. Safe for
// concurrent use.
type CadenceSource struct {
	// signal is closed and replaced on each change, waking every waiter.
	signal  chan struct{}
	changed time.Time
	mu      sync.Mutex
	cadence Cadence
}

// NewCadenceSource holds c, last changed at changed (zero if never), until
// the first Store.
func NewCadenceSource(c Cadence, changed time.Time) *CadenceSource {
	return &CadenceSource{cadence: c, changed: changed, signal: make(chan struct{})}
}

// Load reports the live cadence.
func (s *CadenceSource) Load() Cadence {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cadence
}

// Store makes c the live cadence, changed at changed: the change time the
// committed Checks part holds. Storing the cadence already held is not a
// change: the timer keeps its wait and the deadline does not move.
func (s *CadenceSource) Store(c Cadence, changed time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c == s.cadence {
		return
	}
	s.cadence = c
	s.changed = changed
	close(s.signal)
	s.signal = make(chan struct{})
}

// watch reports the live cadence, when it last changed (zero if never), and a
// channel closed at the next change.
func (s *CadenceSource) watch() (Cadence, time.Time, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cadence, s.changed, s.signal
}
