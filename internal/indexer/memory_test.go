package indexer

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestARenewalIsServedOnlyOnceItIsSaved: the feed is saved with the check that
// made it. When that save does not happen, neither the store nor the served
// feed knows of it, and the next check tells the release as new.
func TestARenewalIsServedOnlyOnceItIsSaved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.db")
	writeSnapshotFile(t, path, &snapshot{Owners: ownsBy(1, keyed("nyaa:1", true))})
	ix := warmedIndexer(&Config{DB: storeAt(path), Memory: testMemory, NyaaTorznabURL: "http://prowlarr/1/api"}, nil, nil)
	w := NewFeedWriter(&FeedWriterConfig{DB: storeAt(path), Memory: testMemory, NyaaTorznabURL: "http://prowlarr/1/api", Server: ix}, nil, nil)
	entries := []seadex.Entry{nyaaEntry(7, 42, true, "Show - S01E01 (1080p) [G].mkv")}

	r, err := w.Renew(t.Context(), entries, routedFeed, FullPass)
	if err != nil {
		t.Fatal(err)
	}
	refused := errors.New("the check ran out of date")
	err = storeAt(path).Update(t.Context(), func(tx *bolttable.Tx) error { return errors.Join(r.Save(tx), refused) })
	if !errors.Is(err, refused) {
		t.Fatalf("save = %v, want it refused", err)
	}
	if s := readSnapshotFile(t, path); len(s.NyaaFeed) != 0 || len(s.Published) != 0 {
		t.Errorf("a refused save left %d items and %d told", len(s.NyaaFeed), len(s.Published))
	}
	if got := ix.feedFor(upstreamNyaa, requesterAny); len(got) != 0 {
		t.Errorf("a refused save is served: %+v", got)
	}

	if err := w.Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatal(err)
	}
	if got := ix.feedFor(upstreamNyaa, requesterAny); len(got) != 1 {
		t.Errorf("a saved feed serves %d items, want 1 at once", len(got))
	}
}

// TestAnEmptiedIndexIsNotReadyAndTellsNothingAgain: an update may empty what
// can be fetched anew. The feed then waits for a check instead of answering
// from nothing, and what was told before stays told.
func TestAnEmptiedIndexIsNotReadyAndTellsNothingAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.db")
	seedEmptyFeed(t, path)
	w := newTestWriter(path, "", false)
	entries := []seadex.Entry{nyaaEntry(7, 42, true, "Show - S01E01 (1080p) [G].mkv")}
	if err := w.Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatal(err)
	}
	before := readSnapshotFile(t, path)
	if err := storeAt(path).Update(t.Context(), func(tx *bolttable.Tx) error {
		return errors.Join(replace(tx, testMemory.owners, nil), replace(tx, testMemory.answers, nil))
	}); err != nil {
		t.Fatal(err)
	}

	ix := New(&Config{DB: storeAt(path), Memory: testMemory, NyaaTorznabURL: "http://prowlarr/1/api"}, nil, nil)
	if err := ix.cache.load(context.Background(), ix.db, ix.memory); err != nil || !ix.cache.unavailable() {
		t.Errorf("load = %v, unavailable %v; want a feed that says it is not ready", err, ix.cache.unavailable())
	}
	if err := w.Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatal(err)
	}
	after := readSnapshotFile(t, path)
	if !maps.Equal(after.Published, before.Published) || !slices.EqualFunc(after.NyaaFeed, before.NyaaFeed, func(a, b journalItem) bool {
		return a.Key == b.Key && a.FirstSeen.Equal(b.FirstSeen)
	}) {
		t.Errorf("after = %+v, %v; want the feed as it was: %+v, %v", after.NyaaFeed, after.Published, before.NyaaFeed, before.Published)
	}
}
