package indexer

import (
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// Abort vs report in this file: a t.Fatal* that reports a VALUE MISMATCH is a
// t.Errorf, so one run names every wrong value in the cluster instead of stopping
// at the first. It stays a t.Fatal* when (a) a later line indexes or dereferences
// what the check guards, so converting would trade a named failure for a panic;
// (b) the check establishes the object its siblings read, so continuing asserts
// against a known-bad fixture; (c) a sibling would pass VACUOUSLY once it fails;
// (d) the body is a rapid property or a fuzz target, whose harness re-runs it
// while shrinking; or (e) continuing risks a synctest deadlock or a blocked send.

// TestRebuildPersistsPairRelation pins that the persisted curation set
// carries the hash/key pair relation lookup's cross-torrent gate reads: a
// torrent with both identity signals records its exact pair, and the map is
// persisted non-nil (even when empty) so a freshly written snapshot never
// falls back to the weaker legacy per-signal gate.
func TestRebuildPersistsPairRelation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	seedEmptyFeed(t, path)
	entries := []seadex.Entry{{
		AniListID: 9,
		Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/42",
			InfoHash: "abcdef1234567890abcdef1234567890abcdef12", IsBest: true,
			Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
		}},
	}}
	if err := newTestWriter(t, path, "passkey", false).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if byPairOf(&snap) == nil {
		t.Fatal("by_pair missing from the stored curation (readers would fall back to the legacy per-signal gate)")
	}
	if !byPairOf(&snap)[pairKey("abcdef1234567890abcdef1234567890abcdef12", "nyaa:42")] {
		t.Errorf("by_pair missing the same-torrent hash/key pair: %v", byPairOf(&snap))
	}
}

// TestRebuildJournalsAFilmTwinAsOneRecord pins that the twin is a render-time
// expansion of ONE stored record: a film filed under a Sonarr series with a
// named special episode journals one item carrying SonarrTitle and SonarrGUID,
// the feed has one row, and the publication log records the release's own
// identity only - the twin GUID is never a publication of its own.
func TestRebuildJournalsAFilmTwinAsOneRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	seedEmptyFeed(t, path)
	entries := []seadex.Entry{{
		AniListID: 21519,
		Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/2133634", IsBest: true, ReleaseGroup: "G",
			Files: []seadex.File{{Length: 7, Name: "Lelouch of the Resurrection (1080p) [G].mkv"}},
		}},
	}}
	info := func(int) EntryInfo {
		return EntryInfo{Title: "Lelouch of the Resurrection", Kind: KindMovie, TvdbID: 79525, TwinEpisodes: []int{4}, SeriesTitle: "Code Geass"}
	}
	if err := newTestWriter(t, path, "", false).rebuild(t.Context(), entries, FeedInfo{Entry: info}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 {
		t.Fatalf("nyaa feed = %d rows, want 1: the twin is expanded at render, never journaled: %v", len(snap.NyaaFeed), feedKeys(snap.NyaaFeed))
	}
	it := snap.NyaaFeed[0]
	if it.SonarrTitle != "Code Geass S00E04 1080p [G]" {
		t.Errorf("SonarrTitle = %q, want %q", it.SonarrTitle, "Code Geass S00E04 1080p [G]")
	}
	if it.SonarrGUID != "https://nyaa.si/view/2133634#sonarr" {
		t.Errorf("SonarrGUID = %q, want %q", it.SonarrGUID, "https://nyaa.si/view/2133634#sonarr")
	}
	if got := slices.Sorted(maps.Keys(snap.Published)); !slices.Equal(got, []string{"nyaa:2133634"}) {
		t.Errorf("published = %v, want exactly the release's own identity [nyaa:2133634]", got)
	}
}

// TestApplyTitlesLeavesTheTwinTitleAlone pins that the title harvest writes
// Title only: a harvested real title upgrades the served title while the film
// twin's SonarrTitle, which Sonarr's parser needs in its exact "<Series> S00Exx"
// shape, is untouched.
func TestApplyTitlesLeavesTheTwinTitleAlone(t *testing.T) {
	items := []journalItem{{
		Title: "Lelouch of the Resurrection 1080p [G]", Key: "nyaa:2133634",
		SonarrTitle: "Code Geass S00E04 1080p [G]", SonarrGUID: "https://nyaa.si/view/2133634#sonarr",
	}}
	applyTitles(items, map[string]string{"nyaa:2133634": "[G] Code Geass Lelouch of the Re;surrection [1080p]"}, titleAudit{})
	if items[0].Title != "[G] Code Geass Lelouch of the Re;surrection [1080p]" {
		t.Errorf("Title = %q, want the harvested title applied", items[0].Title)
	}
	if items[0].SonarrTitle != "Code Geass S00E04 1080p [G]" {
		t.Errorf("SonarrTitle = %q, want it unchanged by the harvest", items[0].SonarrTitle)
	}
	if items[0].SonarrGUID != "https://nyaa.si/view/2133634#sonarr" {
		t.Errorf("SonarrGUID = %q, want it unchanged by the harvest", items[0].SonarrGUID)
	}
}

