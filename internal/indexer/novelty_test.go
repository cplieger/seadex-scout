package indexer

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// permutations is every order of entries.
func permutations(entries []seadex.Entry) [][]seadex.Entry {
	if len(entries) <= 1 {
		return [][]seadex.Entry{entries}
	}
	var out [][]seadex.Entry
	for i := range entries {
		rest := append(append([]seadex.Entry{}, entries[:i]...), entries[i+1:]...)
		for _, p := range permutations(rest) {
			out = append(out, append([]seadex.Entry{entries[i]}, p...))
		}
	}
	return out
}

// noveltyPass runs one full pass of a fresh writer on path at now.
func noveltyPass(t *testing.T, path string, now time.Time, entries []seadex.Entry) {
	t.Helper()
	w := newTestWriter(path, "", false)
	w.now = func() time.Time { return now }
	if err := w.Rebuild(t.Context(), entries, FeedInfo{Entry: deferralInfo}, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
}

// TestOnePayloadIsPublishedOnce (STORE-DESIGN 6.1; section 8 test 6): a key
// K listed once with no hash and once with H, and another key L listed with
// H, are one payload: one item, whatever the catalogue's order and whichever
// key sorts first, and every signal of both identities is recorded.
func TestOnePayloadIsPublishedOnce(t *testing.T) {
	h := strings.Repeat("a", 40)
	t0 := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	for _, views := range [][2]int{{42, 43}, {43, 42}} {
		k, l := views[0], views[1]
		entries := []seadex.Entry{
			entryOf(7, proofTorrent(k, "")),
			entryOf(8, proofTorrent(l, h)),
			entryOf(9, proofTorrent(k, h)),
		}
		for i, order := range permutations(entries) {
			t.Run(fmt.Sprintf("K=%d/order %d", k, i), func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "feed.json")
				seedEmptyFeed(t, path)
				noveltyPass(t, path, t0, order)
				snap := readSnapshotFile(t, path)
				if keys := feedKeys(snap.NyaaFeed); len(keys) != 1 {
					t.Errorf("nyaa feed = %v, want one item for the one payload", keys)
				}
				for _, sig := range []string{fmt.Sprintf("nyaa:%d", k), fmt.Sprintf("nyaa:%d", l), "nyaa:h:" + h} {
					if !snap.Published[sig] {
						t.Errorf("publication log %v lacks %s", snap.Published, sig)
					}
				}
			})
		}
	}
}

// TestAPublishedKeysNewAliasIsRecordedFirst (test 6): a published key K
// that now lists H records H before any new key is judged, so a new key L
// listing H is not new, whichever sorts first and in either catalogue order.
func TestAPublishedKeysNewAliasIsRecordedFirst(t *testing.T) {
	h := strings.Repeat("a", 40)
	t0 := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	for _, views := range [][2]int{{42, 43}, {43, 42}} {
		k, l := views[0], views[1]
		for _, reversed := range []bool{false, true} {
			t.Run(fmt.Sprintf("K=%d/reversed=%v", k, reversed), func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "feed.json")
				seedEmptyFeed(t, path)
				noveltyPass(t, path, t0, []seadex.Entry{entryOf(7, proofTorrent(k, ""))})
				entries := []seadex.Entry{entryOf(8, proofTorrent(l, h)), entryOf(7, proofTorrent(k, h))}
				if reversed {
					entries[0], entries[1] = entries[1], entries[0]
				}
				noveltyPass(t, path, t0.Add(time.Hour), entries)
				snap := readSnapshotFile(t, path)
				if keys := feedKeys(snap.NyaaFeed); len(keys) != 1 || keys[0] != fmt.Sprintf("nyaa:%d", k) {
					t.Errorf("nyaa feed = %v, want K's item alone", keys)
				}
				if !snap.Published[fmt.Sprintf("nyaa:%d", l)] || !snap.Published["nyaa:h:"+h] {
					t.Errorf("publication log %v, want L and H recorded as K's aliases", snap.Published)
				}
			})
		}
	}
}

