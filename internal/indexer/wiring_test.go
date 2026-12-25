package indexer

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"testing"
)

// warmedIndexer builds a server and warms its snapshot cache, as run does at
// the lifecycle boundary (New loads nothing); tests of the pre-first-load paths
// call New directly. A test passes its httptest client, or nil. Search replies
// read titles under testReads, so no test runs out of a reply's read budget by
// accident (under -race the reader's own time can pass searchReadBudget's
// second); a test of that budget sets ix.searchReads itself.
func warmedIndexer(cfg *Config, log *slog.Logger, client *http.Client) *Indexer {
	ix := New(cfg, log, client)
	ix.searchReads = testReads
	ix.cache.loader.refresh(context.Background())
	return ix
}

func TestNewSetsSearchReadBudget(t *testing.T) {
	if got := New(&Config{}, slog.New(slog.DiscardHandler), nil).searchReads; got != searchReadBudget {
		t.Errorf("New's search read budget = %+v, want searchReadBudget %+v", got, searchReadBudget)
	}
}

// tick runs one iteration of the cache's own reload clock, which is what watch
// does per snapshotWatchInterval. Requests never load (see snapshotCache), so a
// test that changes the snapshot FILE and then asserts on the served feed says
// so with this rather than relying on a request to pick the change up.
func tick(ix *Indexer) { ix.cache.loader.refresh(context.Background()) }

// loadingIndexer builds a server whose reload clock is RUNNING with its first load
// unresolved - the state start leaves behind while the loader is still working, and the
// one state in which readiness and the two producers' ORDER are observable at all.
// warmedIndexer cannot produce it: it loads synchronously and never marks the clock
// started, so every test built on it has loadPending() == false. That gap is why the
// readiness inversion (a published snapshot answering a fault because a load was in
// flight) and the install ordering (an older read landing after a newer publish) were
// both unreachable from the suite.
func loadingIndexer(cfg *Config, log *slog.Logger, client *http.Client) *Indexer {
	ix := New(cfg, log, client)
	ix.cache.watchStarted.Store(true)
	return ix
}

// heldLoad installs the snapshotLoadGate seam so the NEXT load blocks on entry
// until the returned release func is called, and returns a channel closed once
// that load has actually entered. It is how a test puts a load IN FLIGHT at a
// chosen instant, which no filesystem can be made to do on demand.
//
// Only the first load through the gate is held; every later one passes straight
// through, so a test can hold one tick of the reload clock without stalling the
// rest.
func heldLoad(t *testing.T) (entered <-chan struct{}, release func()) {
	t.Helper()
	in := make(chan struct{})
	rel := make(chan struct{})
	var once sync.Once
	prev := snapshotLoadGate
	snapshotLoadGate = func() {
		held := false
		once.Do(func() { held = true })
		if !held {
			return
		}
		close(in)
		<-rel
	}
	var relOnce sync.Once
	t.Cleanup(func() {
		relOnce.Do(func() { close(rel) })
		snapshotLoadGate = prev
	})
	return in, func() { relOnce.Do(func() { close(rel) }) }
}
