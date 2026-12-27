package indexer

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestSnapshotSwapOrder pins that swaps keep the newest: generations
// arriving 3, 2, 4 leave 4 serving, and an older or repeated swap is a no-op.
func TestSnapshotSwapOrder(t *testing.T) {
	var f Feed
	for _, gen := range []uint64{3, 2, 4, 4, 1} {
		f.Swap(&Snapshot{gen: gen})
	}
	if got := f.Current(); got == nil || got.Generation() != 4 {
		t.Fatalf("serving generation = %v, want 4", got)
	}

	t.Run("a nil swap is ignored", func(t *testing.T) {
		f.Swap(nil)
		if got := f.Current(); got == nil || got.Generation() != 4 {
			t.Errorf("serving after a nil swap = %v, want generation 4", got)
		}
	})
}

// TestSnapshotSwapOrderConcurrentWithStartReads is the same rule through the
// store: a start-snapshot read that lands after a newer publish's
// after-commit swap never regresses the served feed.
func TestSnapshotSwapOrderConcurrentWithStartReads(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	fs := newFeedStore(t)
	fs.seedLedger(t, "nyaa:seed")
	w := fs.writer(nyaaOnly, now)
	publish := func(t *testing.T, releases int) {
		entries := make([]seadex.Entry, 0, releases)
		for i := 1; i <= releases; i++ {
			entries = append(entries, curatedNyaa(i, fmt.Sprintf("https://nyaa.si/view/%d", i), ""))
		}
		fs.publish(t, w, entries, FeedInfo{}, nil)
	}
	load := func(t *testing.T) *Snapshot {
		s, err := fs.tables.LoadSnapshot(t.Context(), fs.st, "", nil)
		if err != nil {
			t.Error(err)
		}
		return s
	}
	serving := func() uint64 {
		if s := fs.feed.Current(); s != nil {
			return s.Generation()
		}
		return 0
	}

	t.Run("a stale start read", func(t *testing.T) {
		publish(t, 1)
		stale := load(t)
		publish(t, 2)
		fs.feed.Swap(stale)
		if want := load(t).Generation(); serving() != want || want <= stale.Generation() {
			t.Errorf("serving generation %d after a stale swap of %d, want the stored %d", serving(), stale.Generation(), want)
		}
	})

	t.Run("start reads racing publishes", func(t *testing.T) {
		done := make(chan struct{})
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				for {
					select {
					case <-done:
						return
					default:
					}
					if s := load(t); s != nil {
						fs.feed.Swap(s)
					}
				}
			})
		}
		for n := 3; n <= 10; n++ {
			publish(t, n)
		}
		close(done)
		wg.Wait()
		if want := load(t).Generation(); serving() != want {
			t.Errorf("serving generation %d, want the stored %d", serving(), want)
		}
	})
}