// TestRebuildWarnsWhenABPasskeyMissing pins the operator nudge: a rebuild that
// meets AnimeBytes releases with no configured passkey still writes the snapshot
// (Nyaa unaffected) and logs ONE warning carrying the count of AB releases it
// could not turn into a grabbable link, so the operator learns why the AB RSS
// feed is empty. Those releases are neither journaled nor published (see
// TestRebuildDefersNewABItemUntilPasskeyArrives), which is what makes the
// nudge's implied recovery real. The logger is
// injected via NewFeedWriter, so no slog.Default swap is needed.
func TestRebuildWarnsWhenABPasskeyMissing(t *testing.T) {
	log, rec := capture.New()
	path := filepath.Join(t.TempDir(), "feed")
	seedEmptyFeed(t, path)
	entries := []seadex.Entry{{
		AniListID: 9,
		Torrents: []seadex.Torrent{
			{
				Tracker: "AB", URL: "/torrents.php?id=1&torrentid=123", IsBest: true,
				Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
			},
			{
				Tracker: "Nyaa", URL: "https://nyaa.si/view/42", IsBest: true,
				Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
			},
		},
	}}
	w := NewFeedWriter(onStore(t, path, &FeedWriterConfig{Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api", ABTorznabURL: "http://prowlarr/2/api"})}), log, nil)
	if err := w.rebuild(t.Context(), entries, FeedInfo{}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if !rec.Contains("ab RSS feed empty of grabbable links") {
		t.Errorf("missing passkey warning not logged; log output:\n%s", strings.Join(rec.Messages(), "\n"))
	}
	if v, ok := rec.AttrValue("ab RSS feed empty of grabbable links", "ab_releases_skipped"); !ok || v != "1" {
		t.Errorf("warning does not carry ab_releases_skipped=1 (got %q, found=%v); log output:\n%s", v, ok, strings.Join(rec.Messages(), "\n"))
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 {
		t.Errorf("nyaa feed = %d items, want 1 (Nyaa unaffected by the AB skip)", len(snap.NyaaFeed))
	}
}

// TestRebuildNoPasskeyWarnWithoutABIntent pins the WARN gate: a deployment with
// no AB Torznab URL (a Nyaa-only operator) skips the missing-passkey nudge even
// though newly curated AB releases were skipped, so the per-cycle log does not
// nag about a tracker the operator opted out of.
func TestRebuildNoPasskeyWarnWithoutABIntent(t *testing.T) {
	log, rec := capture.New()
	path := filepath.Join(t.TempDir(), "feed")
	seedEmptyFeed(t, path)
	entries := []seadex.Entry{{
		AniListID: 9,
		Torrents: []seadex.Torrent{{
			Tracker: "AB", URL: "/torrents.php?id=1&torrentid=123", IsBest: true,
			Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
		}},
	}}
	if err := NewFeedWriter(onStore(t, path, &FeedWriterConfig{Upstreams: on(UpstreamConfig{})}), log, nil).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if rec.Contains("ab RSS feed empty of grabbable links") {
		t.Errorf("passkey warning logged without AB intent; log output:\n%s", strings.Join(rec.Messages(), "\n"))
	}
}

// TestRebuildUnconfiguredABPersistsNoABFeed pins the write side of the
// README's per-tracker off switch: with AnimeBytes unconfigured (an empty
// ab_torznab_url) but a passkey still set, a rebuild must persist NO
// AnimeBytes feed - the passkey must not land on disk in synthesized download
// links for a tracker the operator turned off - while the curation set and the
// Nyaa feed are unaffected. Construction stays SILENT about the half-configured
// intent (see the comment on the assertion below).
func TestRebuildUnconfiguredABPersistsNoABFeed(t *testing.T) {
	log, rec := capture.New()
	path := filepath.Join(t.TempDir(), "feed")
	seedEmptyFeed(t, path)
	entries := []seadex.Entry{{
		AniListID: 9,
		Torrents: []seadex.Torrent{
			{
				Tracker: "AB", URL: "/torrents.php?id=1&torrentid=123", IsBest: true,
				Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
			},
			{
				Tracker: "Nyaa", URL: "https://nyaa.si/view/42", IsBest: true,
				Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
			},
		},
	}}
	if err := NewFeedWriter(onStore(t, path, &FeedWriterConfig{Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api", ABPasskey: "SECRETPASSKEY"})}), log, nil).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if storedBytesContain(t, path, "SECRETPASSKEY") {
		t.Error("the store holds the passkey for an unconfigured AB tracker")
	}
	snap := readSnapshotFile(t, path)
	if len(snap.ABFeed) != 0 {
		t.Errorf("ab_feed = %d items, want 0 (unconfigured tracker's feed must not be built)", len(snap.ABFeed))
	}
	if len(snap.NyaaFeed) != 1 {
		t.Errorf("nyaa_feed = %d items, want 1 (the configured tracker is unaffected)", len(snap.NyaaFeed))
	}
	if len(byKeyOf(&snap)) == 0 {
		t.Error("curation set empty: the search index must still cover AB releases (search rides Prowlarr, no passkey)")
	}
	if !snap.Published["ab:123"] {
		t.Errorf("publication log missing the skipped AB identity (it must not journal later as new): %v", snap.Published)
	}
	// A passkey parked with no ab_torznab_url is a deliberate off switch, so
	// construction must stay silent about it: a WARN here re-fired on every pass.
	if rec.Contains("indexer.ab_passkey is set but indexer.ab_torznab_url is empty") {
		t.Errorf("the writer reported a parked AnimeBytes passkey; log output:\n%s",
			strings.Join(rec.Messages(), "\n"))
	}
}

// TestRebuildPersistsABItemsGUIDOnly pins the at-rest credential contract: a
// rebuild with a CONFIGURED AnimeBytes passkey journals AB releases yet stores
// them GUID-only - the store file holds ZERO occurrences of the passkey - while a
// server starting from that store with the same passkey still serves the AB item
// with its derived download link, so keeping the credential off disk costs the
// served feed nothing.
func TestRebuildPersistsABItemsGUIDOnly(t *testing.T) {
	const passkey = "SUPERSECRETPASSKEY123"
	path := filepath.Join(t.TempDir(), "feed")
	seedEmptyFeed(t, path)
	entries := []seadex.Entry{{
		AniListID: 154587,
		Torrents: []seadex.Torrent{
			{
				Tracker: "AB", URL: "/torrents.php?id=86576&torrentid=1167293", IsBest: true,
				Files: []seadex.File{{Length: 1, Name: "Frieren - S01E01 (BD Remux 1080p) [PMR].mkv"}},
			},
			{
				Tracker: "Nyaa", URL: "https://nyaa.si/view/1961373", IsBest: true,
				Files: []seadex.File{{Length: 1, Name: "Frieren - S01E01 (BD Remux 1080p) [PMR].mkv"}},
			},
		},
	}}
	w := NewFeedWriter(onStore(t, path, &FeedWriterConfig{Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api", ABPasskey: passkey, ABTorznabURL: "http://prowlarr/2/api"})}), nil, nil)
	if err := w.rebuild(t.Context(), entries, FeedInfo{}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}

	if storedBytesContain(t, path, passkey) {
		t.Error("the store holds the AB passkey, want it absent")
	}
	snap := readSnapshotFile(t, path)
	if len(snap.ABFeed) != 1 || len(snap.NyaaFeed) != 1 {
		t.Fatalf("feeds: ab=%d nyaa=%d, want 1 and 1", len(snap.ABFeed), len(snap.NyaaFeed))
	}
	if got, want := snap.ABFeed[0].GUID, "https://animebytes.tv/torrents.php?id=86576&torrentid=1167293"; got != want {
		t.Errorf("stored AB GUID = %q, want %q (the server derives the link from it)", got, want)
	}

	ix := startedIndexer(t, path, &Config{Keys: envKey("k"), Upstreams: on(UpstreamConfig{ABTorznabURL: "http://prowlarr/2/api", ABPasskey: passkey})}, nil)
	served := ix.feedFor(upstreamAB, requesterAny, ix.liveConfig())
	if len(served) != 1 {
		t.Fatalf("served ab feed = %d items, want 1", len(served))
	}
	if want := "https://animebytes.tv/torrent/1167293/download/" + passkey; served[0].DownloadURL != want {
		t.Errorf("served ab download = %q, want %q (derived from GUID + configured passkey)", served[0].DownloadURL, want)
	}
}

// TestRebuildDropsOversizedItem pins the shared persisted-item limits at the
// creation choke point. A torrent whose synthesized field blows
// maxPersistedFieldBytes (here a file-less torrent whose feed title falls back to
// an oversized release group) is dropped as unresolvable rather than persisted -
// one such value could otherwise pass the whole-snapshot size bound and OOM the
// reader's XML render. Nothing was published, so nothing is recorded: an
// over-limit field is an upstream DATA property and the publication log is never
// pruned, so recording it would deny the corrected record RSS exposure forever.
func TestRebuildDropsOversizedItem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	seedEmptyFeed(t, path)
	entries := []seadex.Entry{{
		AniListID: 9,
		Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/42", IsBest: true,
			ReleaseGroup: strings.Repeat("a", maxPersistedFieldBytes+1),
		}},
	}}
	if err := NewFeedWriter(onStore(t, path, &FeedWriterConfig{Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}), nil, nil).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 {
		t.Errorf("nyaa_feed has %d items, want the oversized item dropped as unresolvable", len(snap.NyaaFeed))
	}
	if snap.Published["nyaa:42"] {
		t.Errorf("publication log recorded the dropped torrent though nothing was served: %v; "+
			"a corrected upstream record must still be able to journal as new", snap.Published)
	}
}

// TestRebuildExcludesCurationWarnedTorrents pins the feed-side exclusion gate
// under a CONFIGURED policy (`broken`/`incomplete`: [feed], see
// feedExcludesWarnings): an excluded torrent is dropped from the search curation
// set (a Prowlarr result matching it is purged as uncurated), never journaled onto
// RSS, and deliberately NOT recorded in the publication log - so a later rebuild
// with the tag gone journals it as newly grabbable curation - while a kept sibling
// flows through untouched and the snapshot log line counts the exclusion. The
// default excludes nothing (TestRebuildKeepsCurationWarnedTorrentsByDefault).
func TestRebuildExcludesCurationWarnedTorrents(t *testing.T) {
	log, rec := capture.New()
	path := filepath.Join(t.TempDir(), "feed")
	seedEmptyFeed(t, path)
	warnedTorrent := seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/41", IsBest: true,
		InfoHash: strings.Repeat("a", 40),
		Tags:     []string{"dual", "Broken"},
		Files:    []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [W].mkv"}},
	}
	entries := []seadex.Entry{{
		AniListID: 7,
		Torrents: []seadex.Torrent{
			warnedTorrent,
			{
				Tracker: "Nyaa", URL: "https://nyaa.si/view/42", IsBest: true,
				Files: []seadex.File{{Length: 1, Name: "Show - S01E02 (1080p) [G].mkv"}},
			},
		},
	}}
	if err := newLoggedExcludingTestWriter(t, path, log).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if _, ok := byKeyOf(&snap)["nyaa:41"]; ok {
		t.Error("curation set contains the warned torrent's key (searches would serve it)")
	}
	if _, ok := byHashOf(&snap)[warnedTorrent.InfoHash]; ok {
		t.Error("curation set contains the warned torrent's info hash (searches would serve it)")
	}
	if _, ok := byKeyOf(&snap)["nyaa:42"]; !ok {
		t.Error("curation set lost the unwarned sibling")
	}
	if len(snap.NyaaFeed) != 1 || snap.NyaaFeed[0].Key != "nyaa:42" {
		t.Errorf("nyaa feed = %+v, want only the unwarned nyaa:42", snap.NyaaFeed)
	}
	if snap.Published["nyaa:41"] || snap.Published[warnedTorrent.InfoHash] {
		t.Errorf("publication log recorded the warned torrent (un-warning could never journal it): %v", snap.Published)
	}
	if v, ok := rec.AttrValue("feed journal counts", "warned_excluded"); !ok || v != "1" {
		t.Errorf("snapshot log line warned_excluded = %q (found=%v), want \"1\"; log output:\n%s", v, ok, strings.Join(rec.Messages(), "\n"))
	}

	// The tag is gone upstream: the torrent was never folded into the seen
	// ledger, so it now journals as NEW - the moment it first became
	// grabbable curation is when the arrs should see it on RSS.
	entries[0].Torrents[0].Tags = []string{"dual"}
	if err := newExcludingTestWriter(t, path).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
		t.Fatalf("second Rebuild: %v", err)
	}
	snap = readSnapshotFile(t, path)
	if _, ok := byKeyOf(&snap)["nyaa:41"]; !ok {
		t.Error("curation set missing the un-warned torrent after the warning lifted")
	}
	keys := make([]string, 0, len(snap.NyaaFeed))
	for i := range snap.NyaaFeed {
		keys = append(keys, snap.NyaaFeed[i].Key)
	}
	if !slices.Contains(keys, "nyaa:41") {
		t.Errorf("nyaa feed after un-warning = %v, want it to journal nyaa:41 as new", keys)
	}
}

// TestRebuildKeepsCurationWarnedTorrentsByDefault pins the feed surface's DEFAULT:
// with no exclusions configured (the shipped default, and the operator's explicit
// choice) a torrent SeaDex tags Broken IS curated, IS journaled onto RSS, and IS
// recorded in the publication log, so Sonarr/Radarr see it and decide for
// themselves. A report-only exclusion is asserted here too, so a `broken:
// [report]` policy provably leaves the feed alone - the three surfaces are
// independent.
func TestRebuildKeepsCurationWarnedTorrentsByDefault(t *testing.T) {
	warnedEntries := func() []seadex.Entry {
		return []seadex.Entry{{
			AniListID: 7,
			Torrents: []seadex.Torrent{{
				Tracker: "Nyaa", URL: "https://nyaa.si/view/41", IsBest: true,
				InfoHash: strings.Repeat("a", 40),
				Tags:     []string{"dual", "Broken"},
				Files:    []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [W].mkv"}},
			}},
		}}
	}
	assertServed := func(t *testing.T, w *FeedWriter, path string, tags tagfilter.Filter) {
		t.Helper()
		if err := w.rebuild(t.Context(), warnedEntries(), FeedInfo{Tags: tags}); err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		snap := readSnapshotFile(t, path)
		if _, ok := byKeyOf(&snap)["nyaa:41"]; !ok {
			t.Error("curation set is missing the Broken torrent; searches must serve it when nothing filters the feed")
		}
		if _, ok := byHashOf(&snap)[strings.Repeat("a", 40)]; !ok {
			t.Error("curation set is missing the Broken torrent's info hash")
		}
		if len(snap.NyaaFeed) != 1 || snap.NyaaFeed[0].Key != "nyaa:41" {
			t.Errorf("nyaa feed = %+v, want the Broken torrent journaled onto RSS", snap.NyaaFeed)
		}
		if !snap.Published["nyaa:41"] {
			t.Errorf("publication log = %v, want the served torrent recorded", snap.Published)
		}
	}

	t.Run("no exclude_tags configured", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "feed")
		seedEmptyFeed(t, path)
		assertServed(t, newTestWriter(t, path, "", false), path, tagfilter.Filter{})
	})

	t.Run("a report-only exclusion leaves the feed alone", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "feed")
		seedEmptyFeed(t, path)
		reportOnly := tagfilter.New(map[string][]tagfilter.Surface{"broken": {tagfilter.SurfaceReport}})
		assertServed(t, newTestWriter(t, path, "", false), path, reportOnly)
	})
}

// TestRebuildWarnedTorrentIdentityWinsAcrossEntries pins the identity-level
// exclusion scope under a CONFIGURED policy (feedExcludesWarnings): a torrent on
// several SeaDex entries where only ONE occurrence carries the Broken/Incomplete
// tag is excluded from both the search curation set and the RSS journal, so the
// two indexer paths cannot disagree about whether it is grabbable. The unwarned
// duplicate carries a DIFFERENT journal key and shares only the info hash, and is
// seeded as a PREVIOUSLY JOURNALED item, so the test fails if either the warned
// collector or the carry-drop key set regresses to key-only matching.
func TestRebuildWarnedTorrentIdentityWinsAcrossEntries(t *testing.T) {
	log, rec := capture.New()
	path := filepath.Join(t.TempDir(), "feed")
	const warnedURL = "https://nyaa.si/view/41"
	const duplicateURL = "https://nyaa.si/view/99"
	hash := strings.Repeat("a", 40)
	// The duplicate was journaled BEFORE its sibling occurrence was warned:
	// its carried item must be retracted through the carry-drop key set even
	// though its own occurrence never carries the Broken tag.
	writeSnapshotFile(t, path, &snapshot{
		Owners:    owns(keyed("nyaa:99", true)),
		Published: map[string]bool{},
		NyaaFeed: []journalItem{
			{Title: "Show - S01 (1080p) [W]", GUID: duplicateURL, DownloadURL: "https://nyaa.si/download/99.torrent", PubDate: time.Now().UTC(), Key: "nyaa:99", AniListID: 8, FirstSeen: time.Now().UTC()},
		},
	})
	entries := []seadex.Entry{
		{
			AniListID: 7,
			Torrents: []seadex.Torrent{{
				Tracker: "Nyaa", URL: warnedURL, IsBest: true, InfoHash: hash,
				Tags:  []string{"dual", "Broken"},
				Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [W].mkv"}},
			}},
		},
		{
			AniListID: 8,
			Torrents: []seadex.Torrent{{
				Tracker: "Nyaa", URL: duplicateURL, IsBest: true, InfoHash: hash,
				Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [W].mkv"}},
			}},
		},
	}
	if err := newLoggedExcludingTestWriter(t, path, log).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if _, ok := byKeyOf(&snap)["nyaa:41"]; ok {
		t.Error("curation set marks the warned identity via its unwarned duplicate (searches would serve it)")
	}
	if _, ok := byKeyOf(&snap)["nyaa:99"]; ok {
		t.Error("curation set marks the warned bytes through a different-key duplicate")
	}
	if _, ok := byHashOf(&snap)[hash]; ok {
		t.Error("curation set marks the warned identity's info hash via its unwarned duplicate")
	}
	if len(snap.NyaaFeed) != 0 {
		t.Errorf("nyaa feed = %+v, want empty (a warned identity must not journal, and the carried duplicate must be retracted)", snap.NyaaFeed)
	}
	if snap.Published["nyaa:41"] || snap.Published["nyaa:99"] || snap.Published[hash] {
		t.Errorf("publication log recorded the warned identity (un-warning could never journal it): %v", snap.Published)
	}
	if v, ok := rec.AttrValue("feed journal counts", "journal_warned_dropped"); !ok || v != "1" {
		t.Errorf("snapshot log line journal_warned_dropped = %q (found=%v), want \"1\" (the carried duplicate); log output:\n%s", v, ok, strings.Join(rec.Messages(), "\n"))
	}
}

// TestRebuildDropsCarriedJournalItemBecomingWarned pins the carry-side gate
// under a CONFIGURED policy (feedExcludesWarnings):
// a previously journaled item whose torrent has SINCE been tagged
// Broken/Incomplete is dropped from the journal - unlike a
// curated-then-replaced torrent, which keeps its stored render - so the arrs
// cannot grab a release the curators now warn against, and the drop is
// counted on the snapshot log line.
func TestRebuildDropsCarriedJournalItemBecomingWarned(t *testing.T) {
	log, rec := capture.New()
	path := filepath.Join(t.TempDir(), "feed")
	writeSnapshotFile(t, path, &snapshot{
		Owners:    owns(keyed("nyaa:42", true)),
		Published: map[string]bool{"nyaa:42": true},
		NyaaFeed: []journalItem{
			{Title: "Show - S01 (1080p) [G]", GUID: "https://nyaa.si/view/42", DownloadURL: "https://nyaa.si/download/42.torrent", PubDate: time.Now().UTC(), Key: "nyaa:42", AniListID: 7, FirstSeen: time.Now().UTC()},
		},
	})
	entries := []seadex.Entry{{
		AniListID: 7,
		Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/42", IsBest: true,
			Tags:  []string{"Incomplete"},
			Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
		}},
	}}
	if err := newLoggedExcludingTestWriter(t, path, log).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 {
		t.Errorf("nyaa feed = %+v, want empty (the carried item's torrent is now warned)", snap.NyaaFeed)
	}
	if _, ok := byKeyOf(&snap)["nyaa:42"]; ok {
		t.Error("curation set still marks the now-warned torrent")
	}
	if v, ok := rec.AttrValue("feed journal counts", "journal_warned_dropped"); !ok || v != "1" {
		t.Errorf("snapshot log line journal_warned_dropped = %q (found=%v), want \"1\"; log output:\n%s", v, ok, strings.Join(rec.Messages(), "\n"))
	}
}

