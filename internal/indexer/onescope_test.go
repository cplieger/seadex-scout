package indexer

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// servedKeys are the item keys the served snapshot's Nyaa RSS answers at now.
func servedKeys(t *testing.T, path string, now time.Time) []string {
	t.Helper()
	cur := storeAt(t, path).feed.Current()
	if cur == nil {
		t.Fatal("no feed snapshot is served")
	}
	var keys []string
	for i := range cur.snap.NyaaFeed {
		if cur.snap.NyaaFeed[i].servedAt(now) {
			keys = append(keys, cur.snap.NyaaFeed[i].Key)
		}
	}
	return keys
}

// storedFeedFixture is a stored feed with a non-empty ledger, ownership
// attributed to three entries, one journal item (nyaa:42, entry 7's), a
// harvested title and a harvest cursor.
func storedFeedFixture(firstSeen time.Time) *snapshot {
	return &snapshot{
		Owners: mergeOwners(
			ownsBy(7, hashed("nyaa:42", strings.Repeat("a", 40), true)),
			ownsBy(8, ownedRelease{Hash: strings.Repeat("b", 40)}),
			ownsBy(9, keyed("ab:1000", false), keyed("nyaa:99", true)),
		),
		Published:     map[string]bool{"nyaa:42": true},
		Titles:        map[string]string{"nyaa:42": "Harvested Show S01 [Group]"},
		HarvestCursor: "nyaa:7",
		NyaaFeed: []journalItem{{
			Key:       "nyaa:42",
			FirstSeen: firstSeen,
			AniListID: 7,
			Title:     "Harvested Show S01 [Group]",
			// The carry and the reader's link rebuild gate a carried item on
			// trackerKeyFromURL(GUID) == Key.
			GUID:    "https://nyaa.si/view/42",
			PubDate: firstSeen,
		}},
		ABFeed: []journalItem{},
	}
}

// feedKeys lists a feed's journal keys in persisted order.
func feedKeys(feed []journalItem) []string {
	keys := make([]string, 0, len(feed))
	for i := range feed {
		keys = append(keys, feed[i].Key)
	}
	return keys
}

// newestGeneration reads the newest feed.generations row behind path.
func newestGeneration(t testing.TB, path string) generationRow {
	t.Helper()
	fs := storeAt(t, path)
	var row generationRow
	err := fs.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		return fs.tables.generations.Scan(r, bolttable.Range{Reverse: true}, func(_ uint64, v *generationRow) (bool, error) {
			row = *v
			return false, nil
		})
	})
	if err != nil {
		t.Fatalf("read the generations: %v", err)
	}
	return row
}

// TestGenerationRowCountsServedItems: the feed.generations row a quick check
// writes counts what the RSS read serves, as Counts does, so an aged item
// the check prunes is not counted.
func TestGenerationRowCountsServedItems(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	now := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
	writeSnapshotFile(t, path, storedFeedFixture(now.Add(-feedJournalMaxAge-time.Minute)))
	stored := []seadex.Entry{nyaaEntry(7, 42, true, "Harvested Show - S01E01 (1080p) [G].mkv")}
	fresh := nyaaEntry(8, 77, true, "New Show - S01E01 (1080p) [G].mkv")

	w := newExcludingTestWriter(t, path)
	w.now = func() time.Time { return now }
	if err := w.quick(t.Context(), stored, []seadex.Entry{fresh}, FeedInfo{}); err != nil {
		t.Fatalf("quick check: %v", err)
	}
	if keys := feedKeys(readSnapshotFile(t, path).NyaaFeed); !slices.Equal(keys, []string{"nyaa:77"}) {
		t.Errorf("nyaa feed = %v, want only nyaa:77 once the aged nyaa:42 is pruned", keys)
	}
	if row := newestGeneration(t, path); row.Nyaa != 1 || row.AB != 0 {
		t.Errorf("generation row counts nyaa=%d ab=%d, want nyaa=1 ab=0", row.Nyaa, row.AB)
	}
}

