//go:build seadex_scout_e2e

package fakeup

import (
	"sync"
	"time"

	"github.com/cplieger/seadex-scout/internal/passes"
)

var _ passes.Clock = (*Clock)(nil)

// Clock is the e2e binary's one clock: the wall clock moved forward by every
// [Clock.Advance] so far.
type Clock struct {
	offset time.Duration
	mu     sync.Mutex
}

// NewClock is a clock on the wall clock's time.
func NewClock() *Clock {
	return &Clock{}
}

// Now is the wall clock's time plus every advance so far.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.offset)
}

// Advance moves the clock forward by d and returns the new time.
func (c *Clock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offset += d
	return time.Now().Add(c.offset)
}