// TestValidPersistedItemRejectsNegativeCounts pins the numeric arm of the
// journal gate: both producers guarantee non-negative size/seeders/leechers
// (toItem clamps, payload.TotalSize floors at 0), so a negative value is a
// render defect, refused rather than stored as an invalid enclosure length or
// peer count.
func TestValidPersistedItemRejectsNegativeCounts(t *testing.T) {
	tests := map[string]journalItem{
		"negative size":     {item: item{Title: "x", Size: -1}},
		"negative seeders":  {item: item{Title: "x", Seeders: -1}},
		"negative leechers": {item: item{Title: "x", Leechers: -1}},
	}
	for name, it := range tests {
		t.Run(name, func(t *testing.T) {
			if validPersistedItem(&it) {
				t.Errorf("validPersistedItem(%s) = true, want false", name)
			}
		})
	}
	ok := journalItem{Title: "x"}
	if !validPersistedItem(&ok) {
		t.Error("validPersistedItem(zero counts) = false, want true")
	}
}

// TestValidPersistedItemRejectsNonPositiveCategories pins that the journal
// gate rejects a category list carrying a non-positive Torznab id: both
// producers only ever union positive ids (catTV/catAnime/catMovies), so a zero
// or negative entry is a render defect. Storing it would let a
// non-empty-but-all-invalid list disable filterByCats' uncategorized fallback
// and turn a real release into a false no-match.
func TestValidPersistedItemRejectsNonPositiveCategories(t *testing.T) {
	for name, categories := range map[string][]int{
		"zero":     {0},
		"negative": {-1},
		"mixed":    {catAnime, 0},
	} {
		t.Run(name, func(t *testing.T) {
			it := journalItem{Title: "x", Categories: categories}
			if validPersistedItem(&it) {
				t.Errorf("validPersistedItem(Categories=%v) = true, want false", categories)
			}
		})
	}
}

