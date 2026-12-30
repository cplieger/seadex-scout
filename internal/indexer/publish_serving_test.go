package indexer

import (
	"log/slog"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

const msgItemsDropped = "indexer feed items dropped; no download URL derivable from tracker page URL"

// startedIndexer builds a server over its own Feed and installs the start
// snapshot read from the store behind path, as the daemon does at boot.
func startedIndexer(t *testing.T, path string, cfg *Config, log *slog.Logger) *Indexer {
	t.Helper()
	cfg.Feed = &Feed{}
	ix := New(cfg, log, nil)
	fs := storeAt(t, path)
	snap, err := fs.tables.LoadSnapshot(t.Context(), fs.st, ix.log)
	if err != nil {
		t.Fatalf("LoadSnapshot: %v", err)
	}
	cfg.Feed.Swap(snap)
	return ix
}

func bothTrackers() *Config {
	return &Config{Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api", ABTorznabURL: "http://prowlarr/2/api", ABPasskey: "PASSKEY"})}
}

// TestServingDerivesNyaaDownloadURLsFromGUID pins that a Nyaa download link
// is derived from the stored GUID, and that an item whose GUID carries no
// numeric Nyaa id is dropped with one warning rather than served link-less.
func TestServingDerivesNyaaDownloadURLsFromGUID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	writeSnapshotFile(t, path, &snapshot{
		Owners: owns(),
		NyaaFeed: []journalItem{
			{Title: "valid", GUID: "https://nyaa.si/view/42", Key: "nyaa:42"},
			{Title: "invalid", GUID: "https://nyaa.si/view/not-a-number", Key: "nyaa:invalid"},
		},
	})
	log, rec := capture.New()
	ix := startedIndexer(t, path, &Config{Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}, log)

	got := ix.feedFor(upstreamNyaa, requesterAny, ix.liveConfig())
	if len(got) != 1 {
		t.Fatalf("nyaa feed = %d items, want 1 valid item after dropping the underivable GUID", len(got))
	}
	if got[0].Title != "valid" {
		t.Errorf("kept item title = %q, want valid", got[0].Title)
	}
	if want := "https://nyaa.si/download/42.torrent"; got[0].DownloadURL != want {
		t.Errorf("nyaa download = %q, want %q derived from the GUID", got[0].DownloadURL, want)
	}
	if v, ok := rec.AttrValue(msgItemsDropped, "nyaa_dropped"); !ok || v != "1" {
		t.Errorf("nyaa_dropped = %q (found %v), want 1; log:\n%s", v, ok, strings.Join(rec.Messages(), "\n"))
	}
}

// TestServingDropsForeignHostGUIDs pins the tracker-ownership gate on the
// stored GUID: trackerID's shape-only extraction would read the numeric id
// out of a foreign or independent-subdomain URL, so only a GUID on the
// tracker's own host gets a download link.
func TestServingDropsForeignHostGUIDs(t *testing.T) {
	tests := map[string]struct {
		scope   string
		feed    []journalItem
		wantURL string
	}{
		"nyaa keeps only the canonical-host GUID": {
			scope: upstreamNyaa,
			feed: []journalItem{
				{Title: "canonical", GUID: "https://nyaa.si/view/42", Key: "nyaa:42"},
				{Title: "foreign", GUID: "https://evil.example/view/123", Key: "nyaa:123"},
				{Title: "subdomain", GUID: "https://sukebei.nyaa.si/view/124", Key: "nyaa:124"},
			},
			wantURL: "https://nyaa.si/download/42.torrent",
		},
		"ab keeps only the canonical-host GUID": {
			scope: upstreamAB,
			feed: []journalItem{
				{Title: "canonical", GUID: "https://animebytes.tv/torrents.php?id=1&torrentid=777", Key: "ab:777"},
				{Title: "foreign", GUID: "https://evil.example/torrents.php?id=1&torrentid=888", Key: "ab:888"},
			},
			wantURL: "https://animebytes.tv/torrent/777/download/PASSKEY",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "feed")
			snap := &snapshot{Owners: owns()}
			if tc.scope == upstreamNyaa {
				snap.NyaaFeed = tc.feed
			} else {
				snap.ABFeed = tc.feed
			}
			writeSnapshotFile(t, path, snap)
			ix := startedIndexer(t, path, bothTrackers(), slog.New(slog.DiscardHandler))

			got := ix.feedFor(tc.scope, requesterAny, ix.liveConfig())
			if len(got) != 1 {
				t.Fatalf("%s feed = %d items (%+v), want only the canonical-host item", tc.scope, len(got), got)
			}
			if got[0].Title != "canonical" {
				t.Errorf("kept item = %q, want canonical", got[0].Title)
			}
			if got[0].DownloadURL != tc.wantURL {
				t.Errorf("derived download = %q, want %q on the apex tracker", got[0].DownloadURL, tc.wantURL)
			}
		})
	}
}

