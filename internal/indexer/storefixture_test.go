package indexer

import (
	"bytes"
	"context"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
)

// pathStores maps a test's feed path to the store behind it, so a restarted
// writer and the server built over the same path share one store and one Feed.
var pathStores sync.Map

// storeAt is the feed store for path, opened on first use.
func storeAt(t testing.TB, path string) *feedStore {
	t.Helper()
	if fs, ok := pathStores.Load(path); ok {
		return fs.(*feedStore)
	}
	fs := openFeedStore(t, path+".db")
	pathStores.Store(path, fs)
	t.Cleanup(func() { pathStores.Delete(path) })
	return fs
}

// onStore points cfg at the store for path.
func onStore(t testing.TB, path string, cfg *FeedWriterConfig) *FeedWriterConfig {
	t.Helper()
	fs := storeAt(t, path)
	cfg.Store, cfg.Tables, cfg.Feed = fs.st, fs.tables, fs.feed
	return cfg
}

// rebuild publishes a catalogue pass in its own transaction, pruning nothing.
func (w *FeedWriter) rebuild(ctx context.Context, entries []seadex.Entry, info FeedInfo) error {
	return w.publishPass(ctx, w.Catalogue, entries, info)
}

// quick publishes a quick check's pass in its own transaction: Rebuild over
// stored, the stored catalogue, with each of window, the entries the check
// fetched, in place of its stored row.
func (w *FeedWriter) quick(ctx context.Context, stored, window []seadex.Entry, info FeedInfo) error {
	merged := slices.DeleteFunc(slices.Clone(stored), func(e seadex.Entry) bool {
		return slices.ContainsFunc(window, func(f seadex.Entry) bool { return f.AniListID == e.AniListID })
	})
	return w.publishPass(ctx, w.Rebuild, append(merged, window...), info)
}

func (w *FeedWriter) publishPass(ctx context.Context, build func(context.Context, []seadex.Entry, FeedInfo) (*Publication, error), entries []seadex.Entry, info FeedInfo) error {
	p, err := build(ctx, entries, info)
	if err != nil {
		return err
	}
	return w.store.Write(ctx, opTestPublish, func(tx *store.Tx) error { return p.Write(tx, nil) })
}

// seedKey is the ledger.feed row that takes a test past the first-boot
// baseline; readSnapshotFile hides it.
const seedKey = "test:seed"

// seedEmptyFeed leaves the ledger holding only seedKey, so the next pass
// journals every curated torrent as new.
func seedEmptyFeed(t testing.TB, path string) {
	t.Helper()
	writeSnapshotFile(t, path, &snapshot{})
}

// seedLedgerWithCursor is seedEmptyFeed plus a stored harvest cursor.
func seedLedgerWithCursor(t testing.TB, path, cursor string) {
	t.Helper()
	writeSnapshotFile(t, path, &snapshot{HarvestCursor: cursor})
}

// readSnapshotFile reads the stored feed back in the pass's own shape.
func readSnapshotFile(t testing.TB, path string) snapshot {
	t.Helper()
	fs := storeAt(t, path)
	var st feedState
	err := fs.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		st, err = fs.tables.load(r)
		return err
	})
	if err != nil {
		t.Fatalf("read the stored feed: %v", err)
	}
	published := map[string]bool{}
	for k := range st.published {
		if k != seedKey {
			published[k] = true
		}
	}
	return snapshot{
		Owners: st.owners, Published: published, Titles: st.titles,
		HarvestCursor: st.cursor, NyaaFeed: st.nyaaFeed, ABFeed: st.abFeed,
	}
}

// writeSnapshotFile stores a hand-built feed as a new generation, with seedKey
// in the ledger beside snap.Published. A fixture item without a FirstSeen gets
// a recent one. tick serves it.
func writeSnapshotFile(t testing.TB, path string, snap *snapshot) {
	t.Helper()
	fs := storeAt(t, path)
	stampFixtureFirstSeen(snap.NyaaFeed)
	stampFixtureFirstSeen(snap.ABFeed)
	err := fs.st.Write(t.Context(), opTestSeed, func(tx *store.Tx) error {
		tb := fs.tables
		for _, feed := range [][]journalItem{snap.NyaaFeed, snap.ABFeed} {
			for i := range feed {
				if err := tb.items.Put(tx.Tx, []byte(feed[i].Key), itemRowOf(&feed[i], i)); err != nil {
					return err
				}
			}
		}
		for id, releases := range snap.Owners {
			n, err := strconv.ParseUint(id, 10, 64)
			if err != nil {
				return err
			}
			if err := tb.owners.Put(tx.Tx, n, ownersRowOf(releases)); err != nil {
				return err
			}
		}
		for k, title := range snap.Titles {
			if err := tb.titles.Put(tx.Tx, []byte(k), &titleRow{Title: title}); err != nil {
				return err
			}
		}
		if err := tb.harvest.Put(tx.Tx, harvestKey, &harvestRow{Cursor: snap.HarvestCursor}); err != nil {
			return err
		}
		gen, err := tb.generations.NextID(tx.Tx)
		if err != nil {
			return err
		}
		if err := tb.generations.Put(tx.Tx, gen, &generationRow{At: 1}); err != nil {
			return err
		}
		keys := []string{seedKey}
		for k := range snap.Published {
			keys = append(keys, k)
		}
		for _, k := range keys {
			if err := tb.ledger.Put(tx.Tx, []byte(k), &ledgerRow{Tracker: scopeOfKey(k), PublishedAt: 1}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("store the fixture feed: %v", err)
	}
}

// storedBytesContain reports whether the store file behind path holds needle
// anywhere; bolttable's codec is JSON, so a stored string appears verbatim.
func storedBytesContain(t testing.TB, path, needle string) bool {
	t.Helper()
	storeAt(t, path)
	data, err := os.ReadFile(path + ".db")
	if err != nil {
		t.Fatalf("read the store file: %v", err)
	}
	return bytes.Contains(data, []byte(needle))
}

// storeOf is the store behind ix's Feed and the path it was opened for.
func storeOf(ix *Indexer) (fs *feedStore, path string) {
	pathStores.Range(func(k, v any) bool {
		if v.(*feedStore).feed == ix.feed {
			fs, path = v.(*feedStore), k.(string)
			return false
		}
		return true
	})
	if fs == nil {
		panic("indexer test: no store behind the indexer's feed")
	}
	return fs, path
}

// pathOf is the path the store behind ix's Feed was opened for.
func pathOf(ix *Indexer) string {
	_, path := storeOf(ix)
	return path
}

// loadStored swaps in the feed stored behind ix's Feed, read the way the
// daemon reads its start snapshot.
func loadStored(ix *Indexer) {
	fs, _ := storeOf(ix)
	snap, err := fs.tables.LoadSnapshot(context.Background(), fs.st, ix.enablement.ABPasskey, ix.log)
	if err != nil {
		panic(err)
	}
	ix.feed.Swap(snap)
}

// servedEmpty is a Feed serving an empty store's start snapshot.
func servedEmpty() *Feed {
	f := &Feed{}
	f.Swap(&Snapshot{cur: projectCuration(nil)})
	return f
}