// TestValidPersistedItemRejectsOversizedCategoryList pins the list-length arm
// of the shared persisted-item limits: both producers union at most the three
// Torznab ids the feed uses (catTV/catAnime/catMovies), so a category list
// past maxPersistedCategories is refused before it is stored. A list at the
// limit stays accepted (the bound rejects strictly above, not at).
func TestValidPersistedItemRejectsOversizedCategoryList(t *testing.T) {
	over := make([]int, maxPersistedCategories+1)
	for i := range over {
		over[i] = catAnime
	}
	it := journalItem{Title: "x", Categories: over}
	if validPersistedItem(&it) {
		t.Errorf("validPersistedItem(%d categories) = true, want false", len(over))
	}
	atLimit := journalItem{Title: "x", Categories: over[:maxPersistedCategories]}
	if !validPersistedItem(&atLimit) {
		t.Errorf("validPersistedItem(%d categories) = false, want true (an at-limit list is valid)", maxPersistedCategories)
	}
}

// TestValidPersistedItemAcceptsMaxFieldLength pins the inclusive endpoint of
// the persisted string-field cap: the documented contract rejects only values
// PAST maxPersistedFieldBytes, so an exactly-at-limit field stays valid. The
// oversized-field tests alone leave a boundary slip from `>` to `>=` undetected,
// which would reject every at-limit title the harvest can legitimately produce.
func TestValidPersistedItemAcceptsMaxFieldLength(t *testing.T) {
	atLimit := strings.Repeat("x", maxPersistedFieldBytes)
	it := journalItem{Title: atLimit}
	if !validPersistedItem(&it) {
		t.Errorf("validPersistedItem(Title length %d) = false, want true", len(atLimit))
	}
}