// TestServingDropsCrossKeyGUIDs pins the GUID-to-Key invariant on the serve
// side (journalIdentityMatches): a stored row whose GUID names a different
// torrent than its key must never be served under that key's curation.
func TestServingDropsCrossKeyGUIDs(t *testing.T) {
	tests := map[string]struct {
		scope    string
		feed     []journalItem
		wantAttr capture.AttrName
	}{
		"nyaa": {
			scope:    upstreamNyaa,
			feed:     []journalItem{{Title: "cross", GUID: "https://nyaa.si/view/666", Key: "nyaa:42"}},
			wantAttr: "nyaa_dropped",
		},
		"ab": {
			scope:    upstreamAB,
			feed:     []journalItem{{Title: "cross", GUID: "https://animebytes.tv/torrents.php?id=1&torrentid=666", Key: "ab:42"}},
			wantAttr: "ab_dropped",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "feed")
			snap := &snapshot{Owners: owns()}
			if tc.scope == upstreamNyaa {
				snap.NyaaFeed = tc.feed
			} else {
				snap.ABFeed = tc.feed
			}
			writeSnapshotFile(t, path, snap)
			log, rec := capture.New()
			ix := startedIndexer(t, path, bothTrackers(), log)

			if got := ix.feedFor(tc.scope, requesterAny, ix.liveConfig()); len(got) != 0 {
				t.Errorf("%s feed = %d items (%+v), want 0", tc.scope, len(got), got)
			}
			if v, ok := rec.AttrValue(msgItemsDropped, tc.wantAttr); !ok || v != "1" {
				t.Errorf("%s = %q (found %v), want 1", tc.wantAttr, v, ok)
			}
		})
	}
}

// TestServingDropsUserinfoBearingGUID pins that a GUID carrying userinfo is
// refused through journalIdentityMatches, so a change to the shared key
// derivation cannot republish a credential-shaped URL as the RSS <guid>.
func TestServingDropsUserinfoBearingGUID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	writeSnapshotFile(t, path, &snapshot{
		Owners:   owns(),
		NyaaFeed: []journalItem{{Title: "planted", GUID: "https://evil@nyaa.si/view/42", Key: "nyaa:42"}},
	})
	log, rec := capture.New()
	ix := startedIndexer(t, path, &Config{Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}, log)

	if got := ix.feedFor(upstreamNyaa, requesterAny, ix.liveConfig()); len(got) != 0 {
		t.Errorf("nyaa feed = %d items (%+v), want 0", len(got), got)
	}
	if v, ok := rec.AttrValue(msgItemsDropped, "nyaa_dropped"); !ok || v != "1" {
		t.Errorf("nyaa_dropped = %q (found %v), want 1", v, ok)
	}
}

// TestServingDerivesABDownloadURLsFromCurrentPasskey pins the credential
// policy: no passkey is stored, so every AB link is derived from the GUID and
// the passkey the request captured. A rotation takes effect at the next read,
// no passkey serves no AB item, and an item whose GUID yields no torrent id is
// dropped.
func TestServingDerivesABDownloadURLsFromCurrentPasskey(t *testing.T) {
	entries := []seadex.Entry{{
		AniListID: 154587,
		Torrents: []seadex.Torrent{{
			Tracker: "AB", URL: "/torrents.php?id=86576&torrentid=1167293", InfoHash: "<redacted>",
			IsBest: true, ReleaseGroup: "PMR",
			Files: []seadex.File{{Length: 1, Name: "Frieren - S01E01 (BD Remux 1080p) [PMR].mkv"}},
		}},
	}}
	path := filepath.Join(t.TempDir(), "feed")
	seedEmptyFeed(t, path)
	if err := newTestWriter(t, path, "OLD_PASSKEY", true).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
		t.Fatalf("rebuild: %v", err)
	}

	t.Run("rotated passkey", func(t *testing.T) {
		ix := startedIndexer(t, path, &Config{Upstreams: on(UpstreamConfig{ABTorznabURL: "http://prowlarr/2/api", ABPasskey: "NEW_PASSKEY"})}, nil)
		got := ix.feedFor(upstreamAB, requesterAny, ix.liveConfig())
		if len(got) != 1 {
			t.Fatalf("ab feed = %d items, want 1", len(got))
		}
		if want := "https://animebytes.tv/torrent/1167293/download/NEW_PASSKEY"; got[0].DownloadURL != want {
			t.Errorf("ab download = %q, want %q", got[0].DownloadURL, want)
		}
	})
	t.Run("no passkey", func(t *testing.T) {
		ix := startedIndexer(t, path, &Config{Upstreams: on(UpstreamConfig{ABTorznabURL: "http://prowlarr/2/api"})}, nil)
		if got := ix.feedFor(upstreamAB, requesterAny, ix.liveConfig()); len(got) != 0 {
			t.Errorf("ab feed without a passkey = %d items, want 0", len(got))
		}
		if got := ix.journal(upstreamAB); len(got) != 1 || got[0].DownloadURL != "" {
			t.Errorf("ab journal = %+v, want its one item kept with no link", got)
		}
	})
	t.Run("underivable item", func(t *testing.T) {
		noID := filepath.Join(t.TempDir(), "feed")
		writeSnapshotFile(t, noID, &snapshot{
			Owners: owns(),
			ABFeed: []journalItem{{Title: "no id", GUID: "https://animebytes.tv/torrents.php?id=1", Key: "ab:1"}},
		})
		ix := startedIndexer(t, noID, &Config{Upstreams: on(UpstreamConfig{ABTorznabURL: "http://prowlarr/2/api", ABPasskey: "NEW_PASSKEY"})}, slog.New(slog.DiscardHandler))
		if got := ix.feedFor(upstreamAB, requesterAny, ix.liveConfig()); len(got) != 0 {
			t.Errorf("ab feed with an underivable item = %d items, want 0", len(got))
		}
	})
}

