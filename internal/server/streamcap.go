package server

import (
	"context"
	"sync"
)

// The open-stream caps: one browser holds one stream through its
// SharedWorker, so 16 leaves room for a browser without one holding a
// stream per tab.
const (
	streamsPerCredential = 16
	streamsInTotal       = 64
)

// streamCount is the open streams per credential and in total, so one
// credential cannot hold every connection.
type streamCount struct {
	open  map[string]int
	mu    sync.Mutex
	total int
}

// take counts one more open stream of credential until ctx ends, and
// reports false, counting nothing, when that stream would pass either cap.
// ctx is the request's, which net/http ends when the handler returns.
func (c *streamCount) take(ctx context.Context, credential string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open[credential] >= streamsPerCredential || c.total >= streamsInTotal {
		return false
	}
	if c.open == nil {
		c.open = map[string]int{}
	}
	c.open[credential]++
	c.total++
	context.AfterFunc(ctx, func() { c.give(credential) })
	return true
}

func (c *streamCount) give(credential string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.total--
	c.open[credential]--
	if c.open[credential] == 0 {
		delete(c.open, credential)
	}
}