// TestRebuildWarnedIdentityPropagatesTransitively pins the transitive closure in
// collectWarnedIdentities across MORE than one hop: A (Broken, nyaa:1+H1) links B
// (nyaa:2+H1) by hash, and B links C (a nyaa:2 occurrence carrying H2) by key, so
// H2 is only reachable through B, and the entries are ordered so C is scanned
// before B. A previously journaled item whose stored info hash is H2 must be
// retracted through ws.ids; a single-hop regression (a traversal that stops
// expanding after the directly warned nodes) leaves it serving warned bytes on RSS
// while every existing warned-exclusion test still passes.
func TestRebuildWarnedIdentityPropagatesTransitively(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	h1 := strings.Repeat("a", 40)
	h2 := strings.Repeat("b", 40)
	now := time.Now().UTC().Truncate(time.Second)
	writeSnapshotFile(t, path, &snapshot{
		Owners:    owns(),
		Published: map[string]bool{"nyaa:9": true, h2: true},
		NyaaFeed: []journalItem{
			{Title: "Show - S01 (1080p) [G]", GUID: "https://nyaa.si/view/9", InfoHash: h2, PubDate: now, Key: "nyaa:9", AniListID: 5, FirstSeen: now},
		},
	})
	mkv := []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}}
	entries := []seadex.Entry{
		// C first: its shared key nyaa:2 is only warned after B is folded,
		// so folding C's H2 requires a second propagation sweep.
		{AniListID: 3, Torrents: []seadex.Torrent{{Tracker: "Nyaa", URL: "https://nyaa.si/view/2", InfoHash: h2, IsBest: true, Files: mkv}}},
		{AniListID: 2, Torrents: []seadex.Torrent{{Tracker: "Nyaa", URL: "https://nyaa.si/view/2", InfoHash: h1, IsBest: true, Files: mkv}}},
		{AniListID: 1, Torrents: []seadex.Torrent{{Tracker: "Nyaa", URL: "https://nyaa.si/view/1", InfoHash: h1, IsBest: true, Tags: []string{"Broken"}, Files: mkv}}},
	}
	if err := newExcludingTestWriter(t, path).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 {
		t.Errorf("nyaa feed = %+v, want empty (the carried nyaa:9 item stores hash %s, warned only through the key-then-hash chain)", snap.NyaaFeed, h2)
	}
	if _, ok := byHashOf(&snap)[h2]; ok {
		t.Error("curation set marks the transitively warned hash (searches would serve it)")
	}
	if _, ok := byKeyOf(&snap)["nyaa:2"]; ok {
		t.Error("curation set marks the transitively warned key")
	}
}

