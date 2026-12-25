package indexer

import (
	"context"
	"log/slog"
	"maps"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// The tests name a feed by a path: whoever names the same path works on the
// same store, a writer and a server after it, or a writer after a restart.
var (
	testSchema = bolttable.Must(bolttable.NewSchema("scout-indexer-test"))
	testMemory = bolttable.Must(Define(
		bolttable.Must(testSchema.Namespace("kept", bolttable.NamespaceOptions{ID: "scout.kept"})),
		bolttable.Must(testSchema.Namespace("fetched", bolttable.NamespaceOptions{ID: "scout.fetched", Clearable: true})),
	))
	testStores sync.Map
)

func storeAt(path string) *bolttable.DB {
	if path == "" {
		return nil
	}
	if db, ok := testStores.Load(path); ok {
		return db.(*bolttable.DB)
	}
	db := bolttable.Must(bolttable.Open(context.Background(), path, testSchema, bolttable.Options{Name: "feed", Logger: slog.New(slog.DiscardHandler)}))
	testStores.Store(path, db)
	return db
}

// Rebuild works the feed out and saves it.
func (w *FeedWriter) Rebuild(ctx context.Context, entries []seadex.Entry, info FeedInfo, kind Pass) error {
	r, err := w.Renew(ctx, entries, info, kind)
	if err != nil {
		return err
	}
	return w.db.Update(ctx, r.Save)
}

// seedEmptyFeed begins a feed with nothing told, so that all the next pass
// finds is new.
func seedEmptyFeed(t *testing.T, path string) {
	t.Helper()
	writeSnapshotFile(t, path, &snapshot{})
}

// readSnapshotFile is the stored feed.
func readSnapshotFile(t *testing.T, path string) (s snapshot) {
	t.Helper()
	if err := storeAt(path).View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		s, err = testMemory.load(r)
		return err
	}); err != nil {
		t.Fatalf("read the feed: %v", err)
	}
	return s
}

// writeSnapshotFile stores a feed made by hand, begun and with the current
// title policy.
func writeSnapshotFile(t *testing.T, path string, snap *snapshot) {
	t.Helper()
	stampFixtureItems(snap.NyaaFeed)
	stampFixtureItems(snap.ABFeed)
	for _, releases := range snap.Owners {
		for i := range releases {
			releases[i].TitlePolicy = titlePolicyVersion
		}
	}
	putSnapshot(t, path, snap)
}

func putSnapshot(t *testing.T, path string, snap *snapshot) {
	t.Helper()
	s, told := *snap, maps.Clone(snap.Published)
	s.Baseline, s.Published = true, nil
	if err := storeAt(path).Update(t.Context(), func(tx *bolttable.Tx) error {
		return testMemory.save(tx, &s, told, testClock())
	}); err != nil {
		t.Fatalf("store the feed: %v", err)
	}
}

// warmedIndexer is a server that has read its store. A search reads titles
// under testReads, so that no test runs out of a reply's time by accident. A
// feed made by hand is served without a search index too, and without a store
// an empty one.
func warmedIndexer(cfg *Config, log *slog.Logger, client *http.Client) *Indexer {
	ix := New(cfg, log, client)
	ix.searchReads = testReads
	if cfg.DB == nil {
		ix.cache.publish(&snapshot{})
	} else {
		tick(ix)
	}
	return ix
}

// tick lets ix read its store anew.
func tick(ix *Indexer) {
	ctx := context.Background()
	if err := ix.cache.load(ctx, ix.db, ix.memory); err != nil {
		panic(err)
	}
	_ = ix.db.View(ctx, func(r *bolttable.ReadTx) error {
		s, err := ix.memory.load(r)
		if err == nil && !s.Baseline && len(s.Owners) == 0 {
			ix.cache.publish(&s)
		}
		return err
	})
}
func testClock() time.Time { return time.Now().UTC() }

// seedRebuild stores a feed that lists all of entries.
func seedRebuild(path string, entries []seadex.Entry) error {
	ctx := context.Background()
	if err := storeAt(path).Update(ctx, func(tx *bolttable.Tx) error {
		return testMemory.save(tx, &snapshot{Baseline: true}, nil, testClock())
	}); err != nil {
		return err
	}
	return newTestWriter(path, "", false).Rebuild(ctx, entries, routedFeed, FullPass)
}