// oneScopeFixture stores storedFeedFixture's feed, whose nyaa:42 row is entry
// 7's release, and returns the stored catalogue that lists it.
func oneScopeFixture(t *testing.T, path string, now time.Time) []seadex.Entry {
	t.Helper()
	writeSnapshotFile(t, path, storedFeedFixture(now.Add(-time.Hour)))
	return []seadex.Entry{nyaaEntry(7, 42, true, "Harvested Show - S01E01 (1080p) [G].mkv")}
}

func TestQuickCheckDeletesTheRowOfAnIdentityItWarns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	now := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
	stored := oneScopeFixture(t, path, now)
	warned := nyaaEntry(7, 42, true, "Harvested Show - S01E01 (1080p) [G].mkv")
	warned.Torrents[0].Tags = []string{"broken"}

	w := newExcludingTestWriter(t, path)
	w.now = func() time.Time { return now }
	if err := w.quick(t.Context(), stored, []seadex.Entry{warned}, FeedInfo{}); err != nil {
		t.Fatalf("quick check: %v", err)
	}
	if keys := feedKeys(readSnapshotFile(t, path).NyaaFeed); slices.Contains(keys, "nyaa:42") {
		t.Errorf("feed.items = %v after the quick check that warns nyaa:42, want its row deleted", keys)
	}
	if keys := servedKeys(t, path, now); slices.Contains(keys, "nyaa:42") {
		t.Errorf("the RSS answer serves %v, want nyaa:42 omitted", keys)
	}
}

func TestQuickCheckDeletesAWarnedThenDeCuratedRow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	now := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
	stored := oneScopeFixture(t, path, now)
	warned := nyaaEntry(7, 42, true, "Harvested Show - S01E01 (1080p) [G].mkv")
	warned.Torrents[0].Tags = []string{"broken"}

	w := newExcludingTestWriter(t, path)
	w.now = func() time.Time { return now }
	if err := w.quick(t.Context(), stored, []seadex.Entry{warned}, FeedInfo{}); err != nil {
		t.Fatalf("the quick check that warns nyaa:42: %v", err)
	}
	decurated := seadex.Entry{AniListID: 7}
	if err := w.quick(t.Context(), []seadex.Entry{warned}, []seadex.Entry{decurated}, FeedInfo{}); err != nil {
		t.Fatalf("the quick check that de-curates nyaa:42: %v", err)
	}
	if keys := feedKeys(readSnapshotFile(t, path).NyaaFeed); slices.Contains(keys, "nyaa:42") {
		t.Errorf("feed.items = %v after the quick check that de-curates the warned nyaa:42, want its row deleted", keys)
	}
}

// BenchmarkQuickCheckFold measures one quick check's fold of the whole
// stored catalogue at the 2,000-copy fixture's size, one Nyaa release per
// entry, with one entry fetched.
func BenchmarkQuickCheckFold(b *testing.B) {
	const entries = 2_000
	path := filepath.Join(b.TempDir(), "feed")
	stored := make([]seadex.Entry, 0, entries)
	for i := 1; i <= entries; i++ {
		stored = append(stored, nyaaEntry(i, 10_000+i, i%2 == 0, fmt.Sprintf("Show %s - S01E01 (1080p) [G].mkv", strconv.Itoa(i))))
	}
	seedEmptyFeed(b, path)
	w := newTestWriter(b, path, "", false)
	if err := w.rebuild(b.Context(), stored, FeedInfo{}); err != nil {
		b.Fatal(err)
	}
	window := []seadex.Entry{nyaaEntry(1, 20_001, true, "Show 1 - S01E02 (1080p) [G].mkv")}
	b.ResetTimer()
	for b.Loop() {
		if err := w.quick(b.Context(), stored, window, FeedInfo{}); err != nil {
			b.Fatal(err)
		}
	}
}