// TestAnAliasChainIsRecordedInOnePass (test 6): an alias reached only
// through another alias (K published lists H1 now; M lists H1 and H2; N,
// which sorts first, lists H2) is recorded in the first phase too, so which
// key sorts first does not decide it.
func TestAnAliasChainIsRecordedInOnePass(t *testing.T) {
	h1, h2 := strings.Repeat("a", 40), strings.Repeat("b", 40)
	t0 := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	noveltyPass(t, path, t0, []seadex.Entry{entryOf(7, proofTorrent(50, ""))})
	noveltyPass(t, path, t0.Add(time.Hour), []seadex.Entry{
		entryOf(9, proofTorrent(10, h2)),
		entryOf(8, proofTorrent(20, h1), proofTorrent(20, h2)),
		entryOf(7, proofTorrent(50, h1)),
	})
	snap := readSnapshotFile(t, path)
	if keys := feedKeys(snap.NyaaFeed); len(keys) != 1 || keys[0] != "nyaa:50" {
		t.Errorf("nyaa feed = %v, want nyaa:50 alone", keys)
	}
	for _, sig := range []string{"nyaa:10", "nyaa:20", "nyaa:h:" + h1, "nyaa:h:" + h2} {
		if !snap.Published[sig] {
			t.Errorf("publication log %v lacks %s", snap.Published, sig)
		}
	}
}

// TestAFailedAdmissionRecordsNothing (test 6): a new key whose render does
// not publish records no signal, so the pass after it publishes the key.
func TestAFailedAdmissionRecordsNothing(t *testing.T) {
	h := strings.Repeat("a", 40)
	t0 := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	// No files, no release group and no title: nothing renders.
	unrenderable := seadex.Torrent{Tracker: "Nyaa", URL: "https://nyaa.si/view/42", InfoHash: h, IsBest: true}
	noveltyPass(t, path, t0, []seadex.Entry{entryOf(7, unrenderable)})
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 || len(snap.Published) != 0 {
		t.Fatalf("after the failed admission: feed %v, log %v; want both empty", feedKeys(snap.NyaaFeed), snap.Published)
	}
	noveltyPass(t, path, t0.Add(time.Hour), []seadex.Entry{entryOf(7, proofTorrent(42, h))})
	if keys := feedKeys(readSnapshotFile(t, path).NyaaFeed); len(keys) != 1 {
		t.Errorf("nyaa feed = %v, want the key published once it renders", keys)
	}
}

// TestKeylessReleasesCountOncePerRelease (STORE-DESIGN section 8's open B8
// row, AUDIT-20 low 8): three keyless releases with no URL count apart, one
// URL counts once, and a keyless listing of a keyed release's hash is that
// release, counted with it, even when the keyed release's check is deferred
// (no read budget), which records nothing.
func TestKeylessReleasesCountOncePerRelease(t *testing.T) {
	h := strings.Repeat("a", 40)
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	keyless := func(url, hash string) seadex.Torrent {
		tor := proofTorrent(0, hash)
		tor.URL = url
		return tor
	}
	entries := []seadex.Entry{
		entryOf(7, keyless("", "")),
		entryOf(8, keyless("", "")),
		entryOf(11, keyless("", "")),
		entryOf(9, keyless("https://example.invalid/1", ""), keyless("https://example.invalid/1", "")),
		entryOf(10, proofTorrent(42, h), keyless("https://example.invalid/2", h)),
	}
	log, rec := capture.New()
	w := newLoggedTestWriter(path, log)
	w.reads = noReads
	if err := w.Rebuild(t.Context(), entries, FeedInfo{Entry: deferralInfo}, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if got, ok := rec.AttrValue("indexer feed snapshot written", "skipped_unresolvable"); !ok || got != "4" {
		t.Errorf("skipped_unresolvable = %q (found=%v), want 4 (three URL-less releases and one URL)", got, ok)
	}
	if got, ok := rec.AttrValue("indexer feed snapshot written", "releases_deferred"); !ok || got != "1" {
		t.Errorf("releases_deferred = %q (found=%v), want 1 (the keyed release)", got, ok)
	}
}