// TestServingDropsCountOnly: the drop warning counts the dropped items and
// names none of them, since a dropped row is one that failed the identity
// check and its GUID is upstream text.
func TestServingDropsCountOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	feed := make([]journalItem, 0, 4)
	for i := range 4 {
		id := strconv.Itoa(i)
		feed = append(feed, journalItem{Title: "dropped " + id, GUID: "https://evil.example/view/" + id, Key: "nyaa:" + id})
	}
	writeSnapshotFile(t, path, &snapshot{Owners: owns(), NyaaFeed: feed})
	log, rec := capture.New()
	startedIndexer(t, path, &Config{Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}, log)

	if n := rec.Count(msgItemsDropped); n != 1 {
		t.Fatalf("drop warnings = %d, want 1; log:\n%s", n, strings.Join(rec.Messages(), "\n"))
	}
	if got, ok := rec.AttrValue(msgItemsDropped, "nyaa_dropped"); !ok || got != "4" {
		t.Errorf("nyaa_dropped = %q (found %v), want 4", got, ok)
	}
	if v, ok := rec.Attr(msgItemsDropped, "sample_guids"); ok {
		t.Errorf("the drop warning names dropped GUIDs: %v", v)
	}
}

// TestServingHealthyFeedLogsNoDrop pins the absence side of the drop warning.
func TestServingHealthyFeedLogsNoDrop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	past := time.Now().UTC().Add(-time.Hour)
	writeSnapshotFile(t, path, &snapshot{
		Owners:   owns(),
		NyaaFeed: []journalItem{{Title: "nyaa", GUID: "https://nyaa.si/view/42", Key: "nyaa:42", FirstSeen: past}},
		ABFeed:   []journalItem{{Title: "ab", GUID: "https://animebytes.tv/torrents.php?id=1&torrentid=777", Key: "ab:777", FirstSeen: past}},
	})
	log, rec := capture.New()
	ix := startedIndexer(t, path, bothTrackers(), log)

	if got := len(ix.feedFor(upstreamNyaa, requesterAny, ix.liveConfig())) + len(ix.feedFor(upstreamAB, requesterAny, ix.liveConfig())); got != 2 {
		t.Fatalf("served %d items, want 2", got)
	}
	if n := rec.Count(msgItemsDropped); n != 0 {
		t.Errorf("a healthy feed logged the drop warning %d times, want 0", n)
	}
}

// TestStartSnapshotOnAnEmptyStoreServesThePlaceholder pins the fresh-install
// start: an empty store is a first boot, not a fault, so the feed answers
// with the lone placeholder an arr's add/test needs rather than the
// unavailable Torznab error.
func TestStartSnapshotOnAnEmptyStoreServesThePlaceholder(t *testing.T) {
	ix := startedIndexer(t, filepath.Join(t.TempDir(), "feed"), &Config{Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api", ProwlarrAPIKey: "k"})}, nil)

	items, stats, fault := ix.query(t.Context(), url.Values{}, upstreamNyaa, ix.liveConfig())
	if fault != nil {
		t.Errorf("fresh-install RSS fault = %+v, want none", fault)
	}
	if len(items) != 1 || items[0].GUID != bootstrapGUID || !stats.answered || !stats.feed {
		t.Errorf("fresh-install RSS = %+v, stats %+v, want an answered feed with the lone placeholder", items, stats)
	}
}