// TestValidPersistedItemRejectsOversizedFields pins the string-field arm of
// the journal gate across EVERY field it walks, not just Title: each one is
// either rendered into the served Torznab item (whose XML
// escaping expands an ampersand-heavy value ~5x) or compared as identity by
// the writer's carry gates, so dropping any single field from the check would
// let one over-limit value reach renderFeed.
func TestValidPersistedItemRejectsOversizedFields(t *testing.T) {
	over := strings.Repeat("x", maxPersistedFieldBytes+1)
	tests := map[string]journalItem{
		"title":                  {item: item{Title: over}},
		"guid":                   {item: item{Title: "x", GUID: over}},
		"info url":               {item: item{Title: "x", InfoURL: over}},
		"download url":           {item: item{Title: "x", DownloadURL: over}},
		"info hash":              {item: item{Title: "x", InfoHash: over}},
		"download volume factor": {item: item{Title: "x", DownloadVolumeFactor: over}},
		"sonarr twin title":      {item: item{Title: "x", SonarrTitle: over}},
		"sonarr twin guid":       {item: item{Title: "x", SonarrGUID: over}},
		"journal key":            {item: item{Title: "x"}, Key: over},
	}
	for name, it := range tests {
		t.Run(name, func(t *testing.T) {
			if validPersistedItem(&it) {
				t.Errorf("validPersistedItem(oversized %s, %d bytes) = true, want false", name, len(over))
			}
		})
	}
}

