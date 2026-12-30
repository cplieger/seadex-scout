package indexer

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestFeedKeepsAllOfAnEarlierBuildsFile reads a feed.json with every member set
// that the build before the move to encoding/json/v2 wrote (commit 773a46f), and
// writes it again: the same bytes mean that no member was dropped or changed form,
// so a person can go back to that build too.
func TestFeedKeepsAllOfAnEarlierBuildsFile(t *testing.T) {
	written, err := os.ReadFile(filepath.Join("testdata", "feed-773a46f.json"))
	if err != nil {
		t.Fatal(err)
	}
	snap, scrub, reason, err := decodeSnapshot(written)
	if err != nil || reason != "" || scrub.total() != 0 || scrub.totalDropped() != 0 {
		t.Fatalf("decodeSnapshot = %v, %q, scrubbed %+v; want the whole file", err, reason, scrub)
	}
	path := filepath.Join(t.TempDir(), "feed.json")
	if err := NewFeedWriter(&FeedWriterConfig{Path: path}, nil, nil).persist(t.Context(), &snap); err != nil {
		t.Fatalf("persist: %v", err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved, written) {
		t.Errorf("the file changed:\n was %s\n now %s", written, saved)
	}
}
