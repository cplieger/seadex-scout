package indexer

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// nyaaEpisode is a Nyaa single episode at view whose synthesized title
// deferralInfo approves, carrying hash.
func nyaaEpisode(view int, hash string) seadex.Torrent {
	return seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/" + strconv.Itoa(view), InfoHash: hash, IsBest: true,
		ReleaseGroup: "G",
		Files:        []seadex.File{{Length: 1 << 30, Name: "Show - S01E01 (1080p) [G].mkv"}},
	}
}

func entryOf(alID int, ts ...seadex.Torrent) seadex.Entry {
	return seadex.Entry{AniListID: alID, Torrents: ts}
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

// TestAFailedAdmissionRecordsNothing: a new key whose render does not
// publish records no signal, so the pass after it publishes the key.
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
	noveltyPass(t, path, t0.Add(time.Hour), []seadex.Entry{entryOf(7, nyaaEpisode(42, h))})
	if keys := feedKeys(readSnapshotFile(t, path).NyaaFeed); len(keys) != 1 {
		t.Errorf("nyaa feed = %v, want the key published once it renders", keys)
	}
}

// TestKeylessReleasesCountOncePerRelease: three keyless releases with no URL
// count apart, one URL counts once, and a keyless listing of a keyed
// release's hash is that release, counted with it, even when the keyed
// release's check is deferred (no read budget), which records nothing. A
// keyless listing of a hash only the publication log holds, its keyed
// release published by an earlier pass and no longer listed, is that
// release too.
func TestKeylessReleasesCountOncePerRelease(t *testing.T) {
	h, logged := strings.Repeat("a", 40), strings.Repeat("c", 40)
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	noveltyPass(t, path, time.Now(), []seadex.Entry{entryOf(12, nyaaEpisode(43, logged))})
	if snap := readSnapshotFile(t, path); !snap.Published["nyaa:43"] {
		t.Fatalf("publication log %v, want nyaa:43 published (the fixture's premise)", snap.Published)
	}
	keyless := func(url, hash string) seadex.Torrent {
		tor := nyaaEpisode(0, hash)
		tor.URL = url
		return tor
	}
	entries := []seadex.Entry{
		entryOf(7, keyless("", "")),
		entryOf(8, keyless("", "")),
		entryOf(11, keyless("", "")),
		entryOf(9, keyless("https://example.invalid/1", ""), keyless("https://example.invalid/1", "")),
		entryOf(10, nyaaEpisode(42, h), keyless("https://example.invalid/2", h)),
		entryOf(12, keyless("https://example.invalid/3", logged)),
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