// TestRebuildNeverLogsABPasskey pins the LOG side of the at-rest credential
// contract TestRebuildPersistsABItemsGUIDOnly pins on disk: the passkey is a
// per-cycle log hazard too (the pass's log line names AB counts and the
// missing-passkey nudge fires per rebuild), so a full rebuild that journals
// AnimeBytes releases must emit ZERO
// log records - message or attribute - carrying the secret.
func TestRebuildNeverLogsABPasskey(t *testing.T) {
	const passkey = "SUPERSECRETPASSKEY123"
	log, rec := capture.New()
	path := filepath.Join(t.TempDir(), "feed")
	seedEmptyFeed(t, path)
	entries := []seadex.Entry{{
		AniListID: 154587,
		Torrents: []seadex.Torrent{{
			Tracker: "AB", URL: "/torrents.php?id=86576&torrentid=1167293", IsBest: true,
			Files: []seadex.File{{Length: 1, Name: "Frieren - S01E01 (BD Remux 1080p) [PMR].mkv"}},
		}},
	}}
	w := NewFeedWriter(onStore(t, path, &FeedWriterConfig{
		Upstreams: on(UpstreamConfig{ABTorznabURL: "http://prowlarr/2/api", ABPasskey: passkey}),
	}), log, nil)
	if err := w.rebuild(t.Context(), entries, FeedInfo{}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	// The guard is vacuous unless the rebuild actually journaled the AB release
	// (renderJournalItem is what builds the passkey-bearing download link).
	if got := readSnapshotFile(t, path).ABFeed; len(got) != 1 {
		t.Fatalf("ab feed = %d items, want the journaled AB release", len(got))
	}
	if rec.Len() == 0 {
		t.Fatal("no log records captured; the rebuild must at least log the snapshot line")
	}
	for _, r := range rec.Records() {
		if strings.Contains(r.Message, passkey) {
			t.Errorf("log message leaks the AB passkey: %q", r.Message)
		}
		r.Attrs(func(a slog.Attr) bool {
			if strings.Contains(a.Value.String(), passkey) {
				t.Errorf("log attr %q leaks the AB passkey: %q", a.Key, a.Value.String())
			}
			return true
		})
	}
}

// TestRebuildOffTrackerJournalSurvivesAndReturns pins the reversibility of a
// tracker's off switch. A rebuild that skips the carry drops every journaled item
// for that scope while the publication log keeps their identities, so
// journalIfNew reports isNew=false forever and those releases can never reach RSS
// again: disabling AnimeBytes for a few days would permanently lose the un-grabbed
// part of its journal window. So the journal must be CARRIED while the tracker is
// off (it costs nothing at rest - both feeds are stored GUID-only), must not GROW
// while off, and must be servable again on re-enable.
func TestRebuildOffTrackerJournalSurvivesAndReturns(t *testing.T) {
	entries := []seadex.Entry{{
		AniListID: 1,
		Torrents: []seadex.Torrent{{
			Tracker: "AB", URL: "https://animebytes.tv/torrents.php?id=1&torrentid=123",
			IsBest: true, ReleaseGroup: "PMR",
			Files: []seadex.File{{Length: 100, Name: "Show - S01E01 [PMR].mkv"}},
		}},
	}}
	path := filepath.Join(t.TempDir(), "feed")
	seedEmptyFeed(t, path)

	// Tracker ON: the release journals.
	if err := newTestWriter(t, path, "passkey", true).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
		t.Fatalf("Rebuild (AB on): %v", err)
	}
	if got := len(readSnapshotFile(t, path).ABFeed); got != 1 {
		t.Fatalf("ab_feed = %d items after the first rebuild, want 1", got)
	}

	// Tracker OFF: one rebuild must not destroy the journal.
	if err := newTestWriter(t, path, "passkey", false).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
		t.Fatalf("Rebuild (AB off): %v", err)
	}
	off := readSnapshotFile(t, path)
	if len(off.ABFeed) != 1 {
		t.Errorf("ab_feed = %d items while the tracker is off, want the journal carried (1): %+v",
			len(off.ABFeed), off.ABFeed)
	}
	if !off.Published["ab:123"] {
		t.Error("publication log lost the AB identity while the tracker was off")
	}

	// Tracker BACK ON: the item is still there, so it can be served again.
	if err := newTestWriter(t, path, "passkey", true).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
		t.Fatalf("Rebuild (AB re-enabled): %v", err)
	}
	back := readSnapshotFile(t, path)
	if len(back.ABFeed) != 1 {
		t.Errorf("ab_feed = %d items after re-enabling, want the carried journal (1); the off switch must be reversible",
			len(back.ABFeed))
	}
}

// TestRebuildOffTrackerJournalDoesNotGrow pins the other half: while a tracker
// is off its journal shrinks (items keep aging out) but never GROWS, so a
// disabled tracker cannot accumulate releases the operator opted out of.
func TestRebuildOffTrackerJournalDoesNotGrow(t *testing.T) {
	first := []seadex.Entry{{
		AniListID: 1,
		Torrents: []seadex.Torrent{{
			Tracker: "AB", URL: "https://animebytes.tv/torrents.php?id=1&torrentid=123",
			IsBest: true, ReleaseGroup: "PMR",
			Files: []seadex.File{{Length: 100, Name: "Show - S01E01 [PMR].mkv"}},
		}},
	}}
	// A SECOND curated AB release, newly appearing while the tracker is off.
	second := append(append([]seadex.Entry{}, first...), seadex.Entry{
		AniListID: 2,
		Torrents: []seadex.Torrent{{
			Tracker: "AB", URL: "https://animebytes.tv/torrents.php?id=2&torrentid=456",
			IsBest: true, ReleaseGroup: "PMR",
			Files: []seadex.File{{Length: 100, Name: "Other - S01E01 [PMR].mkv"}},
		}},
	})

	path := filepath.Join(t.TempDir(), "feed")
	seedEmptyFeed(t, path)
	if err := newTestWriter(t, path, "passkey", true).rebuild(t.Context(), first, FeedInfo{}); err != nil {
		t.Fatalf("Rebuild (AB on): %v", err)
	}
	if err := newTestWriter(t, path, "passkey", false).rebuild(t.Context(), second, FeedInfo{}); err != nil {
		t.Fatalf("Rebuild (AB off, new release curated): %v", err)
	}

	off := readSnapshotFile(t, path)
	if len(off.ABFeed) != 1 {
		t.Errorf("ab_feed = %d items, want only the carried one: an off tracker's journal must not grow", len(off.ABFeed))
	}
	// The new identity is still recorded, so it is not treated as new later.
	// This is the ONE write to the publication log that is not a publication,
	// and it is deliberate: a disabled tracker is opted out, not refused, so
	// re-enabling it must not journal that tracker's whole curated catalogue as
	// newly curated in one pass (see growJournal).
	if !off.Published["ab:456"] {
		t.Error("publication log missing the release curated while the tracker was off; re-enabling AB would re-broadcast its whole catalogue")
	}
}

// TestCurationProjectionBestWinsAcrossDuplicateOccurrences pins the OR fold in the
// search curation index: one SeaDex torrent can be attached to several entries,
// and search marks a matched Prowlarr result best-or-alt from these maps, so the
// fold must be best-wins in BOTH scan orders. The fold runs at PROJECTION time
// over per-owner votes rather than accumulating destructively into a persisted
// map, which is what keeps it recomputable and makes a best-to-alt demotion
// expressible at all (see TestPerOwnerVotesMakeADemotionRepresentable).
func TestCurationProjectionBestWinsAcrossDuplicateOccurrences(t *testing.T) {
	const hash = "abcdef1234567890abcdef1234567890abcdef12"
	mkv := []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}}
	entries := []seadex.Entry{
		{AniListID: 1, Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/42", InfoHash: hash, Files: mkv,
		}}},
		{AniListID: 2, Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/42", InfoHash: hash, IsBest: true, Files: mkv,
		}}},
	}
	for _, order := range []string{"alt first", "best first"} {
		t.Run(order, func(t *testing.T) {
			set := projectCuration(ownershipOf(entries, noInfo))
			if !set.byHash[hash].isBest {
				t.Errorf("by_hash[%s] = false, want true (best-wins across occurrences)", hash)
			}
			if !set.byKey["nyaa:42"].isBest {
				t.Error(`by_key["nyaa:42"] = false, want true (best-wins across occurrences)`)
			}
			if !set.byPair[pairKey(hash, "nyaa:42")] {
				t.Error("by_pair missing the same-torrent hash/key pair")
			}
		})
		slices.Reverse(entries)
	}
}

// TestSplitCurationWarnedLeavesInputUnmutated pins the aliasing contract the
// feed rebuild depends on: the cycle hands the SAME entries slice to the
// compare pass, so removing a curation-warned torrent must produce a fresh
// Torrents slice rather than filtering in place.
func TestSplitCurationWarnedLeavesInputUnmutated(t *testing.T) {
	mkv := []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [W].mkv"}}
	entries := []seadex.Entry{{AniListID: 7, Torrents: []seadex.Torrent{
		{Tracker: "Nyaa", URL: "https://nyaa.si/view/41", IsBest: true, Tags: []string{"Broken"}, Files: mkv},
		{Tracker: "Nyaa", URL: "https://nyaa.si/view/42", IsBest: true, Files: mkv},
	}}}
	kept, ws := splitCurationWarned(entries, feedExcludesWarnings())
	if len(entries[0].Torrents) != 2 || entries[0].Torrents[0].URL != "https://nyaa.si/view/41" {
		t.Errorf("splitCurationWarned mutated the shared input: %+v", entries[0].Torrents)
	}
	if len(kept[0].Torrents) != 1 || kept[0].Torrents[0].URL != "https://nyaa.si/view/42" {
		t.Errorf("kept torrents = %+v, want only the unwarned nyaa:42", kept[0].Torrents)
	}
	if _, ok := ws.keys["nyaa:41"]; !ok {
		t.Errorf("warned key set = %v, want the warned nyaa:41 key", ws.keys)
	}
}

// TestCollectWarnedIdentitiesClosesReverseOrderedChain pins the transitive
// closure on the shape a re-scanning form is quadratic on: an
// alternating key/hash chain listed in REVERSE order, where each sweep of a
// re-scanning implementation could only discover one new link. Every node in
// the chain must end up warned regardless of catalogue order.
func TestCollectWarnedIdentitiesClosesReverseOrderedChain(t *testing.T) {
	const links = 64
	hash := func(i int) string { return fmt.Sprintf("%040x", i+1) }
	// Entry i carries two occurrences of tracker key nyaa:i, one holding
	// hash(i) and one holding hash(i+1), so hash(i+1) is the only bridge from
	// nyaa:i to nyaa:i+1 - the chain is traversable hop by hop only. Entries
	// are appended deepest-first so a re-scanning implementation discovers at
	// most one new link per pass.
	entries := make([]seadex.Entry, 0, links)
	for i := links - 1; i >= 0; i-- {
		torrents := []seadex.Torrent{
			{Tracker: "Nyaa", URL: "https://nyaa.si/view/" + strconv.Itoa(i), InfoHash: hash(i)},
			{Tracker: "Nyaa", URL: "https://nyaa.si/view/" + strconv.Itoa(i), InfoHash: hash(i + 1)},
		}
		if i == links-1 {
			// Only the deepest link is directly curation-warned.
			torrents[1].Tags = []string{"Broken"}
		}
		entries = append(entries, seadex.Entry{AniListID: i + 1, Torrents: torrents})
	}

	keys, all := collectWarnedIdentities(entries, feedExcludesWarnings())
	for i := range links {
		key := "nyaa:" + strconv.Itoa(i)
		if _, warned := keys[key]; !warned {
			t.Fatalf("key %s not warned; the closure stopped short of the chain's far end (%d keys)", key, len(keys))
		}
		if _, warned := all[hash(i)]; !warned {
			t.Errorf("hash for link %d not warned", i)
		}
	}
}

// TestPassPublishesToTheInProcessServer pins the daemon's handover: a committed
// pass swaps its snapshot into the Feed the server reads, so the feed is
// servable the moment the publish commits, with no request-triggered read. The
// stored rows are GUID-only, so the published render derives its download
// links the way the start snapshot does.
func TestPassPublishesToTheInProcessServer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	seedEmptyFeed(t, path)
	ix := New(&Config{Feed: storeAt(t, path).feed, Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api", ProwlarrAPIKey: "k"})}, nil, nil)
	w := NewFeedWriter(onStore(t, path, &FeedWriterConfig{
		Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"}),
	}), nil, nil)

	if err := w.rebuild(t.Context(), nyaaTestEntries(1), FeedInfo{}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	// No tick, no refresh: the server serves what the cycle handed it.
	items := ix.feedFor(upstreamNyaa, requesterAny, ix.liveConfig())
	if len(items) != 1 {
		t.Fatalf("served feed after the pass = %d items, want 1 published in-process", len(items))
	}
	if items[0].DownloadURL == "" {
		t.Error("published item has no download URL; the start-snapshot derivation must run on the published render too")
	}
}
