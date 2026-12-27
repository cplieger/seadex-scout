package indexer

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/releasename/episode"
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

// newTestWriter builds a FeedWriter for path with no harvest upstreams (the
// common shape of the journal tests). Nyaa is always configured (a fake Nyaa
// Torznab URL, the tracker's on switch - without it the Nyaa journal is
// neither carried nor grown). abConfigured wires a fake AB Torznab URL
// (the tracker's on switch); abPasskey makes AB releases journalable (persisted
// GUID-only; the server derives the served links).
func newTestWriter(path, abPasskey string, abConfigured bool) *FeedWriter {
	cfg := &FeedWriterConfig{Path: path, NyaaTorznabURL: "http://prowlarr/1/api", ABPasskey: abPasskey}
	if abConfigured {
		cfg.ABTorznabURL = "http://prowlarr/2/api"
	}
	return NewFeedWriter(cfg, nil, nil)
}

// newLoggedTestWriter is newTestWriter (Nyaa configured, AnimeBytes off) with
// a capture logger injected, for tests asserting on the writer's log output.
func newLoggedTestWriter(path string, log *slog.Logger) *FeedWriter {
	return NewFeedWriter(&FeedWriterConfig{
		Path:           path,
		NyaaTorznabURL: "http://prowlarr/1/api",
	}, log, nil)
}

// feedExcludesWarnings is the operator tag policy the feed-exclusion tests
// configure: SeaDex's own curation-warning vocabulary excluded from the FEED
// surface. It exists because the shipped default excludes NOTHING (an absent or
// empty filters.exclude_tags), so every test pinning the identity-wide exclusion
// machinery must now ask for it explicitly - see
// TestRebuildKeepsCurationWarnedTorrentsByDefault for the default.
func feedExcludesWarnings() tagfilter.Filter {
	return tagfilter.New(map[string][]tagfilter.Surface{
		"broken":     {tagfilter.SurfaceFeed},
		"incomplete": {tagfilter.SurfaceFeed},
	})
}

// newExcludingTestWriter is newTestWriter with feedExcludesWarnings configured.
func newExcludingTestWriter(path string) *FeedWriter {
	return NewFeedWriter(&FeedWriterConfig{
		Path:           path,
		TagFilter:      feedExcludesWarnings(),
		NyaaTorznabURL: "http://prowlarr/1/api",
	}, nil, nil)
}

// newLoggedExcludingTestWriter is newExcludingTestWriter with a capture logger.
func newLoggedExcludingTestWriter(path string, log *slog.Logger) *FeedWriter {
	return NewFeedWriter(&FeedWriterConfig{
		Path:           path,
		TagFilter:      feedExcludesWarnings(),
		NyaaTorznabURL: "http://prowlarr/1/api",
	}, log, nil)
}

// emptyFeedJSON is the minimal journal-schema snapshot (an empty but PRESENT
// publication log), the seed that bypasses the first-run baseline in tests.
const emptyFeedJSON = `{"version":2,"owners":{},"published":{},"nyaa_feed":[],"ab_feed":[]}`

// seedEmptyFeed writes a journal-schema snapshot with an EMPTY publication log
// at path, so the next Rebuild treats every curated torrent as newly curated -
// bypassing the first-run baseline (which would record everything as seen and
// serve an empty journal).
func seedEmptyFeed(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(emptyFeedJSON), 0o600); err != nil {
		t.Fatalf("seed empty ledger: %v", err)
	}
}

// seedLedgerWithCursor is seedEmptyFeed plus a persisted harvest rotation
// cursor, for tests pinning where the next rebuild's title harvest resumes.
func seedLedgerWithCursor(t *testing.T, path, cursor string) {
	t.Helper()
	snap := `{"version":2,"owners":{},"published":{},"nyaa_feed":[],"ab_feed":[],"harvest_cursor":` + strconv.Quote(cursor) + `}`
	if err := os.WriteFile(path, []byte(snap), 0o600); err != nil {
		t.Fatalf("seed ledger with cursor: %v", err)
	}
}

// readSnapshotFile decodes the persisted snapshot for assertions.
func readSnapshotFile(t *testing.T, path string) snapshot {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	return snap
}

// journalItemForKey returns the journaled item for one key, failing the test
// when the feed does not carry it: every caller reads fields off the result.
func journalItemForKey(t *testing.T, feed []journalItem, key string) journalItem {
	t.Helper()
	for i := range feed {
		if feed[i].Key == key {
			return feed[i]
		}
	}
	t.Fatalf("journal does not carry %q: feed = %v", key, feedKeys(feed))
	return journalItem{}
}

// writeSnapshotFile persists a hand-built snapshot. It fills an unset schema
// version, the owners and publication maps (the current schema requires
// both) and an unset FirstSeen, and stamps the current title policy on
// items and owner records. A fixture testing a missing version or an
// unstamped record writes its own bytes.
func writeSnapshotFile(t *testing.T, path string, snap *snapshot) {
	t.Helper()
	if snap.Version == 0 {
		snap.Version = currentFeedVersion
	}
	if snap.Owners == nil {
		snap.Owners = map[string][]ownedRelease{}
	}
	if snap.Published == nil {
		snap.Published = map[string]bool{}
	}
	stampFixtureItems(snap.NyaaFeed)
	stampFixtureItems(snap.ABFeed)
	for _, releases := range snap.Owners {
		for i := range releases {
			releases[i].TitlePolicy = titlePolicyVersion
		}
	}
	data, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
}

// stampFixtureItems gives every timestamp-less fixture item a stable nonzero
// FirstSeen (recent, so it is inside feedJournalMaxAge and not future-skewed),
// leaving an explicitly-set one alone, and every item the current title policy.
func stampFixtureItems(feed []journalItem) {
	for i := range feed {
		if feed[i].FirstSeen.IsZero() {
			feed[i].FirstSeen = time.Now().UTC().Add(-time.Hour)
		}
		feed[i].TitlePolicy = titlePolicyVersion
	}
}

// nyaaEntry builds one single-torrent Nyaa SeaDex entry with the given AniList
// id, view id, and file names.
func nyaaEntry(alID, viewID int, best bool, names ...string) seadex.Entry {
	files := make([]seadex.File, 0, len(names))
	for _, n := range names {
		files = append(files, seadex.File{Name: n, Length: 1})
	}
	return seadex.Entry{
		AniListID: alID,
		Torrents: []seadex.Torrent{{
			Tracker: "Nyaa",
			URL:     "https://nyaa.si/view/" + strconv.Itoa(viewID),
			IsBest:  best,
			Files:   files,
		}},
	}
}

// TestRebuildBaselinesFreshInstall pins the first-run contract: with no
// previous snapshot the entire current curation set is recorded as seen and
// the journal is served EMPTY - the feed only grows from curation newer than
// the baseline (backfill is search's job) - while the search curation set is
// fully populated from the same catalogue.
func TestRebuildBaselinesFreshInstall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	entries := []seadex.Entry{nyaaEntry(7, 42, true, "Show - S01E01 (1080p) [G].mkv")}
	if err := newTestWriter(path, "", false).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 || len(snap.ABFeed) != 0 {
		t.Errorf("baseline feeds = nyaa %d / ab %d items, want both empty", len(snap.NyaaFeed), len(snap.ABFeed))
	}
	if !snap.Published["nyaa:42"] {
		t.Errorf("publication log missing nyaa:42 after baseline: %v", snap.Published)
	}
	if len(byKeyOf(&snap)) != 1 {
		t.Errorf("search curation keys = %d, want 1 (search must still cover the whole catalogue)", len(byKeyOf(&snap)))
	}

	// A second rebuild over the same catalogue stays empty: nothing is new.
	if err := newTestWriter(path, "", false).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("second Rebuild: %v", err)
	}
	if snap := readSnapshotFile(t, path); len(snap.NyaaFeed) != 0 {
		t.Errorf("feed after unchanged catalogue = %d items, want 0", len(snap.NyaaFeed))
	}
}

// TestRebuildBaselinesPreJournalSchema pins the schema migration: a previous
// snapshot without a publication log (the retired whole-catalogue window model) is
// treated as absent - the journal baselines empty even though the old snapshot
// carried feed items, and the old items never re-enter.
func TestRebuildBaselinesPreJournalSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	old := `{"by_hash":{},"by_key":{"nyaa:42":true},"nyaa_feed":[{"Title":"Show - S01 (1080p) [G]","GUID":"https://nyaa.si/view/42","DownloadURL":"https://nyaa.si/download/42.torrent"}],"ab_feed":[]}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatalf("write old-schema snapshot: %v", err)
	}
	entries := []seadex.Entry{nyaaEntry(7, 42, true, "Show - S01E01 (1080p) [G].mkv")}
	log, rec := capture.New()
	if err := NewFeedWriter(&FeedWriterConfig{Path: path}, log, nil).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 {
		t.Errorf("feed after old-schema migration = %d items, want 0 (baseline-empty)", len(snap.NyaaFeed))
	}
	if !snap.Published["nyaa:42"] {
		t.Errorf("publication log missing the migrated catalogue: %v", snap.Published)
	}
	if !rec.Contains("indexer feed journal baselined") {
		t.Errorf("baseline not logged; log output:\n%s", strings.Join(rec.Messages(), "\n"))
	}
}

// TestRebuildBaselinesMalformedSnapshot pins the corruption posture: a
// malformed previous snapshot warns and re-baselines (self-healing - the seen
// ledger rebuilds from the current catalogue) instead of failing the rebuild
// forever or silently seeding a bogus journal.
func TestRebuildBaselinesMalformedSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write malformed snapshot: %v", err)
	}
	log, rec := capture.New()
	entries := []seadex.Entry{nyaaEntry(7, 42, true, "Show - S01E01 (1080p) [G].mkv")}
	if err := NewFeedWriter(&FeedWriterConfig{Path: path}, log, nil).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if snap := readSnapshotFile(t, path); len(snap.NyaaFeed) != 0 || !snap.Published["nyaa:42"] {
		t.Errorf("malformed snapshot did not re-baseline: feed=%d seen=%v", len(snap.NyaaFeed), snap.Published)
	}
	if !rec.Contains("previous feed snapshot malformed; re-baselining the feed journal") {
		t.Errorf("malformed snapshot not warned; log output:\n%s", strings.Join(rec.Messages(), "\n"))
	}
}

// TestRebuildJournalsNewlyCurated pins the journal growth contract: a torrent
// newly present in the curation set (absent from the publication log) enters the
// feed ONCE with its first-seen timestamp (PubDate mirrors it), stays in the
// journal on following rebuilds with FirstSeen unchanged, and an item already
// baselined never enters.
func TestRebuildJournalsNewlyCurated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	w := newTestWriter(path, "", false)
	t0 := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return t0 }

	// Baseline over catalogue A.
	a := nyaaEntry(7, 42, true, "Show A - S01E01 (1080p) [G].mkv")
	if err := w.Rebuild(t.Context(), []seadex.Entry{a}, routedFeed, FullPass); err != nil {
		t.Fatalf("baseline Rebuild: %v", err)
	}

	// SeaDex curates B: only B enters the journal, stamped t1.
	t1 := t0.Add(3 * time.Hour)
	w.now = func() time.Time { return t1 }
	b := nyaaEntry(8, 43, true, "Show B - S01E01 (1080p) [G].mkv")
	if err := w.Rebuild(t.Context(), []seadex.Entry{a, b}, routedFeed, FullPass); err != nil {
		t.Fatalf("growth Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 {
		t.Fatalf("feed = %d items, want 1 (only the newly curated torrent)", len(snap.NyaaFeed))
	}
	got := snap.NyaaFeed[0]
	if got.Key != "nyaa:43" {
		t.Errorf("journaled key = %q, want nyaa:43", got.Key)
	}
	if !got.FirstSeen.Equal(t1) {
		t.Errorf("FirstSeen = %v, want %v", got.FirstSeen, t1)
	}
	if !got.PubDate.Equal(t1) {
		t.Errorf("PubDate = %v, want FirstSeen %v", got.PubDate, t1)
	}

	// A third rebuild over the same catalogue keeps B (it stays until pruned)
	// with its original FirstSeen, and adds nothing.
	t2 := t1.Add(3 * time.Hour)
	w.now = func() time.Time { return t2 }
	if err := w.Rebuild(t.Context(), []seadex.Entry{a, b}, routedFeed, FullPass); err != nil {
		t.Fatalf("steady-state Rebuild: %v", err)
	}
	snap = readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 {
		t.Fatalf("steady-state feed = %d items, want 1 (journal keeps the item until pruned)", len(snap.NyaaFeed))
	}
	if !snap.NyaaFeed[0].FirstSeen.Equal(t1) {
		t.Errorf("steady-state FirstSeen = %v, want the original %v", snap.NyaaFeed[0].FirstSeen, t1)
	}
}

// TestRebuildPrunesAgedItemsAndTitles pins the prune contract: an item older
// than feedJournalMaxAge leaves the journal AND drops its cached harvested
// title, while the publication log keeps its identity - so the pruned item can
// never re-enter the journal as new even though SeaDex still curates it.
func TestRebuildPrunesAgedItemsAndTitles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	w := newTestWriter(path, "", false)
	t0 := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return t0 }
	seedEmptyFeed(t, path)
	entries := []seadex.Entry{nyaaEntry(7, 42, true, "Show - S01E01 (1080p) [G].mkv")}
	if err := w.Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	// Hand-cache a harvested title for the journaled item, as a harvest would.
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 {
		t.Fatalf("feed = %d items, want 1", len(snap.NyaaFeed))
	}
	snap.Titles = map[string]string{"nyaa:42": "Show S01 1080p BluRay [G]"}
	writeSnapshotFile(t, path, &snap)

	// Within the window the cached title is served. The harvested title claims a
	// whole season ("S01") over a file list that proves ONE episode, so the
	// pack-claim correction rewrites its season token in place before serving -
	// the corrected form is still the HARVESTED text (group + BluRay), which is
	// what distinguishes it from the synthesized "Show - S01E01 (1080p) [G]".
	t1 := t0.Add(24 * time.Hour)
	w.now = func() time.Time { return t1 }
	if err := w.Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("within-window Rebuild: %v", err)
	}
	snap = readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 || snap.NyaaFeed[0].Title != "Show S01E01 1080p BluRay [G]" {
		t.Fatalf("within-window feed = %+v, want the cached harvested title served", snap.NyaaFeed)
	}

	// Past the window the item ages out, its title cache entry goes with it,
	// and the publication log keeps the identity.
	t2 := t0.Add(feedJournalMaxAge + time.Hour)
	w.now = func() time.Time { return t2 }
	if err := w.Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("prune Rebuild: %v", err)
	}
	snap = readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 {
		t.Errorf("feed after prune = %d items, want 0", len(snap.NyaaFeed))
	}
	if len(snap.Titles) != 0 {
		t.Errorf("titles after prune = %v, want empty (the aged-out item drops its cached title)", snap.Titles)
	}
	if !snap.Published["nyaa:42"] {
		t.Errorf("publication log lost the pruned identity: %v", snap.Published)
	}

	// The torrent is still curated: it must never resurrect as new.
	t3 := t2.Add(3 * time.Hour)
	w.now = func() time.Time { return t3 }
	if err := w.Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("post-prune Rebuild: %v", err)
	}
	if snap := readSnapshotFile(t, path); len(snap.NyaaFeed) != 0 {
		t.Errorf("feed after post-prune rebuild = %d items, want 0 (pruned items never re-enter)", len(snap.NyaaFeed))
	}
}

// TestRebuildSharedTorrentMergesBestWins pins the shared-torrent fold: a
// torrent attached to two SeaDex entries (same tracker key) journals as ONE
// item with best-wins on the marker and the categories of both entries
// unioned - the alt entry is listed first, so a first-wins fold would fail the
// marker assertion.
func TestRebuildSharedTorrentMergesBestWins(t *testing.T) {
	shared := seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/1234567",
		Files: []seadex.File{{Length: 7, Name: "Show - S01E01 (1080p) [G].mkv"}},
	}
	alt := shared
	best := shared
	best.IsBest = true
	entries := []seadex.Entry{
		{AniListID: 1, Torrents: []seadex.Torrent{alt}},
		{AniListID: 2, Torrents: []seadex.Torrent{best}},
	}
	info := func(alID int) EntryInfo {
		return EntryInfo{TvdbID: routedTvdbID, Kind: kindOf(alID == 2)}
	}
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	if err := newTestWriter(path, "", false).Rebuild(t.Context(), entries, FeedInfo{Entry: info}, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 {
		t.Fatalf("feed = %d items, want 1 (shared torrent merged)", len(snap.NyaaFeed))
	}
	got := snap.NyaaFeed[0]
	if got.DownloadVolumeFactor != dvfBest {
		t.Errorf("marker = %q, want %q (best-wins even when the alt entry is listed first)", got.DownloadVolumeFactor, dvfBest)
	}
	if len(got.Categories) != 2 {
		t.Errorf("categories = %v, want the union of both entries' categories", got.Categories)
	}
}

// TestRenderJournalItemDeterministicSynthesisSource pins the synthesis-source
// selection for a torrent shared by several SeaDex entries: the rendered
// item's identity fields (AniListID, InfoURL) must come from the LOWEST
// AniList id, regardless of the untrusted upstream catalogue order - a
// first-wins fold would flip the served InfoURL and AniListID between
// rebuilds whenever the catalogue order changes, and AniListID also drives
// harvest grouping.
func TestRenderJournalItemDeterministicSynthesisSource(t *testing.T) {
	w := newTestWriter(filepath.Join(t.TempDir(), "feed.json"), "", false)
	torrent := seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/1234567",
		Files: []seadex.File{{Length: 7, Name: "Show - S01E01 (1080p) [G].mkv"}},
	}
	e1 := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{torrent}}
	e2 := &seadex.Entry{AniListID: 2, Torrents: []seadex.Torrent{torrent}}
	info := func(int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID} }
	orders := map[string][]curatedRef{
		"lowest id first": {
			{entry: e1, torrent: &e1.Torrents[0]},
			{entry: e2, torrent: &e2.Torrents[0]},
		},
		"lowest id second": {
			{entry: e2, torrent: &e2.Torrents[0]},
			{entry: e1, torrent: &e1.Torrents[0]},
		},
	}
	for name, refs := range orders {
		t.Run(name, func(t *testing.T) {
			it, outcome := w.renderJournalItem("nyaa:1234567", refsEvidence("nyaa:1234567", refs), info, nil)
			if outcome != renderServed {
				t.Fatal("renderJournalItem: item not rendered")
			}
			if it.AniListID != 1 {
				t.Errorf("AniListID = %d, want 1 (synthesis source must be the lowest AniList id, not the first occurrence)", it.AniListID)
			}
			if !strings.HasSuffix(it.InfoURL, "/1/") {
				t.Errorf("InfoURL = %q, want the lowest AniList id's SeaDex /1/ link", it.InfoURL)
			}
		})
	}
}

// TestRenderJournalItemUnionsCategoriesWithoutDuplicates pins the dedupe half
// of the category fold: a torrent attached to several SeaDex entries of the
// SAME media type must render exactly one category, not one per occurrence.
// The mixed-type case (TestRebuildSharedTorrentMergesBestWins) cannot see this
// - two different categories are two entries either way - so without this test
// a fold that appends unconditionally serves an RSS item repeating the same
// <category> element once per sharing entry.
func TestRenderJournalItemUnionsCategoriesWithoutDuplicates(t *testing.T) {
	w := newTestWriter(filepath.Join(t.TempDir(), "feed.json"), "", false)
	torrent := seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/1234567",
		Files: []seadex.File{{Length: 7, Name: "Show - S01E01 (1080p) [G].mkv"}},
	}
	e1 := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{torrent}}
	e2 := &seadex.Entry{AniListID: 2, Torrents: []seadex.Torrent{torrent}}
	refs := []curatedRef{
		{entry: e1, torrent: &e1.Torrents[0]},
		{entry: e2, torrent: &e2.Torrents[0]},
	}
	it, outcome := w.renderJournalItem("nyaa:1234567", refsEvidence("nyaa:1234567", refs), func(int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID} }, nil)
	if outcome != renderServed {
		t.Fatal("renderJournalItem: item not rendered")
	}
	if len(it.Categories) != 1 || it.Categories[0] != catAnime {
		t.Errorf("Categories = %v, want exactly [%d] (the union must not repeat a category per sharing entry)", it.Categories, catAnime)
	}
}

// TestRenderJournalItemSortsCategoryUnion pins the OUTPUT order of foldRefs'
// category union: a torrent attached to a series entry and a movie entry must render
// its categories in ascending order whatever order PocketBase returned the relation
// in. The order-invariance property compares categories as a SET (it sorts both
// sides before comparing), so dropping the production sort keeps every existing test
// green while the persisted snapshot and the served <category> order start flapping
// with catalogue order - rewriting feed.json on rebuilds that changed nothing.
func TestRenderJournalItemSortsCategoryUnion(t *testing.T) {
	w := newTestWriter(filepath.Join(t.TempDir(), "feed.json"), "", false)
	torrent := seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/1234567",
		Files: []seadex.File{{Length: 7, Name: "Show - S01E01 (1080p) [G].mkv"}},
	}
	// The series entry is listed FIRST, so the append order (Anime, Movies) is
	// the reverse of the sorted order (Movies 2000 < Anime 5070).
	series := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{torrent}}
	movie := &seadex.Entry{AniListID: 2, Torrents: []seadex.Torrent{torrent}}
	refs := []curatedRef{
		{entry: series, torrent: &series.Torrents[0]},
		{entry: movie, torrent: &movie.Torrents[0]},
	}
	it, outcome := w.renderJournalItem("nyaa:1234567", refsEvidence("nyaa:1234567", refs), func(alID int) EntryInfo {
		return EntryInfo{TvdbID: routedTvdbID, Kind: kindOf(alID == 2)}
	}, nil)
	if outcome != renderServed {
		t.Fatal("renderJournalItem: item not rendered")
	}
	if len(it.Categories) != 2 || it.Categories[0] != catMovies || it.Categories[1] != catAnime {
		t.Errorf("Categories = %v, want [%d %d] ascending regardless of the occurrence order the catalogue supplied",
			it.Categories, catMovies, catAnime)
	}
}

// TestRenderJournalItemLabelsNoSeasonOnACoHeldTwoSeasonBatch: a batch whose files name S01E12 and S02E01, held by
// the entry resolved to season 1 and the one resolved to season 2, gets no
// season token from either holder, since Sonarr would grab the whole batch as
// that one season.
func TestRenderJournalItemLabelsNoSeasonOnACoHeldTwoSeasonBatch(t *testing.T) {
	w := newTestWriter(filepath.Join(t.TempDir(), "feed.json"), "", false)
	torrent := seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/1234567",
		Files: []seadex.File{
			{Length: 1 << 30, Name: "Show - S01E12.mkv"},
			{Length: 1 << 30, Name: "Show - S02E01.mkv"},
		},
	}
	first := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{torrent}}
	second := &seadex.Entry{AniListID: 2, Torrents: []seadex.Torrent{torrent}}
	refs := []curatedRef{
		{entry: first, torrent: &first.Torrents[0]},
		{entry: second, torrent: &second.Torrents[0]},
	}
	it, outcome := w.renderJournalItem("nyaa:1234567", refsEvidence("nyaa:1234567", refs), func(alID int) EntryInfo {
		return EntryInfo{TvdbID: routedTvdbID, Title: "Show", Kind: KindSeries, Season: alID, SeasonKnown: true}
	}, nil)
	if outcome != renderServed {
		t.Fatal("renderJournalItem: item not rendered")
	}
	if got, want := it.Title, "Show"; got != want {
		t.Errorf("Title = %q, want %q (no season token over files of two seasons)", got, want)
	}
}

// TestRenderJournalItemOffersATwinlessFilmToRadarrOnly pins the category
// fold for a film with no twin: Movies only, whichever arr holds it, so a
// Sonarr RSS poll is never offered the film under its own title.
func TestRenderJournalItemOffersATwinlessFilmToRadarrOnly(t *testing.T) {
	w := newTestWriter(filepath.Join(t.TempDir(), "feed.json"), "", false)
	torrent := seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/2133634",
		Files: []seadex.File{{Length: 7, Name: "Lelouch of the Resurrection (1080p) [G].mkv"}},
	}
	film := &seadex.Entry{AniListID: 21519, Torrents: []seadex.Torrent{torrent}}
	refs := []curatedRef{{entry: film, torrent: &film.Torrents[0]}}
	it, outcome := w.renderJournalItem("nyaa:2133634", refsEvidence("nyaa:2133634", refs), func(int) EntryInfo {
		return EntryInfo{Title: "Lelouch of the Resurrection", Kind: KindMovie, TvdbID: 79525}
	}, nil)
	if outcome != renderServed {
		t.Fatal("renderJournalItem: item not rendered")
	}
	if !slices.Equal(it.Categories, []int{catMovies}) {
		t.Errorf("Categories = %v, want [%d]", it.Categories, catMovies)
	}
	if got := it.TvdbID; got != 79525 {
		t.Errorf("TvdbID = %d, want 79525", got)
	}
}

// TestRenderJournalItemFoldsTheTwinPerHolderType is the twin at the fold site,
// one holder at a time. A MOVIE holder contributes Movies only, twin or not -
// the twin is what carries Anime for it - and the twin vote resolves to
// "<Series> S00E04 <flags>". An OVA-typed holder keeps Anime, its only
// category, beside its twin.
func TestRenderJournalItemFoldsTheTwinPerHolderType(t *testing.T) {
	torrent := seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/2133634", ReleaseGroup: "G",
		Files: []seadex.File{{Length: 7, Name: "Lelouch of the Resurrection (1080p) [G].mkv"}},
	}
	tests := map[string]struct {
		info      EntryInfo
		wantCats  []int
		wantTitle string
	}{
		"movie holder with a twin": {
			info:      EntryInfo{Title: "Lelouch of the Resurrection", Kind: KindMovie, TvdbID: 79525, TwinEpisodes: []int{4}, TwinEntryEpisodes: 1, SeriesTitle: "Code Geass", SeasonKnown: true},
			wantCats:  []int{catMovies},
			wantTitle: "Code Geass S00E04 1080p [G]",
		},
		"ova holder with a twin keeps anime": {
			info:      EntryInfo{Title: "Some OVA", TvdbID: 79525, TwinEpisodes: []int{4}, TwinEntryEpisodes: 1, SeriesTitle: "Code Geass", SeasonKnown: true},
			wantCats:  []int{catAnime},
			wantTitle: "Code Geass S00E04 1080p [G]",
		},
		"movie holder without an episode is Movies only": {
			info:     EntryInfo{Title: "Lelouch of the Resurrection", Kind: KindMovie, TvdbID: 79525},
			wantCats: []int{catMovies},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			w := newTestWriter(filepath.Join(t.TempDir(), "feed.json"), "", false)
			film := &seadex.Entry{AniListID: 21519, Torrents: []seadex.Torrent{torrent}}
			refs := []curatedRef{{entry: film, torrent: &film.Torrents[0]}}
			ev, info := refsEvidence("nyaa:2133634", refs), func(int) EntryInfo { return tc.info }
			it, outcome := w.renderJournalItem("nyaa:2133634", ev, info, nil)
			if outcome != renderServed {
				t.Fatal("renderJournalItem: item not rendered")
			}
			if !slices.Equal(it.Categories, tc.wantCats) {
				t.Errorf("Categories = %v, want %v", it.Categories, tc.wantCats)
			}
			// The render settles the twin over every holder, so it can hold
			// the twin's fields to the persisted cap with the other fields;
			// with no twin, no twin GUID is stored either.
			wantGUID := ""
			if tc.wantTitle != "" {
				wantGUID = twinGUID(it.GUID)
			}
			if it.SonarrTitle != tc.wantTitle || it.SonarrGUID != wantGUID {
				t.Errorf("rendered twin = (%q, %q), want (%q, %q)", it.SonarrTitle, it.SonarrGUID, tc.wantTitle, wantGUID)
			}
		})
	}
}

// TestRenderJournalItemKeepsTheRadarrItemOfABothArrFilm pins a film held in
// both arrs, through the pass's own resolution site: the Radarr item renders the
// same bytes as without the mapping facts, Movies only, and gains only the twin
// fields Sonarr is served from.
func TestRenderJournalItemKeepsTheRadarrItemOfABothArrFilm(t *testing.T) {
	torrent := seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/2133634", ReleaseGroup: "G", IsBest: true,
		Files: []seadex.File{{Length: 7, Name: "Lelouch of the Resurrection (1080p) [G].mkv"}},
	}
	render := func(info EntryInfo) journalItem {
		t.Helper()
		w := newTestWriter(filepath.Join(t.TempDir(), "feed.json"), "", false)
		entries := []seadex.Entry{{AniListID: 21519, Torrents: []seadex.Torrent{torrent}}}
		pass := &journalPass{w: w, ev: newEvidence(entries, tagfilter.New(nil)), publish: map[string]bool{}, infoFor: func(int) EntryInfo { return info }, js: &journalStats{}, now: time.Now()}
		it, ok := pass.newJournalItem("nyaa:2133634")
		if !ok {
			t.Fatal("newJournalItem: item not rendered")
		}
		return it
	}
	plain := EntryInfo{Title: "Lelouch of the Resurrection", Kind: KindMovie, TvdbID: 79525}
	mapped := plain
	mapped.TwinEpisodes, mapped.TwinEntryEpisodes, mapped.SeriesTitle, mapped.Season, mapped.SeasonKnown = []int{4}, 1, "Code Geass", 0, true

	before, after := render(plain), render(mapped)
	if after.SonarrTitle != "Code Geass S00E04 1080p [G]" || after.SonarrGUID != twinGUID(after.GUID) {
		t.Errorf("both-arr film twin = (%q, %q), want the Code Geass S00E04 twin on %q", after.SonarrTitle, after.SonarrGUID, twinGUID(after.GUID))
	}
	after.SonarrTitle, after.SonarrGUID = "", ""
	if !reflect.DeepEqual(before, after) {
		t.Errorf("both-arr film's Radarr item renders differently once the mapping names its episode:\n without %+v\n    with %+v", before, after)
	}
	if !slices.Equal(after.Categories, []int{catMovies}) {
		t.Errorf("both-arr film Categories = %v, want [%d]", after.Categories, catMovies)
	}
}

// TestRenderJournalItemFoldsTheTwinAcrossHolders is unanimity on the twin at
// the RSS fold, through the pass's own resolution site (newJournalItem): two
// MOVIE holders naming episodes 2 and 3 (the Minami-ke shape), or one holder
// with no episode beside one with, agree on no episode, so the Sonarr item
// carries the film's own title, and the release itself stays Movies only.
func TestRenderJournalItemFoldsTheTwinAcrossHolders(t *testing.T) {
	tests := map[string]struct {
		first, second int
		wantTitle     string
		wantCats      []int
	}{
		"holders disagree": {first: 2, second: 3, wantTitle: "Minami-ke Special 1080p [G]", wantCats: []int{catMovies}},
		"holders agree":    {first: 2, second: 2, wantTitle: "Minami-ke S00E02 1080p [G]", wantCats: []int{catMovies}},
		"one abstains":     {first: 2, second: 0, wantTitle: "Minami-ke Special 1080p [G]", wantCats: []int{catMovies}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			torrent := seadex.Torrent{
				Tracker: "Nyaa", URL: "https://nyaa.si/view/1234567", ReleaseGroup: "G",
				Files: []seadex.File{{Length: 7, Name: "Minami-ke Special (1080p) [G].mkv"}},
			}
			entries := []seadex.Entry{
				{AniListID: 14575, Torrents: []seadex.Torrent{torrent}},
				{AniListID: 20221, Torrents: []seadex.Torrent{torrent}},
			}
			episodes := map[int][]int{14575: {tc.first}, 20221: {tc.second}}
			if tc.second == 0 {
				episodes[20221] = nil
			}
			infoFor := func(alID int) EntryInfo {
				return EntryInfo{Title: "Minami-ke Special", Kind: KindMovie, TvdbID: 80000, TwinEpisodes: episodes[alID], SeriesTitle: "Minami-ke", SeasonKnown: true}
			}
			w := newTestWriter(filepath.Join(t.TempDir(), "feed.json"), "", false)
			pass := &journalPass{w: w, ev: newEvidence(entries, tagfilter.New(nil)), publish: map[string]bool{}, infoFor: infoFor, js: &journalStats{}, now: time.Now()}
			it, ok := pass.newJournalItem("nyaa:1234567")
			if !ok {
				t.Fatal("newJournalItem: item not rendered")
			}
			if it.SonarrTitle != tc.wantTitle {
				t.Errorf("SonarrTitle = %q, want %q", it.SonarrTitle, tc.wantTitle)
			}
			wantGUID := ""
			if tc.wantTitle != "" {
				wantGUID = twinGUID(it.GUID)
			}
			if it.SonarrGUID != wantGUID {
				t.Errorf("SonarrGUID = %q, want %q", it.SonarrGUID, wantGUID)
			}
			if !slices.Equal(it.Categories, tc.wantCats) {
				t.Errorf("Categories = %v, want %v", it.Categories, tc.wantCats)
			}
		})
	}
}

// TestRenderJournalItemFoldsTheTvdbIDAcrossHolders is holders-agree at the RSS
// fold: emit the id when every holder that HAS one agrees, nothing when two
// disagree.
//
// Absence must ABSTAIN rather than veto, for the reason tvdbVote.add carries. A
// disagreement DOES veto: the app has no ground to pick a side, and no live
// identity is in that state, so it fails closed.
func TestRenderJournalItemFoldsTheTvdbIDAcrossHolders(t *testing.T) {
	tests := map[string]struct {
		desc          string
		first, second int
		want          int
	}{
		"two holders agree": {
			desc:  "both owners carry the same id",
			first: 79525, second: 79525, want: 79525,
		},
		"a holder disagrees": {
			desc:  "two positive ids that differ veto the attribute",
			first: 79525, second: 12345, want: 0,
		},
		"a second holder carries no id": {
			desc:  "the 204-of-206 shape: absence abstains",
			first: 79525, second: 0, want: 79525,
		},
		"the first holder carries no id": {
			desc:  "abstention is order-independent",
			first: 0, second: 79525, want: 79525,
		},
		"no holder carries one": {
			desc: "served under its bare title, with no id",
			want: 0,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			w := newTestWriter(filepath.Join(t.TempDir(), "feed.json"), "", false)
			// A bare title both lines read as the series alone, so a holder with
			// no id still serves the release.
			torrent := seadex.Torrent{
				Tracker: "Nyaa", URL: "https://nyaa.si/view/1234567", ReleaseGroup: "G",
				Files: []seadex.File{{Length: 7, Name: "Show - S01E01 [G].mkv"}},
			}
			e1 := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{torrent}}
			e2 := &seadex.Entry{AniListID: 2, Torrents: []seadex.Torrent{torrent}}
			refs := []curatedRef{
				{entry: e1, torrent: &e1.Torrents[0]},
				{entry: e2, torrent: &e2.Torrents[0]},
			}
			ids := map[int]int{1: tc.first, 2: tc.second}
			it, outcome := w.renderJournalItem("nyaa:1234567", refsEvidence("nyaa:1234567", refs), func(alID int) EntryInfo {
				return EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: ids[alID]}
			}, nil)
			if outcome != renderServed {
				t.Fatalf("renderJournalItem outcome = %v, want served (%s)", outcome, tc.desc)
			}
			if got := it.TvdbID; got != tc.want {
				t.Errorf("TvdbID over holders %d and %d = %d, want %d (%s)", tc.first, tc.second, got, tc.want, tc.desc)
			}
		})
	}
}

// TestRebuildFoldsAllThreeVotesOverTheHashOnlyHolder covers the two folds the
// tvdb id does not: the marker and the category union must follow the SAME holder
// set. The hash-only holder is the one voting BEST and the one typed as a film,
// so under an id-only union this release publishes as an alt and never reaches
// Radarr.
//
// Asserted on the CATALOGUE render: a tick already carries a hash-only holder's
// vote and typing, so only the reconcile's key-grouped fold can go red here.
func TestRebuildFoldsAllThreeVotesOverTheHashOnlyHolder(t *testing.T) {
	sharedHash := strings.Repeat("c", 40)
	const keyHolderID, hashHolderID = 3001, 3002
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)

	keyHolder := nyaaEntry(keyHolderID, 888, false, "Union Show - S01E01 (1080p) [G].mkv")
	keyHolder.Torrents[0].InfoHash = sharedHash
	// AnimeTosho mints no tracker key (it is a Nyaa mirror of the same bytes), so
	// this occurrence reaches the fold through its bare info hash alone.
	hashOnly := seadex.Entry{AniListID: hashHolderID, Torrents: []seadex.Torrent{{
		Tracker: "AnimeTosho", URL: "https://animetosho.org/view/12", InfoHash: sharedHash, IsBest: true,
		Files: []seadex.File{{Length: 7, Name: "Union Film (1080p) [Other].mkv"}},
	}}}
	info := func(alID int) EntryInfo {
		if alID == hashHolderID {
			return EntryInfo{Title: "Union Film", Kind: KindMovie}
		}
		return EntryInfo{Title: "Union Show", TvdbID: 79525}
	}
	if err := newTestWriter(path, "", false).Rebuild(t.Context(), []seadex.Entry{keyHolder, hashOnly}, FeedInfo{Entry: info}, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}

	it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:888")
	if it.DownloadVolumeFactor != dvfBest {
		t.Errorf("marker = %q, want %q: the hash-only holder votes this release best, and best wins across every holder",
			it.DownloadVolumeFactor, dvfBest)
	}
	if !slices.Equal(it.Categories, []int{catMovies, catAnime}) {
		t.Errorf("Categories = %v, want [%d %d]: the hash-only holder's film typing belongs to the same union",
			it.Categories, catMovies, catAnime)
	}
	if it.TvdbID != 79525 {
		t.Errorf("TvdbID = %d, want 79525: the hash-only holder carries no id, and absence abstains", it.TvdbID)
	}
}

// TestRebuildRejectsForeignHostTrackerURLs pins the curation trust boundary
// (trackerKey's host gate): a SeaDex record whose tracker label says Nyaa but whose
// URL sits on a foreign host must mint NO curation key and NO journal item - the
// label alone must never authorize an id extracted from a foreign URL (a compromised
// record with evil.example/view/111 would otherwise admit the REAL Nyaa torrent 111
// into the curation set and serve a canonical nyaa.si link for it on RSS). The gated
// torrents surface on the unresolvable counter, and their identities stay OUT of the
// publication log, so a republish with the real tracker URL still journals as new.
func TestRebuildRejectsForeignHostTrackerURLs(t *testing.T) {
	entries := []seadex.Entry{{
		AniListID: 9,
		Torrents: []seadex.Torrent{
			{
				Tracker: "Nyaa", URL: "https://evil.example/view/111", IsBest: true,
				Files: []seadex.File{{Length: 1, Name: "Show A - S01E01 (1080p) [G].mkv"}},
			},
			{
				Tracker: "Nyaa", URL: "https://evil.example/view/222",
				Files: []seadex.File{{Length: 1, Name: "Show B - S01E01 (1080p) [G].mkv"}},
			},
		},
	}}
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	log, rec := capture.New()
	w := newTestWriter(path, "", false)
	w.log = log
	if err := w.Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 {
		t.Errorf("feed = %d items, want 0 (foreign-host URLs must not journal)", len(snap.NyaaFeed))
	}
	if len(byKeyOf(&snap)) != 0 || len(byHashOf(&snap)) != 0 {
		t.Errorf("curation set = %d keys / %d hashes, want empty (no authorization from a foreign URL)", len(byKeyOf(&snap)), len(byHashOf(&snap)))
	}
	if len(snap.Published) != 0 {
		t.Errorf("publication log = %v, want empty (a later legitimate republish must journal as new)", snap.Published)
	}
	if !rec.Contains("indexer feed snapshot written") {
		t.Fatalf("no snapshot log line; log output:\n%s", strings.Join(rec.Messages(), "\n"))
	}
	for _, key := range []string{"scope", "nyaa_feed", "ab_feed", "ab_releases_skipped", "journal_new"} {
		if _, ok := rec.AttrValue("indexer feed snapshot written", capture.AttrName(key)); !ok {
			t.Errorf("snapshot line lacks %q, which the log contract declares stable", key)
		}
	}
}

// foreignHostInfoHash is a valid 40-hex info hash for the ownership-gate
// regression tests below: the ledger rule they pin is only observable when the
// gated torrent HAS a second identity signal to fold.
const foreignHostInfoHash = "abcdef0123456789abcdef0123456789abcdef01"

// TestRebuildKeepsHashedForeignHostTorrentOutOfLedger closes the hole the sibling
// TestRebuildRejectsForeignHostTrackerURLs only appears to cover: its fixture
// torrents carry no InfoHash, so an empty ledger is guaranteed by the fixture
// rather than by the rule. A gated torrent WITH a valid info hash folding that hash
// into the never-pruned ledger (journalKey is "" for it, so it can never be
// journaled) permanently denies the release RSS exposure once upstream corrects the
// URL, and silences the unresolvable diagnostic on later rebuilds. Only the two
// OPERATOR switches (an off tracker, a missing AB passkey) consume novelty.
func TestRebuildKeepsHashedForeignHostTorrentOutOfLedger(t *testing.T) {
	entries := []seadex.Entry{{
		AniListID: 9,
		Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://evil.example/view/111", IsBest: true,
			InfoHash: foreignHostInfoHash,
			Files:    []seadex.File{{Length: 1, Name: "Show A - S01E01 (1080p) [G].mkv"}},
		}},
	}}
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	if err := newTestWriter(path, "", false).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 {
		t.Errorf("feed = %d items, want 0 (a foreign-host URL must not journal)", len(snap.NyaaFeed))
	}
	if len(snap.Published) != 0 {
		t.Errorf("publication log = %v, want empty (an unjournalable torrent's hash must not consume novelty)", snap.Published)
	}
}

// TestRebuildJournalsReleaseAfterTrackerURLCorrected is the end-to-end half of
// the same rule: the release the ownership gate refused on the first rebuild
// must journal as new once SeaDex publishes its real tracker URL, with the info
// hash unchanged across both rebuilds: a hash folded on the first rebuild would
// make the corrected record read as already seen forever.
func TestRebuildJournalsReleaseAfterTrackerURLCorrected(t *testing.T) {
	files := []seadex.File{{Length: 1, Name: "Show A - S01E01 (1080p) [G].mkv"}}
	gated := []seadex.Entry{{
		AniListID: 9,
		Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://evil.example/view/111", IsBest: true,
			InfoHash: foreignHostInfoHash, Files: files,
		}},
	}}
	corrected := []seadex.Entry{{
		AniListID: 9,
		Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/111", IsBest: true,
			InfoHash: foreignHostInfoHash, Files: files,
		}},
	}}
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := newTestWriter(path, "", false)
	if err := w.Rebuild(t.Context(), gated, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild (gated URL): %v", err)
	}
	if err := w.Rebuild(t.Context(), corrected, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild (corrected URL): %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 {
		t.Fatalf("feed = %d items, want 1 (a corrected upstream record is a legitimate later republish)", len(snap.NyaaFeed))
	}
	if got := snap.NyaaFeed[0].Key; got != "nyaa:111" {
		t.Errorf("journaled key = %q, want %q", got, "nyaa:111")
	}
}

// TestRebuildBaselineKeylessTorrentDoesNotConsumeNovelty pins the same keyless
// guard on the OTHER entry point: the fresh-install baseline (baselinePublications),
// which runs before any ledger exists and so bypasses journalIfNew entirely. A
// supported-tracker record whose URL is foreign or unparseable has no key, so its
// info hash must NOT enter the never-pruned publication log - otherwise the record
// can never journal after SeaDex corrects the URL and the arr never sees the
// release on RSS.
func TestRebuildBaselineKeylessTorrentDoesNotConsumeNovelty(t *testing.T) {
	files := []seadex.File{{Length: 1, Name: "Show A - S01E01 (1080p) [G].mkv"}}
	gated := []seadex.Entry{{
		AniListID: 9,
		Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://evil.example/view/111", IsBest: true,
			InfoHash: foreignHostInfoHash, Files: files,
		}},
	}}
	corrected := []seadex.Entry{{
		AniListID: 9,
		Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/111", IsBest: true,
			InfoHash: foreignHostInfoHash, Files: files,
		}},
	}}
	path := filepath.Join(t.TempDir(), "feed.json")
	w := newTestWriter(path, "", false)
	if err := w.Rebuild(t.Context(), gated, routedFeed, FullPass); err != nil {
		t.Fatalf("baseline Rebuild: %v", err)
	}
	if err := w.Rebuild(t.Context(), corrected, routedFeed, FullPass); err != nil {
		t.Fatalf("corrected Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 || snap.NyaaFeed[0].Key != "nyaa:111" {
		t.Errorf("corrected release feed = %+v, want one nyaa:111 item", snap.NyaaFeed)
	}
}

// TestRebuildIdlessABNotCountedAsPasskeySkip pins the precision of the
// missing-passkey nudge: an AnimeBytes release whose URL carries no parseable
// torrent id is un-grabbable regardless of the passkey, so it is excluded from
// the journal WITHOUT triggering the nudge - the operator warning must only
// count releases a passkey would actually make grabbable.
func TestRebuildIdlessABNotCountedAsPasskeySkip(t *testing.T) {
	entries := []seadex.Entry{{
		AniListID: 5,
		Torrents: []seadex.Torrent{{
			Tracker: "AB", URL: "/torrents.php?id=1", IsBest: true,
			InfoHash: "aa" + strings.Repeat("b", 38),
			Files:    []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
		}},
	}}
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	log, rec := capture.New()
	if err := NewFeedWriter(&FeedWriterConfig{Path: path, ABTorznabURL: "http://prowlarr/2/api"}, log, nil).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.ABFeed) != 0 {
		t.Errorf("id-less AB release leaked into the feed: %d items, want 0", len(snap.ABFeed))
	}
	if rec.Contains("ab RSS feed empty of grabbable links") {
		t.Errorf("id-less AB release counted as a passkey skip; log output:\n%s", strings.Join(rec.Messages(), "\n"))
	}
}

// TestRebuildUnpackedSeasonListsPerEpisode pins the per-episode listing at the
// journal level: a season SeaDex tracks as one torrent PER episode (each a
// single-file release) journals one item per episode, each keeping its SxxExx
// title - never collapsed to the season (which would let the arr grab a single
// episode believing it was the whole season) and never merged.
func TestRebuildUnpackedSeasonListsPerEpisode(t *testing.T) {
	entries := []seadex.Entry{{
		AniListID: 187989,
		Torrents: []seadex.Torrent{
			{Tracker: "Nyaa", URL: "https://nyaa.si/view/1", IsBest: true, Files: []seadex.File{{Length: 1, Name: "Scum of the Brave - S01E01 (WEB 1080p) [G].mkv"}}},
			{Tracker: "Nyaa", URL: "https://nyaa.si/view/2", IsBest: true, Files: []seadex.File{{Length: 1, Name: "Scum of the Brave - S01E02 (WEB 1080p) [G].mkv"}}},
			{Tracker: "Nyaa", URL: "https://nyaa.si/view/3", IsBest: true, Files: []seadex.File{{Length: 1, Name: "Scum of the Brave - S01E03 (WEB 1080p) [G].mkv"}}},
		},
	}}
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	if err := newTestWriter(path, "", false).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 3 {
		t.Fatalf("feed = %d items, want 3 (one per episode torrent, not collapsed/deduped)", len(snap.NyaaFeed))
	}
	titles := map[string]bool{}
	for i := range snap.NyaaFeed {
		titles[snap.NyaaFeed[i].Title] = true
	}
	for _, want := range []string{
		"Scum of the Brave - S01E01 (WEB 1080p) [G]",
		"Scum of the Brave - S01E02 (WEB 1080p) [G]",
		"Scum of the Brave - S01E03 (WEB 1080p) [G]",
	} {
		if !titles[want] {
			t.Errorf("missing per-episode title %q; got %v", want, titles)
		}
	}
}

// TestRebuildJournalItemShape pins the journaled item fields on the real
// Frieren catalogue shape (PMR best + LostYears alt, each on Nyaa and AB):
// tracker split, GUID-only persistence on both feeds (no download URL at
// rest; the reader derives the public Nyaa .torrent and the passkey-bearing
// AB link from each item's GUID on load), best/alt markers, the dropped
// redacted AB info hash, the SeaDex entry info URL, the summed pack size,
// the synthesized title from the show metadata, and PubDate mirroring
// FirstSeen (not the SeaDex entry update).
func TestRebuildJournalItemShape(t *testing.T) {
	pmrFiles := []seadex.File{
		{Length: 400_000_000, Name: "NCED 01 (BD Remux 1080p AVC FLAC) [PMR].mkv"},
		{Length: 7_500_699_108, Name: "Frieren Beyond Journey's End - S01E01 (BD Remux 1080p AVC FLAC AAC) [Dual Audio] [PMR].mkv"},
		{Length: 7_497_267_058, Name: "Frieren Beyond Journey's End - S01E02 (BD Remux 1080p AVC FLAC AAC) [Dual Audio] [PMR].mkv"},
	}
	entries := []seadex.Entry{{
		AniListID: 154587,
		Torrents: []seadex.Torrent{
			{Tracker: "Nyaa", URL: "https://nyaa.si/view/1961373", InfoHash: "143ed15e5e3df072ae91adaeb149973a887590dd", IsBest: true, ReleaseGroup: "PMR", DualAudio: true, Files: pmrFiles},
			{Tracker: "AB", URL: "/torrents.php?id=86576&torrentid=1167293", InfoHash: "<redacted>", IsBest: true, ReleaseGroup: "PMR", DualAudio: true, Files: pmrFiles},
			{Tracker: "AB", URL: "/torrents.php?id=86576&torrentid=1162986", InfoHash: "<redacted>", IsBest: false, ReleaseGroup: "LostYears", Files: pmrFiles},
		},
	}}
	info := func(alID int) EntryInfo {
		if alID != 154587 {
			t.Errorf("info called with alID %d, want 154587", alID)
		}
		return EntryInfo{TvdbID: routedTvdbID, Title: "Frieren: Beyond Journey's End", Season: 1, SeasonKnown: true}
	}
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := NewFeedWriter(&FeedWriterConfig{Path: path, NyaaTorznabURL: "http://prowlarr/1/api", ABPasskey: "PASSKEY123", ABTorznabURL: "http://prowlarr/2/api"}, nil, nil)
	now := time.Date(2026, time.July, 2, 9, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return now }
	if err := w.Rebuild(t.Context(), entries, FeedInfo{Entry: info}, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 || len(snap.ABFeed) != 2 {
		t.Fatalf("feeds: nyaa=%d ab=%d, want 1 and 2", len(snap.NyaaFeed), len(snap.ABFeed))
	}

	pmrNyaa := snap.NyaaFeed[0]
	if want := "Frieren: Beyond Journey's End S01 1080p BluRay Remux Dual Audio [PMR]"; pmrNyaa.Title != want {
		t.Errorf("PMR nyaa title = %q, want %q", pmrNyaa.Title, want)
	}
	if pmrNyaa.DownloadURL != "" {
		t.Errorf("PMR nyaa persisted download = %q, want empty (GUID-only; the reader derives the public link)", pmrNyaa.DownloadURL)
	}
	if pmrNyaa.DownloadVolumeFactor != dvfBest {
		t.Errorf("PMR nyaa dvf = %q, want %q", pmrNyaa.DownloadVolumeFactor, dvfBest)
	}
	if pmrNyaa.InfoHash != "143ed15e5e3df072ae91adaeb149973a887590dd" {
		t.Errorf("PMR nyaa infohash = %q", pmrNyaa.InfoHash)
	}
	if len(pmrNyaa.Categories) != 1 || pmrNyaa.Categories[0] != catAnime {
		t.Errorf("PMR nyaa categories = %v, want [%d]", pmrNyaa.Categories, catAnime)
	}
	if pmrNyaa.InfoURL != "https://seadex.moe/154587/" {
		t.Errorf("PMR nyaa infoURL = %q", pmrNyaa.InfoURL)
	}
	if pmrNyaa.Size != 400_000_000+7_500_699_108+7_497_267_058 {
		t.Errorf("PMR nyaa size = %d, want summed pack size", pmrNyaa.Size)
	}
	if !pmrNyaa.PubDate.Equal(now) {
		t.Errorf("PMR nyaa pubDate = %v, want the journal first-seen %v (not the SeaDex entry update)", pmrNyaa.PubDate, now)
	}
	if pmrNyaa.Key != "nyaa:1961373" || pmrNyaa.AniListID != 154587 {
		t.Errorf("journal bookkeeping = key %q / alID %d, want nyaa:1961373 / 154587", pmrNyaa.Key, pmrNyaa.AniListID)
	}

	byKey := map[string]journalItem{}
	for i := range snap.ABFeed {
		byKey[snap.ABFeed[i].Key] = snap.ABFeed[i]
	}
	pmrAB, ok := byKey["ab:1167293"]
	if !ok {
		t.Fatal("PMR ab item missing")
	}
	if pmrAB.DownloadURL != "" {
		t.Errorf("PMR ab persisted download = %q, want empty (GUID-only; the reader derives the passkey link)", pmrAB.DownloadURL)
	}
	if pmrAB.InfoHash != "" {
		t.Errorf("PMR ab infohash = %q, want empty (redacted dropped)", pmrAB.InfoHash)
	}
	if pmrAB.GUID != "https://animebytes.tv/torrents.php?id=86576&torrentid=1167293" {
		t.Errorf("PMR ab guid = %q, want the usable AB page URL", pmrAB.GUID)
	}
	lyAB, ok := byKey["ab:1162986"]
	if !ok {
		t.Fatal("LostYears ab item missing")
	}
	if lyAB.DownloadVolumeFactor != dvfAlt {
		t.Errorf("LostYears ab dvf = %q, want %q (alt)", lyAB.DownloadVolumeFactor, dvfAlt)
	}
}

// TestCategoriesFor verifies the RSS category comes from the entry's real
// media typing, not a guess from the file name: a film is Movies whichever arr
// holds it, and everything else Anime - a single-file OVA/special is
// indistinguishable from a film by name, so the safe default matters.
func TestCategoriesFor(t *testing.T) {
	if got := categoriesFor(true); !slices.Equal(got, []int{catMovies}) {
		t.Errorf("categoriesFor(film) = %v, want [%d]", got, catMovies)
	}
	if got := categoriesFor(false); !slices.Equal(got, []int{catAnime}) {
		t.Errorf("categoriesFor(not a film) = %v, want [%d]", got, catAnime)
	}
}

// TestRebuildCarriesUncuratedItemStoredRender pins the carry contract for a
// curated-then-replaced torrent: a journaled item whose torrent has LEFT the
// current curation set keeps its stored render (title, FirstSeen) - it is
// still a valid release the arrs may grab - instead of being re-rendered or
// dropped. The download URL is GUID-only at rest (stripDownloadURLs); the
// reader re-derives it on load.
func TestRebuildCarriesUncuratedItemStoredRender(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	first := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second)
	writeSnapshotFile(t, path, &snapshot{
		Owners:    owns(),
		Published: map[string]bool{"nyaa:42": true},
		NyaaFeed: []journalItem{
			{Title: "Stored Show - S01 (1080p) [G]", GUID: "https://nyaa.si/view/42", DownloadURL: "https://nyaa.si/download/42.torrent", PubDate: first, Key: "nyaa:42", AniListID: 7, FirstSeen: first},
		},
	})
	log, rec := capture.New()
	if err := newLoggedTestWriter(path, log).Rebuild(t.Context(), nil, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 {
		t.Fatalf("feed = %d items, want 1 (a curated-then-replaced torrent keeps its stored render)", len(snap.NyaaFeed))
	}
	got := snap.NyaaFeed[0]
	if got.Title != "Stored Show - S01 (1080p) [G]" {
		t.Errorf("carried item = %+v, want the stored render unchanged", got)
	}
	if got.DownloadURL != "" {
		t.Errorf("carried item persisted download = %q, want empty (GUID-only; the reader derives the public link)", got.DownloadURL)
	}
	if !got.FirstSeen.Equal(first) {
		t.Errorf("FirstSeen = %v, want the original %v", got.FirstSeen, first)
	}
	// The one number an operator diagnosing "the feed lists it, the site does
	// not" reads. The runbook calls this an expected steady state for up to
	// feedJournalMaxAge, so a silent carry is indistinguishable from a stuck feed.
	if got, ok := rec.AttrValue("indexer feed snapshot written", "journal_stored_decurated"); !ok || got != "1" {
		t.Errorf("journal_stored_decurated = %q (found=%v), want 1; log:\n%s", got, ok, strings.Join(rec.Messages(), "\n"))
	}
}

// TestRebuildCarriedGUIDKeptOnlyForSameIdentity pins the GUID half of the
// carry contract both ways: a stored GUID that still resolves to the carried
// item's tracker key is preserved verbatim (URL-text churn on the same
// identity must never mint a new GUID and re-trigger a grab), while a
// foreign-host stored GUID (a hand-edited or corrupted snapshot) fails the
// identity check and self-heals to the fresh canonical URL instead of
// permanently displacing it.
func TestRebuildCarriedGUIDKeptOnlyForSameIdentity(t *testing.T) {
	first := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	tests := []struct {
		name   string
		stored string
		want   string
	}{
		{"same-key stored GUID with changed URL text is preserved", "https://nyaa.si/view/42?utm=x", "https://nyaa.si/view/42?utm=x"},
		{"foreign stored GUID self-heals to the fresh canonical URL", "https://evil.example/view/42", "https://nyaa.si/view/42"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "feed.json")
			writeSnapshotFile(t, path, &snapshot{
				Owners:    owns(),
				Published: map[string]bool{"nyaa:42": true},
				NyaaFeed: []journalItem{
					{Title: "Show - S01 (1080p) [G]", GUID: tc.stored, PubDate: first, Key: "nyaa:42", AniListID: 7, FirstSeen: first},
				},
			})
			entries := []seadex.Entry{nyaaEntry(7, 42, true, "Show - S01E01 (1080p) [G].mkv")}
			if err := newTestWriter(path, "", false).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
				t.Fatalf("Rebuild: %v", err)
			}
			snap := readSnapshotFile(t, path)
			if len(snap.NyaaFeed) != 1 {
				t.Fatalf("feed = %d items, want 1 (the carried item survives the rebuild)", len(snap.NyaaFeed))
			}
			if got := snap.NyaaFeed[0].GUID; got != tc.want {
				t.Errorf("carried GUID = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestRebuildCarriedTwinGUIDDerivesFromTheServedGUID pins the ORDER the twin is
// stamped in on a refreshed carry: the twin GUID derives from the GUID the item
// is served under, which on a carry is the STORED one, not the freshly rendered
// URL. The two differ whenever a curator edits a tracker link's spelling while
// the tracker identity holds - the same URL-text churn the GUID carry exists for
// - and a twin keyed to a GUID the item is not served under stops keying to its
// original.
func TestRebuildCarriedTwinGUIDDerivesFromTheServedGUID(t *testing.T) {
	const stored = "https://nyaa.si/view/2133634?utm=x"
	path := filepath.Join(t.TempDir(), "feed.json")
	first := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	writeSnapshotFile(t, path, &snapshot{
		Owners:    owns(),
		Published: map[string]bool{"nyaa:2133634": true},
		NyaaFeed: []journalItem{
			{Title: "Lelouch of the Resurrection 1080p [G]", GUID: stored, PubDate: first, Key: "nyaa:2133634", AniListID: 21519, FirstSeen: first},
		},
	})
	entries := []seadex.Entry{{
		AniListID: 21519,
		Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/2133634", IsBest: true, ReleaseGroup: "G",
			Files: []seadex.File{{Length: 7, Name: "Lelouch of the Resurrection (1080p) [G].mkv"}},
		}},
	}}
	info := func(int) EntryInfo {
		return EntryInfo{Title: "Lelouch of the Resurrection", Kind: KindMovie, TvdbID: 79525, TwinEpisodes: []int{4}, SeriesTitle: "Code Geass", SeasonKnown: true}
	}
	if err := newTestWriter(path, "", false).Rebuild(t.Context(), entries, FeedInfo{Entry: info}, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 {
		t.Fatalf("nyaa feed = %d rows, want 1 (the carried item is refreshed, not re-journaled)", len(snap.NyaaFeed))
	}
	it := snap.NyaaFeed[0]
	if it.GUID != stored {
		t.Fatalf("GUID = %q, want the stored %q (the fixture's premise: the fresh URL differs)", it.GUID, stored)
	}
	if it.SonarrTitle != "Code Geass S00E04 1080p [G]" {
		t.Fatalf("SonarrTitle = %q, want the twin title (the fixture must produce a twin at all)", it.SonarrTitle)
	}
	if want := stored + "#sonarr"; it.SonarrGUID != want {
		t.Errorf("SonarrGUID = %q, want %q derived from the served GUID", it.SonarrGUID, want)
	}
}

// TestRebuildCarriesABItemWhenPasskeyRemoved pins the reversibility of the AB
// passkey - the tracker's SECOND off switch, beside blanking its Torznab URL. A
// carry that dropped a journaled AnimeBytes item as soon as ab_passkey went missing
// destroyed the AB journal in one rebuild, and the never-pruned seen ledger stopped
// those releases ever returning, so removing the key to debug something cost the
// un-grabbed part of the journal window permanently. A passkey only supplies the
// grabbable LINK and nothing unservable escapes (items persist GUID-only; the reader
// clears the AB feed while no passkey is set), so the item is CARRIED.
func TestRebuildCarriesABItemWhenPasskeyRemoved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	first := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	writeSnapshotFile(t, path, &snapshot{
		Owners:    owns(),
		Published: map[string]bool{"ab:1167293": true},
		ABFeed: []journalItem{
			{Title: "Frieren - S01 (BD Remux 1080p) [PMR]", GUID: "https://animebytes.tv/torrents.php?id=86576&torrentid=1167293", PubDate: first, Key: "ab:1167293", AniListID: 154587, FirstSeen: first},
		},
	})
	entries := []seadex.Entry{{
		AniListID: 154587,
		Torrents: []seadex.Torrent{{
			Tracker: "AB", URL: "/torrents.php?id=86576&torrentid=1167293", InfoHash: "<redacted>",
			IsBest: true, ReleaseGroup: "PMR",
			Files: []seadex.File{{Length: 1, Name: "Frieren - S01E01 (BD Remux 1080p) [PMR].mkv"}},
		}},
	}}
	w := NewFeedWriter(&FeedWriterConfig{Path: path, ABTorznabURL: "http://prowlarr/2/api"}, nil, nil)
	if err := w.Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if snap := readSnapshotFile(t, path); len(snap.ABFeed) != 1 {
		t.Errorf("ab feed = %+v, want the carried item kept: the passkey is a reversible off switch", snap.ABFeed)
	}
}

// TestRebuildCarriesNonCuratedABItemWhenPasskeyRemoved pins the sibling arm:
// a previously journaled AnimeBytes item whose torrent has LEFT the curation set
// is carried through a passkey-less window for the same reason as a still-curated
// one, so the restored AB feed is not an arbitrary subset of what it held.
func TestRebuildCarriesNonCuratedABItemWhenPasskeyRemoved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	first := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	writeSnapshotFile(t, path, &snapshot{
		Owners:    owns(),
		Published: map[string]bool{"ab:1167293": true},
		ABFeed: []journalItem{
			{Title: "Frieren - S01 (BD Remux 1080p) [PMR]", GUID: "https://animebytes.tv/torrents.php?id=86576&torrentid=1167293", PubDate: first, Key: "ab:1167293", AniListID: 154587, FirstSeen: first},
		},
	})
	// No entries: the carried item's torrent is absent from the curation set,
	// exercising the non-curated carry arm.
	w := NewFeedWriter(&FeedWriterConfig{Path: path, ABTorznabURL: "http://prowlarr/2/api"}, nil, nil)
	if err := w.Rebuild(t.Context(), nil, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if snap := readSnapshotFile(t, path); len(snap.ABFeed) != 1 {
		t.Errorf("ab feed = %+v, want the carried non-curated item kept through a passkey-less window", snap.ABFeed)
	}
}

// TestRebuildCarriesCuratedABItemWhenRenderFailsWithoutPasskey pins
// refreshCarriedItem's residual AnimeBytes arm: an item still IN the curation set
// whose fresh render fails on every occurrence (here no files and no release group,
// so no title synthesizes) while no indexer.ab_passkey is configured keeps its
// STORED render instead of being dropped. The drop would be permanent - the
// never-pruned publication log still holds the identity, so growJournal can never
// re-admit the release - and it is invisible in every count assertion that only
// watches a renderable item.
func TestRebuildCarriesCuratedABItemWhenRenderFailsWithoutPasskey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	first := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
	const guid = "https://animebytes.tv/torrents.php?id=86576&torrentid=1000"
	const stored = "Stored AB Show - S01 (1080p) [G]"
	writeSnapshotFile(t, path, &snapshot{
		Owners:    owns(keyed("ab:1000", true)),
		Published: map[string]bool{"ab:1000": true},
		ABFeed: []journalItem{{
			Title: stored, GUID: guid, PubDate: first,
			Key: "ab:1000", AniListID: 11, FirstSeen: first,
		}},
	})
	// AnimeBytes configured (its Torznab URL is set) with the passkey REMOVED.
	w := newTestWriter(path, "", true)
	w.now = func() time.Time { return first.Add(time.Hour) }
	// The same torrent, still curated, but unrenderable: no files and no release
	// group, so synthesizeTitle yields nothing for every occurrence.
	entries := []seadex.Entry{{
		AniListID: 11,
		Torrents: []seadex.Torrent{{
			Tracker: "AB", URL: "/torrents.php?id=86576&torrentid=1000", IsBest: true,
		}},
	}}
	if err := w.Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.ABFeed) != 1 {
		t.Fatalf("ab_feed = %d items, want the stored item carried (a drop is permanent: the publication log keeps the identity): %+v",
			len(snap.ABFeed), snap.ABFeed)
	}
	got := snap.ABFeed[0]
	if got.Title != stored {
		t.Errorf("carried title = %q, want the stored render %q", got.Title, stored)
	}
	if !got.FirstSeen.Equal(first) {
		t.Errorf("carried FirstSeen = %v, want the stored %v", got.FirstSeen, first)
	}
	if got.GUID != guid {
		t.Errorf("carried GUID = %q, want the stored %q", got.GUID, guid)
	}
}

// TestRebuildDefersNewABItemUntilPasskeyArrives pins the GROWTH half of the
// AB-passkey reversibility the two carry tests above pin: a release SeaDex curates
// while ab_passkey is unset is NOT journaled and NOT published, so it journals as
// new - with a grabbable link - on the first rebuild after the passkey arrives.
// Folding its identity into the never-pruned log BEFORE the render would journal it
// GUID-only; with the log written on PUBLICATION the general rule (a failed render
// is retryable, never terminal) covers the case at the root. The nudge still fires
// and still counts it.
func TestRebuildDefersNewABItemUntilPasskeyArrives(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	log, rec := capture.New()
	entries := []seadex.Entry{{
		AniListID: 154587,
		Torrents: []seadex.Torrent{{
			Tracker: "AB", URL: "/torrents.php?id=86576&torrentid=1167293", InfoHash: "<redacted>",
			IsBest: true, ReleaseGroup: "PMR",
			Files: []seadex.File{{Length: 1, Name: "Frieren - S01E01 (BD Remux 1080p) [PMR].mkv"}},
		}},
	}}
	w := NewFeedWriter(&FeedWriterConfig{Path: path, ABTorznabURL: "http://prowlarr/2/api"}, log, nil)
	if err := w.Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.ABFeed) != 0 {
		t.Fatalf("ab feed = %+v, want nothing journaled while no passkey can build a grabbable link", snap.ABFeed)
	}
	if snap.Published["ab:1167293"] {
		t.Error("publication log recorded ab:1167293 although nothing was served; the log is never pruned, so the release could never journal as new")
	}
	if v, ok := rec.AttrValue("ab RSS feed empty of grabbable links", "ab_releases_skipped"); !ok || v != "1" {
		t.Errorf("operator nudge missing or miscounted (got %q, found=%v); log output:\n%s", v, ok, strings.Join(rec.Messages(), "\n"))
	}
	// The nudge's promise, which only an unwritten log can keep: setting the
	// passkey journals the release, with a grabbable link.
	withKey := newTestWriter(path, strings.Repeat("a", 32), true)
	if err := withKey.Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild with a passkey configured: %v", err)
	}
	snap = readSnapshotFile(t, path)
	if len(snap.ABFeed) != 1 {
		t.Fatalf("ab feed = %+v, want the release journaled once the passkey arrives", snap.ABFeed)
	}
	if got := snap.ABFeed[0]; got.Key != "ab:1167293" || got.GUID == "" {
		t.Errorf("journaled item = %+v, want the AB key and its tracker page URL as GUID", got)
	}
	if !snap.Published["ab:1167293"] {
		t.Error("publication log missing ab:1167293 after the release entered the served feed")
	}
}

// TestRebuildRebasesFutureFirstSeenCarriedItem pins the clock-rollback guard:
// a carried item whose FirstSeen is AHEAD of the wall clock (a clock rollback,
// or a snapshot restored from a future-skewed host) is kept but rebased to
// now - FirstSeen and PubDate move to the current rebuild time, bounding its
// remaining journal lifetime to feedJournalMaxAge instead of letting the
// negative age hold it in RSS until the clock catches up plus 14 days - and
// the rebase is counted on the snapshot log line.
func TestRebuildRebasesFutureFirstSeenCarriedItem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	log, rec := capture.New()
	w := NewFeedWriter(&FeedWriterConfig{Path: path, NyaaTorznabURL: "http://prowlarr/1/api"}, log, nil)
	t0 := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return t0 }
	future := t0.Add(72 * time.Hour)
	writeSnapshotFile(t, path, &snapshot{
		Owners:    owns(),
		Published: map[string]bool{"nyaa:42": true},
		NyaaFeed: []journalItem{
			{Title: "Show - S01 (1080p) [G]", GUID: "https://nyaa.si/view/42", DownloadURL: "https://nyaa.si/download/42.torrent", PubDate: future, Key: "nyaa:42", AniListID: 7, FirstSeen: future},
		},
	})
	if err := w.Rebuild(t.Context(), nil, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 {
		t.Fatalf("feed = %d items, want 1 (the future-stamped item survives the clock correction)", len(snap.NyaaFeed))
	}
	if !snap.NyaaFeed[0].FirstSeen.Equal(t0) || !snap.NyaaFeed[0].PubDate.Equal(t0) {
		t.Errorf("rebased FirstSeen/PubDate = %v/%v, want both %v", snap.NyaaFeed[0].FirstSeen, snap.NyaaFeed[0].PubDate, t0)
	}
	if got, ok := rec.AttrValue("indexer feed snapshot written", "journal_clock_rebased"); !ok || got != "1" {
		t.Errorf("journal_clock_rebased = %q (found=%v), want 1; log:\n%s", got, ok, strings.Join(rec.Messages(), "\n"))
	}
}

// TestRebuildDropsKeylessSeededItem pins where a journal-bookkeeping-less item is
// refused: a post-journal snapshot (publication log present) whose feed carries an
// item with no Key or no FirstSeen violates the shared decode gate's journal-record
// invariant (validJournalRecord), so THAT item is dropped at decode and never
// carried - the reason the reader cannot serve such an item forever in
// resident-idle mode. The rest of the snapshot survives, since a per-item defect
// must not re-baseline the journal or cost the curation set, so no malformed warning
// fires. carryJournal's per-item guards stay as defense in depth.
func TestRebuildDropsKeylessSeededItem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	const seeded = `{"version":2,"owners":{},"published":{"nyaa:11":true},"nyaa_feed":[{"Title":"orphan","GUID":"https://nyaa.si/view/9"},` +
		`{"Title":"no first seen","GUID":"https://nyaa.si/view/10","Key":"nyaa:10"},` +
		`{"Title":"kept","GUID":"https://nyaa.si/view/11","Key":"nyaa:11","FirstSeen":"2026-07-01T00:00:00Z","PubDate":"2026-07-01T00:00:00Z"}],"ab_feed":[]}`
	if err := os.WriteFile(path, []byte(seeded), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	log, rec := capture.New()
	w := NewFeedWriter(&FeedWriterConfig{Path: path, NyaaTorznabURL: "http://prowlarr/1/api"}, log, nil)
	w.now = func() time.Time { return time.Date(2026, time.July, 2, 0, 0, 0, 0, time.UTC) }
	if err := w.Rebuild(t.Context(), nil, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 || snap.NyaaFeed[0].Key != "nyaa:11" {
		t.Errorf("feed = %+v, want only the bookkeeping-complete nyaa:11 (a bookkeeping-less item cannot be carried: it could never be pruned or re-rendered)", snap.NyaaFeed)
	}
	if rec.Contains(msgSnapshotMalformed) {
		t.Errorf("a journal item without identity or first-seen re-baselined the whole journal; log:\n%s", strings.Join(rec.Messages(), "\n"))
	}
}

// TestPrepareCarriedItemCarriesAnInWindowItem pins the phase's surviving verdict.
// The Key/FirstSeen invariant lives in the shared decode gate (validJournalRecord,
// applied by pruneJournalFeed), and the persisted-input boundary is covered by
// TestRebuildDropsKeylessSeededItem.
func TestPrepareCarriedItemCarriesAnInWindowItem(t *testing.T) {
	now := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
	carryable := journalItem{Title: "Show - S01 (1080p) [G]", Key: "nyaa:42", FirstSeen: now.Add(-time.Hour)}
	var js journalStats
	if p := (&journalPass{js: &js, now: now}); !p.prepareCarriedItem(&carryable) {
		t.Error("prepareCarriedItem(a keyed, in-window item) = false, want true")
	}
	if js.dropped != 0 {
		t.Errorf("dropped = %d, want 0 for a carryable item", js.dropped)
	}
}

// TestRebuildSkipsTitlelessTorrentAsUnresolvable pins the unresolvable accounting
// AND the publication rule it turns on. A newly curated torrent with a parseable
// tracker key but no files and no release group synthesizes no title at all, so it
// is excluded from the journal (an arr cannot parse a title-less item) and counted
// on the pass log line as skipped_unresolvable - the signal that an upstream
// data-shape change is shrinking the feed. Its identity must NOT be recorded:
// nothing was published, the log is never pruned, and the render failed on an
// upstream DATA property, so a curator adding files later must journal as new.
func TestRebuildSkipsTitlelessTorrentAsUnresolvable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	entries := []seadex.Entry{{
		AniListID: 7,
		Torrents:  []seadex.Torrent{{Tracker: "Nyaa", URL: "https://nyaa.si/view/7", IsBest: true}},
	}}
	log, rec := capture.New()
	if err := NewFeedWriter(&FeedWriterConfig{Path: path, NyaaTorznabURL: "http://prowlarr/1/api"}, log, nil).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 {
		t.Errorf("feed = %+v, want empty (a title-less item cannot be parsed by an arr)", snap.NyaaFeed)
	}
	if snap.Published["nyaa:7"] {
		t.Errorf("publication log recorded nyaa:7 though nothing was published: %v; "+
			"the log is never pruned, so the corrected upstream record could never journal as new", snap.Published)
	}
	if got, ok := rec.AttrValue("indexer feed snapshot written", "skipped_unresolvable"); !ok || got != "1" {
		t.Errorf("skipped_unresolvable = %q (found=%v), want 1; log:\n%s", got, ok, strings.Join(rec.Messages(), "\n"))
	}
}

// TestRebuildCountsEachSkippedReleaseOnce: a release two entries list is one
// release on the pass line's skip counters, whichever counter holds it: an
// in-scope release with no key, one with no title and an AnimeBytes one with
// no passkey.
func TestRebuildCountsEachSkippedReleaseOnce(t *testing.T) {
	media := []seadex.File{{Length: 1 << 30, Name: "Show - S01E01 (1080p) [G].mkv"}}
	tests := map[string]struct {
		cfg     FeedWriterConfig
		attr    capture.AttrName
		torrent seadex.Torrent
	}{
		"no key": {
			torrent: seadex.Torrent{Tracker: "AB", URL: "/details.php?torrent=1167293", InfoHash: "<redacted>", Files: media},
			cfg:     FeedWriterConfig{UpstreamConfig: UpstreamConfig{ABPasskey: "PK", ABTorznabURL: "http://prowlarr/2/api"}},
			attr:    "skipped_unresolvable",
		},
		"no title": {
			torrent: seadex.Torrent{Tracker: "Nyaa", URL: "https://nyaa.si/view/7"},
			cfg:     FeedWriterConfig{NyaaTorznabURL: "http://prowlarr/1/api"},
			attr:    "skipped_unresolvable",
		},
		"no passkey": {
			torrent: seadex.Torrent{Tracker: "AB", URL: "/torrents.php?id=86576&torrentid=1167293", InfoHash: "<redacted>", Files: media},
			cfg:     FeedWriterConfig{ABTorznabURL: "http://prowlarr/2/api"},
			attr:    "ab_releases_skipped",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "feed.json")
			seedEmptyFeed(t, path)
			entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{tc.torrent}}, {AniListID: 2, Torrents: []seadex.Torrent{tc.torrent}}}
			log, rec := capture.New()
			cfg := tc.cfg
			cfg.Path = path
			if err := NewFeedWriter(&cfg, log, nil).Rebuild(t.Context(), entries, FeedInfo{}, FullPass); err != nil {
				t.Fatalf("Rebuild: %v", err)
			}
			if got, ok := rec.AttrValue("indexer feed snapshot written", tc.attr); !ok || got != "1" {
				t.Errorf("%s = %q (found=%v), want 1; log:\n%s", tc.attr, got, ok, strings.Join(rec.Messages(), "\n"))
			}
		})
	}
}

// TestRebuildCountsIdentitylessABTorrentAsUnresolvable pins journalIfNew's
// no-identity accounting: an enabled AnimeBytes torrent whose info hash is
// redacted (AB always redacts) and whose URL shape is unrecognized carries no
// identity signal at all - the exact shape an upstream AB URL change produces
// - so the rebuild must report it as skipped_unresolvable on the snapshot log
// line instead of silently losing the release from both the RSS journal and
// search curation. An intentionally disabled AB scope (no ab_torznab_url)
// stays silent: the operator opted out, so the loss is not a fault signal.
func TestRebuildCountsIdentitylessABTorrentAsUnresolvable(t *testing.T) {
	entries := []seadex.Entry{{
		AniListID: 5,
		Torrents: []seadex.Torrent{{
			Tracker: "AB", URL: "/details.php?torrent=1167293", InfoHash: "<redacted>", IsBest: true,
			Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
		}},
	}}
	tests := map[string]struct {
		cfg  UpstreamConfig
		want int64
	}{
		"enabled AB counts the loss":  {cfg: UpstreamConfig{ABPasskey: "PK", ABTorznabURL: "http://prowlarr/2/api"}, want: 1},
		"disabled AB scope is silent": {cfg: UpstreamConfig{}, want: 0},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "feed.json")
			seedEmptyFeed(t, path)
			log, rec := capture.New()
			if err := NewFeedWriter(&FeedWriterConfig{Path: path, UpstreamConfig: tc.cfg}, log, nil).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
				t.Fatalf("Rebuild: %v", err)
			}
			if snap := readSnapshotFile(t, path); len(snap.ABFeed) != 0 {
				t.Errorf("identity-less AB release leaked into the feed: %d items, want 0", len(snap.ABFeed))
			}
			want := strconv.FormatInt(tc.want, 10)
			if got, ok := rec.AttrValue("indexer feed snapshot written", "skipped_unresolvable"); !ok || got != want {
				t.Errorf("skipped_unresolvable = %q (found=%v), want %s; log:\n%s", got, ok, want, strings.Join(rec.Messages(), "\n"))
			}
		})
	}
}

// TestRebuildUnknownTrackerWithHashSilentlyIgnored pins the tail-tracker
// guard for a torrent that DOES carry a stable identity: an
// AnimeTosho/RuTracker release with a valid info hash is silently ignored -
// never counted unresolvable, since the tail is expected - and contributes
// NOTHING to the publication log: AnimeTosho is a Nyaa mirror carrying the
// identical info hash, so folding it would let catalogue order decide
// whether the Nyaa listing of the same bytes ever journals (see
// TestRebuildMirrorTrackerCannotSuppressNyaaJournal).
func TestRebuildUnknownTrackerWithHashSilentlyIgnored(t *testing.T) {
	const hash = "143ed15e5e3df072ae91adaeb149973a887590dd"
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	entries := []seadex.Entry{{
		AniListID: 5,
		Torrents: []seadex.Torrent{{
			Tracker: "AnimeTosho", URL: "https://animetosho.org/view/1", InfoHash: hash, IsBest: true,
			Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
		}},
	}}
	log, rec := capture.New()
	if err := NewFeedWriter(&FeedWriterConfig{Path: path}, log, nil).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 || len(snap.ABFeed) != 0 {
		t.Errorf("unknown tracker leaked into a feed: nyaa=%d ab=%d", len(snap.NyaaFeed), len(snap.ABFeed))
	}
	if snap.Published[hash] {
		t.Errorf("tail-tracker hash folded into the publication log, want absent (a mirror's hash must not pre-mark the Nyaa listing): %v", snap.Published)
	}
	if got, ok := rec.AttrValue("indexer feed snapshot written", "skipped_unresolvable"); !ok || got != "0" {
		t.Errorf("skipped_unresolvable = %q (found=%v), want 0 (the tail is silently ignored, not an upstream fault signal)", got, ok)
	}
}

// TestRebuildServesACarriedItemThatNoLongerRenders pins the carry of a
// still-curated item that can no longer render: a journaled torrent whose
// current SeaDex record has lost its files and release group synthesizes no
// title, so the item keeps its stored title and is served. A drop would be
// permanent, since the never-pruned publication log stops growJournal
// re-admitting the release once the upstream record is corrected. Nothing is
// counted as journal_dropped, and nothing as an AB passkey skip either.
func TestRebuildServesACarriedItemThatNoLongerRenders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	first := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	writeSnapshotFile(t, path, &snapshot{
		Owners:    owns(keyed("nyaa:42", true)),
		Published: map[string]bool{"nyaa:42": true},
		NyaaFeed: []journalItem{
			{Title: "Show - S01 (1080p) [G]", GUID: "https://nyaa.si/view/42", DownloadURL: "https://nyaa.si/download/42.torrent", PubDate: first, Key: "nyaa:42", AniListID: 7, FirstSeen: first, TitlePolicy: titlePolicyVersion},
		},
	})
	entries := []seadex.Entry{{
		AniListID: 7,
		Torrents:  []seadex.Torrent{{Tracker: "Nyaa", URL: "https://nyaa.si/view/42", IsBest: true}},
	}}
	log, rec := capture.New()
	if err := NewFeedWriter(&FeedWriterConfig{Path: path, NyaaTorznabURL: "http://prowlarr/1/api"}, log, nil).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 {
		t.Fatalf("nyaa feed = %+v, want the carried item kept on its stored render", snap.NyaaFeed)
	}
	if got := snap.NyaaFeed[0]; !got.FirstSeen.Equal(first) || got.GUID != "https://nyaa.si/view/42" {
		t.Errorf("carried item = (%q, %v), want its own GUID and date %v", got.GUID, got.FirstSeen, first)
	}
	if got := titlesOf(served(t, path, requesterMovies)); !slices.Equal(got, []string{"Show - S01 (1080p) [G]"}) {
		t.Errorf("RSS serves %q, want the stored title", got)
	}
	if !snap.Published["nyaa:42"] {
		t.Errorf("publication log lost the carried identity: %v", snap.Published)
	}
	if got, ok := rec.AttrValue("indexer feed snapshot written", "journal_dropped"); !ok || got != "0" {
		t.Errorf("journal_dropped = %q (found=%v), want 0; log:\n%s", got, ok, strings.Join(rec.Messages(), "\n"))
	}
	// The carry-path twin of skipped_unresolvable, and the only signal above Debug
	// that a systematic upstream data change stops every carried item rendering.
	if got, ok := rec.AttrValue("indexer feed snapshot written", "journal_stored_unrenderable"); !ok || got != "1" {
		t.Errorf("journal_stored_unrenderable = %q (found=%v), want 1; log:\n%s", got, ok, strings.Join(rec.Messages(), "\n"))
	}
	if rec.Contains("ab RSS feed empty of grabbable links") {
		t.Errorf("the unresolvable render was counted as an AB passkey skip; log:\n%s", strings.Join(rec.Messages(), "\n"))
	}
}

// TestRenderJournalItemFallsBackToRenderableOccurrence pins the multi-entry
// fallback contract: when the lowest-AniList-ID occurrence of a journal key
// cannot synthesize a title (no files, no release group) but a higher sibling
// with the same key can, the item renders from the renderable sibling instead
// of being rejected - one partial upstream occurrence must not permanently
// deny the release RSS while buildCuration still exposes it to search - and
// the marker fold still spans ALL occurrences.
func TestRenderJournalItemFallsBackToRenderableOccurrence(t *testing.T) {
	w := newTestWriter(filepath.Join(t.TempDir(), "feed.json"), "", false)
	// Lowest AniList ID: no files and no release group -> no parseable title.
	partial := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/77", IsBest: true,
	}}}
	full := &seadex.Entry{AniListID: 2, Torrents: []seadex.Torrent{{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/77",
		Files: []seadex.File{{Length: 9, Name: "Show - S01E01 (1080p) [G].mkv"}},
	}}}
	refs := []curatedRef{
		{entry: partial, torrent: &partial.Torrents[0]},
		{entry: full, torrent: &full.Torrents[0]},
	}
	it, outcome := w.renderJournalItem("nyaa:77", refsEvidence("nyaa:77", refs), func(int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID} }, nil)
	if outcome != renderServed {
		t.Fatalf("renderJournalItem outcome = %v, want served: a renderable sibling must render", outcome)
	}
	if it.AniListID != 2 {
		t.Errorf("AniListID = %d, want 2 (the first RENDERABLE occurrence in AniList-ID order)", it.AniListID)
	}
	if it.Title == "" {
		t.Error("Title is empty, want the sibling's synthesized title")
	}
	if it.DownloadVolumeFactor != dvfBest {
		t.Errorf("marker = %q, want %q (best-wins fold must still span the unrenderable occurrence)", it.DownloadVolumeFactor, dvfBest)
	}
}

// TestRenderJournalItemOrderIndependentForDuplicateRelationRows pins the
// TOTALITY of renderJournalItem's synthesis order for the shape the ordering
// exists to close: two occurrences of one journal key that share their AniList
// ID, URL, tracker AND info hash (a duplicated trs relation row) while carrying
// different Files. Ordering only on the torrent's identity bytes leaves those
// rows comparing equal, so SortStableFunc keeps catalogue order and the served
// GUID alternates between two titles and sizes as the catalogue is re-fetched.
// Both permutations must render the same observable item.
func TestRenderJournalItemOrderIndependentForDuplicateRelationRows(t *testing.T) {
	w := newTestWriter(filepath.Join(t.TempDir(), "feed.json"), "", false)
	hash := strings.Repeat("b", 40)
	// One entry, two identical-identity relation rows with different payloads.
	entry := &seadex.Entry{AniListID: 7, Torrents: []seadex.Torrent{
		{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/77", InfoHash: hash,
			Files: []seadex.File{{Length: 9, Name: "Show - S01E01 (1080p) [A].mkv"}},
		},
		{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/77", InfoHash: hash,
			Files: []seadex.File{{Length: 12, Name: "Show - S01E02 (1080p) [B].mkv"}},
		},
	}}
	forward := []curatedRef{
		{entry: entry, torrent: &entry.Torrents[0]},
		{entry: entry, torrent: &entry.Torrents[1]},
	}
	reversed := []curatedRef{forward[1], forward[0]}
	infoFor := func(int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID} }

	first, outcome := w.renderJournalItem("nyaa:77", refsEvidence("nyaa:77", forward), infoFor, nil)
	if outcome != renderServed {
		t.Fatalf("renderJournalItem(forward) outcome = %v, want served", outcome)
	}
	if first.Title == "" {
		t.Fatal("renderJournalItem(forward) Title is empty, want a synthesized title")
	}
	second, outcome := w.renderJournalItem("nyaa:77", refsEvidence("nyaa:77", reversed), infoFor, nil)
	if outcome != renderServed {
		t.Fatalf("renderJournalItem(reversed) outcome = %v, want served", outcome)
	}
	if first.Title != second.Title {
		t.Errorf("Title = %q under reversed catalogue order, want %q: duplicated relation rows must not depend on catalogue order",
			second.Title, first.Title)
	}
	if first.Size != second.Size {
		t.Errorf("Size = %d under reversed catalogue order, want %d", second.Size, first.Size)
	}
}

// TestRebuildDropsCarriedItemWarnedByStoredHashOnly pins carryItem's
// stored-hash branch (warnedSet.retracts via ws.ids[it.InfoHash]) in isolation: the carried
// nyaa:99 item has NO current occurrence in the catalogue (so its key never
// enters the widened carry-drop key set), but its stored info hash matches a
// Broken torrent journaled under a DIFFERENT key (nyaa:41). The carried item
// must still be retracted through the stored hash - deleting the
// warnedSet.retracts' stored-hash branch would leave it serving warned bytes on RSS -
// and the drop is counted on the snapshot log line.
func TestRebuildDropsCarriedItemWarnedByStoredHashOnly(t *testing.T) {
	log, rec := capture.New()
	path := filepath.Join(t.TempDir(), "feed.json")
	hash := strings.Repeat("a", 40)
	writeSnapshotFile(t, path, &snapshot{
		Owners:    owns(keyed("nyaa:99", true)),
		Published: map[string]bool{"nyaa:99": true},
		NyaaFeed: []journalItem{
			{Title: "Show - S01 (1080p) [W]", GUID: "https://nyaa.si/view/99", DownloadURL: "https://nyaa.si/download/99.torrent", InfoHash: hash, PubDate: time.Now().UTC(), Key: "nyaa:99", AniListID: 8, FirstSeen: time.Now().UTC()},
		},
	})
	entries := []seadex.Entry{{
		AniListID: 7,
		Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/41", IsBest: true,
			InfoHash: hash,
			Tags:     []string{"Broken"},
			Files:    []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [W].mkv"}},
		}},
	}}
	if err := newLoggedExcludingTestWriter(path, log).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 {
		t.Errorf("nyaa feed = %+v, want empty (the carried item's stored hash is warned under a different key)", snap.NyaaFeed)
	}
	if got, ok := rec.AttrValue("indexer feed snapshot written", "journal_warned_dropped"); !ok || got != "1" {
		t.Errorf("snapshot log line journal_warned_dropped = %q (found=%v), want 1 (the hash-retracted carried item); log output:\n%s", got, ok, strings.Join(rec.Messages(), "\n"))
	}
}

// TestRebuildDropsCarriedItemWarnedAcrossTrackers pins the CROSS-SCOPE half of the
// warned-identity rule identitySignals documents - a curator warning against the
// bytes retracts every tracker listing of them, which is why its info hash stays
// un-namespaced while publicationSignals' is scope-qualified. The same release
// cross-posted to Nyaa and AnimeBytes is one set of bytes, so an AnimeBytes
// occurrence tagged Broken must retract the carried Nyaa item storing that hash AND
// keep the un-warned Nyaa occurrence out of the search curation set. The three
// sibling warned tests retract within ONE tracker, so only this one fails loudly.
func TestRebuildDropsCarriedItemWarnedAcrossTrackers(t *testing.T) {
	const sharedHash = "143ed15e5e3df072ae91adaeb149973a887590dd"
	path := filepath.Join(t.TempDir(), "feed.json")
	first := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	writeSnapshotFile(t, path, &snapshot{
		Owners:    owns(),
		Published: map[string]bool{"nyaa:42": true, "nyaa:h:" + sharedHash: true},
		NyaaFeed: []journalItem{
			{Title: "Show - S01 (1080p) [G]", GUID: "https://nyaa.si/view/42", InfoHash: sharedHash, PubDate: first, Key: "nyaa:42", AniListID: 7, FirstSeen: first},
		},
	})
	files := []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}}
	entries := []seadex.Entry{{
		AniListID: 7,
		Torrents: []seadex.Torrent{
			{
				Tracker: "AB", URL: "/torrents.php?id=1&torrentid=555", InfoHash: sharedHash,
				IsBest: true, Tags: []string{"Broken"}, Files: files,
			},
			{
				Tracker: "Nyaa", URL: "https://nyaa.si/view/42", InfoHash: sharedHash,
				IsBest: true, Files: files,
			},
		},
	}}
	log, rec := capture.New()
	w := newExcludingTestWriter(path)
	w.log = log
	if err := w.Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 {
		t.Errorf("nyaa feed = %+v, want empty (a warning against the bytes must retract every tracker's listing of them)", snap.NyaaFeed)
	}
	if byKeyOf(&snap)["nyaa:42"] || byHashOf(&snap)[sharedHash] {
		t.Errorf("curation set still marks the cross-posted listing: keys = %v, hashes = %v", byKeyOf(&snap), byHashOf(&snap))
	}
	if got, ok := rec.AttrValue("indexer feed snapshot written", "journal_warned_dropped"); !ok || got != "1" {
		t.Errorf("journal_warned_dropped = %q (found=%v), want 1; log:\n%s", got, ok, strings.Join(rec.Messages(), "\n"))
	}
}

// TestACarriedItemSeaDexStillListsIsJudgedByItsListing: a release SeaDex
// still lists stays served under the hash it lists now when a tagged listing
// names its old hash.
func TestACarriedItemSeaDexStillListsIsJudgedByItsListing(t *testing.T) {
	old, corrected := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, tc := range []struct {
		name, now string
	}{
		{"a corrected hash", corrected},
		{"a removed hash", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "feed.json")
			seedEmptyFeed(t, path)
			w := newExcludingTestWriter(path)
			start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
			listed := showTorrent()
			listed.InfoHash = old
			rebuildWith(t, w, testReads, start, []seadex.Entry{{AniListID: 5, Torrents: []seadex.Torrent{listed}}}, showInfo, FullPass)
			if got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:11"); got.InfoHash != old {
				t.Fatalf("first pass stored InfoHash %q, want %q (the fixture's premise)", got.InfoHash, old)
			}
			listed.InfoHash = tc.now
			tagged := showTorrent()
			tagged.URL, tagged.InfoHash, tagged.Tags = "https://nyaa.si/view/12", old, []string{"Broken"}
			log, rec := capture.New()
			w.log = log
			rebuildWith(t, w, testReads, start.Add(time.Hour), []seadex.Entry{
				{AniListID: 5, Torrents: []seadex.Torrent{listed}},
				{AniListID: 6, Torrents: []seadex.Torrent{tagged}},
			}, showInfo, FullPass)
			items := served(t, path, requesterTV)
			if len(items) != 1 {
				t.Fatalf("served %d items %v, want the one listed release", len(items), titlesOf(items))
			}
			if got := items[0]; got.GUID != "https://nyaa.si/view/11" || got.InfoHash != tc.now || !got.PubDate.Equal(start) {
				t.Errorf("served (GUID, InfoHash, PubDate) = (%q, %q, %v), want (%q, %q, %v)",
					got.GUID, got.InfoHash, got.PubDate, "https://nyaa.si/view/11", tc.now, start)
			}
			if got, ok := rec.AttrValue("indexer feed snapshot written", "journal_warned_dropped"); !ok || got != "0" {
				t.Errorf("journal_warned_dropped = %q (found=%v), want 0", got, ok)
			}
			snap := readSnapshotFile(t, path)
			keys := byKeyOf(&snap)
			_, listedKept := keys["nyaa:11"]
			_, taggedKept := keys["nyaa:12"]
			if !listedKept || taggedKept {
				t.Errorf("curation keys = %v, want nyaa:11 and not the tagged nyaa:12", keys)
			}
		})
	}
}

// TestRebuildHashVetoesNoveltyAcrossKeyChange pins the multi-signal novelty
// contract publicationSignals documents ("novelty detection survives one signal
// going missing - a URL-shape change upstream"): a torrent whose info hash is
// already in the publication log (under its tracker scope) must NOT re-enter the journal as new when its
// tracker URL changes shape (a new /view id, i.e. a new journal key). Novelty
// is judged across ALL identity signals, so a re-upload or upstream URL change
// keeping the same bytes never re-broadcasts old curation, while both the new
// key and the hash fold into the publication log.
func TestRebuildHashVetoesNoveltyAcrossKeyChange(t *testing.T) {
	const hash = "143ed15e5e3df072ae91adaeb149973a887590dd"
	path := filepath.Join(t.TempDir(), "feed.json")
	w := newTestWriter(path, "", false)
	t0 := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return t0 }

	// Baseline over the torrent at its original URL: key AND hash enter seen.
	orig := seadex.Entry{
		AniListID: 7,
		Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/42", InfoHash: hash, IsBest: true,
			Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
		}},
	}
	if err := w.Rebuild(t.Context(), []seadex.Entry{orig}, routedFeed, FullPass); err != nil {
		t.Fatalf("baseline Rebuild: %v", err)
	}

	// The same torrent re-appears under a NEW view id: its journal key is new
	// but its hash is seen, so it must not journal as new.
	moved := orig
	moved.Torrents = []seadex.Torrent{orig.Torrents[0]}
	moved.Torrents[0].URL = "https://nyaa.si/view/9042"
	t1 := t0.Add(3 * time.Hour)
	w.now = func() time.Time { return t1 }
	if err := w.Rebuild(t.Context(), []seadex.Entry{moved}, routedFeed, FullPass); err != nil {
		t.Fatalf("moved Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 {
		t.Errorf("feed = %d items, want 0 (a seen hash under a new key must veto novelty)", len(snap.NyaaFeed))
	}
	if !snap.Published["nyaa:9042"] || !snap.Published["nyaa:h:"+hash] {
		t.Errorf("publication log missing the new key or the carried hash: %v", snap.Published)
	}
}

// TestRebuildKeyVetoesNoveltyAcrossHashChange pins the mirror image of
// TestRebuildHashVetoesNoveltyAcrossKeyChange: a torrent whose journal KEY is
// already in the publication log must not re-enter the journal as new when its
// info hash changes (SeaDex correcting a hash, or a same-view-id in-place
// replacement). Novelty is vetoed by ANY seen identity signal - not just the
// hash - and the NEW hash still folds into the publication log even though the
// torrent is not new.
func TestRebuildKeyVetoesNoveltyAcrossHashChange(t *testing.T) {
	const hashA = "143ed15e5e3df072ae91adaeb149973a887590dd"
	const hashB = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	path := filepath.Join(t.TempDir(), "feed.json")
	w := newTestWriter(path, "", false)
	t0 := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return t0 }
	orig := seadex.Entry{
		AniListID: 7,
		Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/42", InfoHash: hashA, IsBest: true,
			Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
		}},
	}
	if err := w.Rebuild(t.Context(), []seadex.Entry{orig}, routedFeed, FullPass); err != nil {
		t.Fatalf("baseline Rebuild: %v", err)
	}
	swapped := orig
	swapped.Torrents = []seadex.Torrent{orig.Torrents[0]}
	swapped.Torrents[0].InfoHash = hashB
	w.now = func() time.Time { return t0.Add(3 * time.Hour) }
	if err := w.Rebuild(t.Context(), []seadex.Entry{swapped}, routedFeed, FullPass); err != nil {
		t.Fatalf("swapped Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 {
		t.Errorf("feed = %d items, want 0 (a seen key under a new hash must veto novelty)", len(snap.NyaaFeed))
	}
	if !snap.Published["nyaa:h:"+hashB] || !snap.Published["nyaa:42"] {
		t.Errorf("publication log missing the new hash or the key (every signal must fold even when not new): %v", snap.Published)
	}
}

// TestRebuildJournalsSameHashIndependentlyPerTracker pins the cross-scope half
// of the ledger rule the two novelty tests above pin per scope: the same bytes
// cross-posted to Nyaa and AnimeBytes are two separately journalable releases,
// so a Nyaa occurrence must not consume the AB occurrence's novelty (or the
// reverse - catalogue iteration order would decide which tracker feed ever
// carries it). The ledger's hash entries are scope-namespaced for exactly this
// reason; asserting the two spellings separately means a change that re-folded
// a bare shared hash could not keep this test green.
func TestRebuildJournalsSameHashIndependentlyPerTracker(t *testing.T) {
	const hash = "143ed15e5e3df072ae91adaeb149973a887590dd"
	files := []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}}
	entries := []seadex.Entry{{
		AniListID: 7,
		Torrents: []seadex.Torrent{
			{
				Tracker: "Nyaa", URL: "https://nyaa.si/view/42", InfoHash: hash,
				IsBest: true, Files: files,
			},
			{
				Tracker: "AB", URL: "/torrents.php?id=1&torrentid=123", InfoHash: hash,
				IsBest: true, Files: files,
			},
		},
	}}
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	if err := newTestWriter(path, "PK", true).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 || len(snap.ABFeed) != 1 {
		t.Errorf("feeds = nyaa %d / ab %d items, want 1 each (one tracker's listing must not suppress the other's)",
			len(snap.NyaaFeed), len(snap.ABFeed))
	}
	if !snap.Published["nyaa:h:"+hash] || !snap.Published["ab:h:"+hash] {
		t.Errorf("publication log = %v, want both scope-namespaced hash entries", snap.Published)
	}
}

// TestRebuildKeepsItemAtExactMaxAgeBoundary pins the strict-inequality prune
// boundary carryItem's contract documents ("an item OLDER than
// feedJournalMaxAge leaves the journal"): a carried item whose age equals
// feedJournalMaxAge exactly stays in the feed, and one second past it prunes.
func TestRebuildKeepsItemAtExactMaxAgeBoundary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	w := newTestWriter(path, "", false)
	t0 := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
	first := t0.Add(-feedJournalMaxAge) // age == feedJournalMaxAge exactly
	w.now = func() time.Time { return t0 }
	writeSnapshotFile(t, path, &snapshot{
		Owners:    owns(),
		Published: map[string]bool{"nyaa:42": true},
		NyaaFeed: []journalItem{
			{Title: "Show - S01 (1080p) [G]", GUID: "https://nyaa.si/view/42", DownloadURL: "https://nyaa.si/download/42.torrent", PubDate: first, Key: "nyaa:42", AniListID: 7, FirstSeen: first},
		},
	})
	if err := w.Rebuild(t.Context(), nil, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 {
		t.Fatalf("feed at the exact max-age boundary = %d items, want 1 (only STRICTLY older items prune)", len(snap.NyaaFeed))
	}
	if !snap.NyaaFeed[0].FirstSeen.Equal(first) {
		t.Errorf("FirstSeen = %v, want the original %v", snap.NyaaFeed[0].FirstSeen, first)
	}
	// One second past the boundary the item prunes.
	w.now = func() time.Time { return t0.Add(time.Second) }
	if err := w.Rebuild(t.Context(), nil, routedFeed, FullPass); err != nil {
		t.Fatalf("past-boundary Rebuild: %v", err)
	}
	if snap := readSnapshotFile(t, path); len(snap.NyaaFeed) != 0 {
		t.Errorf("feed one second past the boundary = %d items, want 0", len(snap.NyaaFeed))
	}
}

// TestApplyTitlesSkipsEmptyCachedTitle pins applyTitles' empty-value guard
// (an item without a cached title keeps the title it carries): a cache entry
// holding an EMPTY string must not blank the served title, a non-empty cached
// title the pass judges upgrades it, and an unknown key leaves the item
// untouched.
func TestApplyTitlesSkipsEmptyCachedTitle(t *testing.T) {
	items := []journalItem{
		{Title: "Synth A", Key: "nyaa:1"},
		{Title: "Synth B", Key: "nyaa:2"},
		{Title: "Synth C", Key: "nyaa:3"},
	}
	judged := map[string]packCensus{"nyaa:1": {}, "nyaa:2": {}, "nyaa:3": {}}
	applyTitles(items, map[string]string{"nyaa:1": "", "nyaa:2": "Harvested B"}, titleAudit{census: judged, check: testCheck(t)})
	if items[0].Title != "Synth A" {
		t.Errorf("empty cached title overwrote the synthesized title: %q, want %q", items[0].Title, "Synth A")
	}
	if items[1].Title != "Harvested B" {
		t.Errorf("cached title not applied: %q, want %q", items[1].Title, "Harvested B")
	}
	if items[2].Title != "Synth C" {
		t.Errorf("unknown key changed the title: %q, want %q", items[2].Title, "Synth C")
	}
}

// TestRebuildMirrorTrackerCannotSuppressNyaaJournal pins the tail-tracker
// publication-log guard: AnimeTosho is a Nyaa mirror carrying the IDENTICAL info
// hash, and folding its (never-journalable) occurrence into the publication log
// first - purely a catalogue-order accident - would mark the Nyaa listing of the
// same bytes as already seen, silently denying it RSS exposure forever. A
// tail-tracker occurrence must contribute nothing to the ledger.
func TestRebuildMirrorTrackerCannotSuppressNyaaJournal(t *testing.T) {
	hash := strings.Repeat("a", 40)
	entries := []seadex.Entry{{
		AniListID: 9,
		Torrents: []seadex.Torrent{
			// The mirror occurrence deliberately sorts FIRST in the catalogue.
			{
				Tracker: "AnimeTosho", URL: "https://animetosho.org/view/900", InfoHash: hash, IsBest: true,
				Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
			},
			{
				Tracker: "Nyaa", URL: "https://nyaa.si/view/900", InfoHash: hash, IsBest: true,
				Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
			},
		},
	}}
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	if err := newTestWriter(path, "", false).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 {
		t.Fatalf("nyaa feed = %d items, want 1 (the mirror occurrence must not pre-mark the shared hash seen)", len(snap.NyaaFeed))
	}
	if snap.NyaaFeed[0].Key != "nyaa:900" {
		t.Errorf("journaled key = %q, want nyaa:900", snap.NyaaFeed[0].Key)
	}
}

// TestRebuildBaselineTailTrackerCannotSuppressLaterNyaa pins the fresh-install
// baseline arm of the tail-tracker guard (baselinePublications): an AnimeTosho/
// RuTracker occurrence in the FIRST catalogue must not seed its shared info
// hash into the baseline publication log, or the later supported Nyaa listing of
// the same bytes would be silently denied RSS exposure forever. The growth
// arm is pinned by TestRebuildMirrorTrackerCannotSuppressNyaaJournal; this
// covers baseline construction.
func TestRebuildBaselineTailTrackerCannotSuppressLaterNyaa(t *testing.T) {
	const hash = "143ed15e5e3df072ae91adaeb149973a887590dd"
	path := filepath.Join(t.TempDir(), "feed.json")
	w := newTestWriter(path, "", false)

	tail := seadex.Entry{
		AniListID: 7,
		Torrents: []seadex.Torrent{{
			Tracker:  "AnimeTosho",
			URL:      "https://animetosho.org/view/42",
			InfoHash: hash,
			IsBest:   true,
			Files:    []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
		}},
	}
	if err := w.Rebuild(t.Context(), []seadex.Entry{tail}, routedFeed, FullPass); err != nil {
		t.Fatalf("baseline Rebuild: %v", err)
	}
	if snap := readSnapshotFile(t, path); snap.Published[hash] {
		t.Fatalf("fresh baseline recorded tail-tracker hash %q; a mirror must not suppress a later Nyaa listing", hash)
	}

	nyaa := tail
	nyaa.Torrents = []seadex.Torrent{tail.Torrents[0]}
	nyaa.Torrents[0].Tracker = "Nyaa"
	nyaa.Torrents[0].URL = "https://nyaa.si/view/42"
	if err := w.Rebuild(t.Context(), []seadex.Entry{nyaa}, routedFeed, FullPass); err != nil {
		t.Fatalf("Nyaa Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 {
		t.Fatalf("Nyaa feed = %d items, want 1 (the tail-tracker baseline must not veto later Nyaa novelty)", len(snap.NyaaFeed))
	}
	if snap.NyaaFeed[0].Key != "nyaa:42" {
		t.Errorf("journaled key = %q, want nyaa:42", snap.NyaaFeed[0].Key)
	}
}

// TestRebuildDropsStoredCarriedItemWithBadGUID pins the GUID-identity gate
// (storedIdentityHolds) on both arms that carry a stored render with no fresh
// one: the de-curated carry, and the carry of a still-curated item no
// occurrence renders. Reload derives the SERVED download link from the GUID,
// so a stored GUID that no longer proves the item's identity (foreign-host,
// cross-key or empty) must drop the item rather than plant a fetch target for
// another torrent for its whole journal window; the drop is counted.
func TestRebuildDropsStoredCarriedItemWithBadGUID(t *testing.T) {
	// No files, no release group and no title: nothing to render from.
	unrenderable := []seadex.Entry{{AniListID: 7, Torrents: []seadex.Torrent{{Tracker: "Nyaa", URL: "https://nyaa.si/view/42", IsBest: true}}}}
	for _, arm := range []struct {
		name    string
		entries []seadex.Entry
	}{{"de-curated", nil}, {"unrenderable", unrenderable}} {
		for _, tc := range []struct {
			name string
			guid string
		}{
			{"foreign-host stored GUID", "https://evil.example/view/42"},
			{"cross-key stored GUID", "https://nyaa.si/view/43"},
			{"empty stored GUID", ""},
		} {
			t.Run(arm.name+"/"+tc.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "feed.json")
				first := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
				writeSnapshotFile(t, path, &snapshot{
					Owners:    owns(),
					Published: map[string]bool{"nyaa:42": true},
					NyaaFeed: []journalItem{
						{Title: "Show - S01 (1080p) [G]", GUID: tc.guid, PubDate: first, Key: "nyaa:42", AniListID: 7, FirstSeen: first},
					},
				})
				log, rec := capture.New()
				if err := NewFeedWriter(&FeedWriterConfig{Path: path, NyaaTorznabURL: "http://prowlarr/1/api"}, log, nil).Rebuild(t.Context(), arm.entries, routedFeed, FullPass); err != nil {
					t.Fatalf("Rebuild: %v", err)
				}
				if snap := readSnapshotFile(t, path); len(snap.NyaaFeed) != 0 {
					t.Errorf("nyaa feed = %+v, want empty (a stored carry has no fresh render to self-heal from, so a GUID that no longer proves the item's identity must drop it)", snap.NyaaFeed)
				}
				if got, ok := rec.AttrValue("indexer feed snapshot written", "journal_dropped"); !ok || got != "1" {
					t.Errorf("journal_dropped = %q (found=%v), want 1; log:\n%s", got, ok, strings.Join(rec.Messages(), "\n"))
				}
			})
		}
	}
}

// TestRebuildFallsBackFromUnpublishableOccurrence pins the sibling fallback of the
// render's creation-time GUID-to-Key gate: two entries share one journal key
// (nyaa:77), and the LOWER AniList id - the one the deterministic synthesis order
// tries first - carries an out-of-range-port page URL (":65536" parses, so
// trackerKey/journalKey still mint nyaa:77, but the publisher's 16-bit port check
// drops it). Without the journalIdentityMatches fallback that occurrence would win
// and journal an unpublishable empty GUID, dropped again on every reader load,
// instead of the publishable sibling.
func TestRebuildFallsBackFromUnpublishableOccurrence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	entries := []seadex.Entry{
		{AniListID: 1, Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si:65536/view/77",
			Files: []seadex.File{{Length: 9, Name: "Show - S01E01 (1080p) [G].mkv"}},
		}}},
		{AniListID: 2, Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/77",
			Files: []seadex.File{{Length: 9, Name: "Show - S01E01 (1080p) [G].mkv"}},
		}}},
	}

	if err := newTestWriter(path, "", false).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 {
		t.Fatalf("feed = %d items, want 1 from the publishable sibling", len(snap.NyaaFeed))
	}
	if got := snap.NyaaFeed[0]; got.AniListID != 2 || got.GUID != "https://nyaa.si/view/77" {
		t.Errorf("journal item = (AniListID=%d, GUID=%q), want the publishable sibling (2, %q)", got.AniListID, got.GUID, "https://nyaa.si/view/77")
	}
}

// TestApplyTitlesReportsPackDisagreementOnce pins the title-vs-file-list
// diagnostic: a title whose season-pack verdict contradicts the release's file
// census warns at most once per rebuild (the rest log at Debug), carrying the
// journal key and both verdicts but never the raw title, untrusted tracker text
// the decode tags textsafe.Untrusted. The class pinned here is the one the audit
// does NOT correct (the title names one episode, the census proves a pack): it
// warns with corrected=false and the harvested title still wins verbatim.
func TestApplyTitlesReportsPackDisagreementOnce(t *testing.T) {
	log, rec := capture.New()
	w := newLoggedTestWriter(filepath.Join(t.TempDir(), "feed.json"), log)
	items := []journalItem{
		{Title: "Show S01E01 [720p]", Key: "nyaa:1"},
		{Title: "Other S01E01 [720p]", Key: "nyaa:2"},
		{Title: "Third S01E01 [720p]", Key: "nyaa:3"},
		{Title: "Fourth S01E01 [720p]", Key: "nyaa:4"},
	}
	titles := map[string]string{
		"nyaa:1": "Show - S01E01 [1080p]",   // says episode, census says pack: reported
		"nyaa:2": "Other - S01E01 [1080p]",  // disagrees too, but the latch holds
		"nyaa:3": "Third - S01 [1080p]",     // agrees with the census
		"nyaa:4": "Fourth - S01E01 [1080p]", // agrees the other way
	}
	census := map[string]packCensus{
		"nyaa:1": factsCensus(fileFacts{Grade: packEvidencePack}),
		"nyaa:2": factsCensus(fileFacts{Grade: packEvidencePack}),
		"nyaa:3": factsCensus(fileFacts{Grade: packEvidencePack}),
		"nyaa:4": factsCensus(fileFacts{Grade: packEvidenceSingle, Span: payload.EpisodeSpan{Season: 1, First: 1, Last: 1}}),
	}
	applyTitles(items, titles, titleAudit{census: census, check: testCheck(t), report: w.packDisagreementReporter()})

	const msg = "indexer feed title and file list disagree about a season pack"
	if got := rec.CountLevel(slog.LevelWarn, msg); got != 1 {
		t.Errorf("disagreement warnings at WARN = %d, want 1 (onset-latched per rebuild); log output:\n%s", got, strings.Join(rec.Messages(), "\n"))
	}
	if got := rec.CountLevel(slog.LevelDebug, msg); got != 1 {
		t.Errorf("disagreement lines at Debug = %d, want 1 (nyaa:2, past the latch)", got)
	}
	for key, want := range map[string]string{"key": "nyaa:1", "title_pack": "false", "files_pack": "true", "corrected": "false"} {
		if got, ok := rec.AttrValue(msg, capture.AttrName(key)); !ok || got != want {
			t.Errorf("warning attr %s = %q (found=%v), want %q", key, got, ok, want)
		}
	}
	// The raw harvested title must not reach the log, in the message or in any
	// attribute value.
	for _, r := range rec.Records() {
		if strings.Contains(r.Message, "1080p") {
			t.Errorf("log message carries raw title text: %q", r.Message)
		}
		r.Attrs(func(a slog.Attr) bool {
			if strings.Contains(a.Value.String(), "1080p") {
				t.Errorf("log attr %s carries raw title text: %q", a.Key, a.Value.String())
			}
			return true
		})
	}
	// The served title is untouched by the audit: every harvested title wins.
	for i := range items {
		if want := titles[items[i].Key]; items[i].Title != want {
			t.Errorf("item %s title = %q, want the harvested title %q", items[i].Key, items[i].Title, want)
		}
	}
}

// TestApplyTitlesAgreesWithRecordedEpisodeRangeTitles pins two recorded Nyaa
// releases whose titles name an episode range over a file list holding exactly
// that range: nyaa 2076059 ("S00E01-E02", two SeaDex files, an entry on its
// mapped specials run 1-2) and nyaa 1809834 ("- 01 ~ 12", twelve SeaDex
// files, an absolute range Sonarr's tilde batch regex reads). Neither is a
// season-pack disagreement, so nothing is logged. The second is served
// verbatim; the first's OVA words keep its reading from being plain, so it
// does not read as exactly the agreed run and the item keeps its own title.
func TestApplyTitlesAgreesWithRecordedEpisodeRangeTitles(t *testing.T) {
	log, rec := capture.New()
	w := newLoggedTestWriter(filepath.Join(t.TempDir(), "feed.json"), log)
	entry := &seadex.Entry{AniListID: 109492}
	gekitotsu := make([]seadex.File, 0, 12)
	for i, f := range []struct {
		crc    string
		length int64
	}{
		{"28F7D1D4", 1540521039},
		{"727D440C", 1541657195},
		{"246BD4E4", 1540595434},
		{"74F580C3", 1539746515},
		{"1400A13A", 1538982781},
		{"E16226C4", 1541120183},
		{"CFE8AED2", 1544224029},
		{"92708953", 1539411627},
		{"EBA0A2E8", 1540760034},
		{"1053C28A", 1543852691},
		{"27ECD4B7", 1539548458},
		{"542993B5", 1543718366},
	} {
		gekitotsu = append(gekitotsu, seadex.File{
			Name:   fmt.Sprintf("[Erai-raws] Ginga Eiyuu Densetsu - Gekitotsu - %02d [1080p][%s].mkv", i+1, f.crc),
			Length: f.length,
		})
	}
	cur := map[string][]curatedRef{
		"nyaa:2076059": {{entry: entry, torrent: &seadex.Torrent{Files: []seadex.File{
			{Name: "[Moxie] Bokutachi wa Benkyou ga Dekinai - S00E01 (BD Remux 1080p FLAC 2.0) [77D1ECA1].mkv", Length: 7122982285},
			{Name: "[Moxie] Bokutachi wa Benkyou ga Dekinai - S00E02 (BD Remux 1080p FLAC 2.0) [CDC20BFC].mkv", Length: 7106109565},
		}}}},
		"nyaa:1809834": {{entry: &seadex.Entry{AniListID: 1}, torrent: &seadex.Torrent{Files: gekitotsu}}},
	}
	titles := map[string]string{
		"nyaa:2076059": "[Moxie] We Never Learn: BOKUBEN S00E01-E02 (BD Remux 1080p x264 8-bit FLAC) | We Never Learn OVAs | Bokutachi wa Benkyou ga Dekinai OVAs",
		"nyaa:1809834": "[Erai-raws] Ginga Eiyuu Densetsu - Die Neue These - Gekitotsu - 01 ~ 12 [1080p][BATCH][Multiple Subtitle] [ENG][POR-BR][SPA-LA]",
	}
	want := maps.Clone(titles)
	want["nyaa:2076059"] = "Synth 1"
	if r := testCheck(t).read(titles["nyaa:2076059"]); r.outcome != titleOK || !r.placesSeasonZero() || r.readsPlainly(wanted{kind: wantEpisodes, first: 1, last: 2}) {
		t.Fatalf("fixture: %q reads %+v, want S00 read, not plainly as E01-E02", titles["nyaa:2076059"], r)
	}
	items := []journalItem{{Title: "Synth 1", Key: "nyaa:2076059"}, {Title: "Synth 2", Key: "nyaa:1809834"}}
	infoFor := func(alID int) EntryInfo {
		if alID == entry.AniListID {
			return offeredSpecial(true, 2, 1, 2)
		}
		return routedInfo(alID)
	}
	applyTitles(items, titles, titleAudit{census: censusOver(cur, infoFor), check: testCheck(t), report: w.packDisagreementReporter()})

	for i := range items {
		if got := items[i].Title; got != want[items[i].Key] {
			t.Errorf("item %s title = %q, want %q", items[i].Key, got, want[items[i].Key])
		}
	}
	if rec.Contains("disagree about a season pack") {
		t.Errorf("an episode-range title over its own range was reported; log output:\n%s", strings.Join(rec.Messages(), "\n"))
	}
}

// TestPackDisagreementWarnsOncePerKey pins the cadence across rebuilds: an
// uncorrected disagreement WARNs the first time its key is seen in this process
// and logs at Debug on every later rebuild, while a key not yet reported still
// WARNs. A key that leaves the journal is forgotten, so its return WARNs again.
func TestPackDisagreementWarnsOncePerKey(t *testing.T) {
	const msg = "indexer feed title and file list disagree about a season pack"
	log, rec := capture.New()
	w := newLoggedTestWriter(filepath.Join(t.TempDir(), "feed.json"), log)
	census := map[string]packCensus{
		"nyaa:1": factsCensus(fileFacts{Grade: packEvidencePack}),
		"nyaa:2": factsCensus(fileFacts{Grade: packEvidencePack}),
	}
	rebuild := func(keys ...string) {
		items := make([]journalItem, 0, len(keys))
		titles := map[string]string{}
		for _, k := range keys {
			items = append(items, journalItem{Title: "Synth", Key: k})
			titles[k] = "Show - S01E01 [1080p]"
		}
		applyTitles(items, titles, titleAudit{census: census, check: testCheck(t), report: w.packDisagreementReporter()})
	}

	rebuild("nyaa:1")
	rebuild("nyaa:1")
	if got := rec.CountLevel(slog.LevelWarn, msg); got != 1 {
		t.Errorf("WARN after two rebuilds of one key = %d, want 1", got)
	}
	if got := rec.CountLevel(slog.LevelDebug, msg); got != 1 {
		t.Errorf("Debug after two rebuilds of one key = %d, want 1 (the repeat)", got)
	}

	rebuild("nyaa:1", "nyaa:2")
	if got := rec.AttrValuesExact(msg, "key"); !slices.Equal(got, []string{"nyaa:1", "nyaa:1", "nyaa:1", "nyaa:2"}) {
		t.Errorf("reported keys = %q, want nyaa:1 three times then nyaa:2", got)
	}
	if got := rec.CountLevel(slog.LevelWarn, msg); got != 2 {
		t.Errorf("WARN after a new key = %d, want 2 (the new key warns)", got)
	}

	w.retainPackWarned([]journalItem{{Key: "nyaa:2"}})
	rebuild("nyaa:1")
	if got := rec.CountLevel(slog.LevelWarn, msg); got != 3 {
		t.Errorf("WARN after nyaa:1 left the journal and came back = %d, want 3", got)
	}

	// One WARN per rebuild: a second new key in the same rebuild logs at Debug
	// and is not marked reported, so it WARNs on the next rebuild.
	census["nyaa:3"] = factsCensus(fileFacts{Grade: packEvidencePack})
	census["nyaa:4"] = factsCensus(fileFacts{Grade: packEvidencePack})
	rebuild("nyaa:3", "nyaa:4")
	rebuild("nyaa:4")
	warned := []string{}
	for _, r := range rec.Records() {
		if r.Message != msg || r.Level != slog.LevelWarn {
			continue
		}
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "key" {
				warned = append(warned, a.Value.String())
			}
			return true
		})
	}
	if want := []string{"nyaa:1", "nyaa:2", "nyaa:1", "nyaa:3", "nyaa:4"}; !slices.Equal(warned, want) {
		t.Errorf("WARNed keys = %q, want %q", warned, want)
	}
}

// TestRebuildForgetsWarnedPackKeysOnlyOnceCommitted pins when a rebuild prunes
// the WARNed pack-disagreement keys: a rebuild whose snapshot is refused leaves
// the previous journal served, so a key it would have dropped stays reported;
// a committed rebuild without the key forgets it, so its return WARNs again.
// The failing write is a root-safe ENOTDIR (the target's parent is a file).
func TestRebuildForgetsWarnedPackKeysOnlyOnceCommitted(t *testing.T) {
	const msg = "indexer feed title and file list disagree about a season pack"
	const key = "nyaa:42"
	dir := t.TempDir()
	parent := filepath.Join(dir, "state")
	if err := os.WriteFile(parent, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	log, rec := capture.New()
	w := newLoggedTestWriter(filepath.Join(parent, "feed.json"), log)
	report := func() { w.packDisagreementReporter()(key, false, true, false) }

	report()
	if got := rec.CountLevel(slog.LevelWarn, msg); got != 1 {
		t.Fatalf("WARN for a new key = %d, want 1", got)
	}

	if err := w.Rebuild(t.Context(), nil, routedFeed, FullPass); err == nil {
		t.Fatal("Rebuild under a file parent returned nil, want the write error")
	}
	report()
	if got := rec.CountLevel(slog.LevelWarn, msg); got != 1 {
		t.Errorf("WARN after a refused rebuild without the key = %d, want 1 (the served journal still holds it)", got)
	}

	if err := os.Remove(parent); err != nil {
		t.Fatalf("remove blocker: %v", err)
	}
	if err := os.Mkdir(parent, 0o750); err != nil {
		t.Fatalf("mkdir state dir: %v", err)
	}
	if err := w.Rebuild(t.Context(), nil, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	report()
	if got := rec.CountLevel(slog.LevelWarn, msg); got != 2 {
		t.Errorf("WARN after a committed rebuild without the key = %d, want 2 (the key returned)", got)
	}
}

// TestApplyTitlesAuditSilentWithoutCensus pins the audit's two no-op guards: a
// key with no census entry (a carried item whose torrent left the catalogue)
// keeps the title it carries and is not judged, and a title that says nothing
// about packs is silent, so the diagnostic reports only genuine contradictions.
func TestApplyTitlesAuditSilentWithoutCensus(t *testing.T) {
	log, rec := capture.New()
	w := newLoggedTestWriter(filepath.Join(t.TempDir(), "feed.json"), log)
	items := []journalItem{
		{Title: "Show S01E01", Key: "nyaa:1"},
		{Title: "Other S01E01", Key: "nyaa:2"},
	}
	titles := map[string]string{"nyaa:1": "Show - S01", "nyaa:2": "some unparseable name"}
	applyTitles(items, titles, titleAudit{
		// nyaa:1 absent, nyaa:2's title says nothing about packs.
		census: map[string]packCensus{"nyaa:2": factsCensus(fileFacts{Grade: packEvidencePack})},
		check:  testCheck(t),
		report: w.packDisagreementReporter(),
	})
	if rec.Contains("disagree about a season pack") {
		t.Errorf("diagnostic fired without a comparable verdict pair; log output:\n%s", strings.Join(rec.Messages(), "\n"))
	}
	if got, want := items[0].Title, "Show S01E01"; got != want {
		t.Errorf("unjudged item title = %q, want the title it carries %q", got, want)
	}
	if got, want := items[1].Title, titles["nyaa:2"]; got != want {
		t.Errorf("judged item title = %q, want the harvested title %q", got, want)
	}
}

// TestCensusOfFoldsHolders pins the per-item census the audit compares
// against: it reads the three-valued file evidence of each holder, carries
// the facts the holders agree on (the grade, the single episode a correction
// is built from, the payload revision) and the holders' resolved seasons, and
// marks a disagreement among holders whose files name an episode (the grade,
// the revision, or the episodes with their seasons) as disputed, with the
// strongest grade whatever their order, so no edit can rest on one holder's
// word against another's.
func TestCensusOfFoldsHolders(t *testing.T) {
	packFiles := []seadex.File{
		{Name: "Show S01E01 [1080p].mkv", Length: 1 << 30},
		{Name: "Show S01E02 [1080p].mkv", Length: 1 << 30},
	}
	singleFiles := []seadex.File{{Name: "Show S01E07 [1080p].mkv", Length: 1 << 30}}
	v2PackFiles := []seadex.File{
		{Name: "Show S01E01v2 [1080p].mkv", Length: 1 << 30},
		{Name: "Show S01E02v2 [1080p].mkv", Length: 1 << 30},
	}
	entry, resolved := &seadex.Entry{AniListID: 7}, &seadex.Entry{AniListID: 8}
	cur := map[string][]curatedRef{
		"nyaa:1": {{entry: entry, torrent: &seadex.Torrent{Files: packFiles}}},
		"nyaa:2": {{entry: entry, torrent: &seadex.Torrent{Files: singleFiles}}},
		"nyaa:3": {
			{entry: entry, torrent: &seadex.Torrent{Files: singleFiles}},
			{entry: entry, torrent: &seadex.Torrent{Files: packFiles}},
		},
		"nyaa:4": {{entry: entry, torrent: &seadex.Torrent{}}},
		"nyaa:5": {{entry: entry, torrent: &seadex.Torrent{Files: v2PackFiles}}},
		"nyaa:6": {
			{entry: entry, torrent: &seadex.Torrent{Files: packFiles}},
			{entry: entry, torrent: &seadex.Torrent{Files: v2PackFiles}},
		},
		"nyaa:7": {
			{entry: entry, torrent: &seadex.Torrent{Files: singleFiles}},
			{entry: resolved, torrent: &seadex.Torrent{Files: singleFiles}},
		},
		// Two records of one key naming two payloads.
		"nyaa:8": {
			{entry: entry, torrent: &seadex.Torrent{Files: singleFiles, InfoHash: strings.Repeat("a", 40)}},
			{entry: entry, torrent: &seadex.Torrent{Files: singleFiles, InfoHash: strings.Repeat("b", 40)}},
		},
		// nyaa:3 in the other order: the grade does not follow the order.
		"nyaa:9": {
			{entry: entry, torrent: &seadex.Torrent{Files: packFiles}},
			{entry: entry, torrent: &seadex.Torrent{Files: singleFiles}},
		},
		// One episode number in two seasons.
		"nyaa:10": {
			{entry: entry, torrent: &seadex.Torrent{Files: []seadex.File{{Name: "Show S02E05v2.mkv", Length: 1 << 30}}}},
			{entry: entry, torrent: &seadex.Torrent{Files: []seadex.File{{Name: "Show S03E05v2.mkv", Length: 1 << 30}}}},
		},
		// One pack listed as three files and as a two-episode file and one:
		// the same coverage.
		"nyaa:12": {
			{entry: entry, torrent: &seadex.Torrent{Files: episodeFiles("Show S01E%02d [1080p].mkv", 3)}},
			{entry: entry, torrent: &seadex.Torrent{Files: []seadex.File{
				{Name: "Show S01E01-E02 [1080p].mkv", Length: 1 << 30}, {Name: "Show S01E03 [1080p].mkv", Length: 1 << 30},
			}}},
		},
		// A gap is kept: E01 and E03 are not E01 to E03.
		"nyaa:13": {
			{entry: entry, torrent: &seadex.Torrent{Files: []seadex.File{
				{Name: "Show S01E01 [1080p].mkv", Length: 1 << 30}, {Name: "Show S01E03 [1080p].mkv", Length: 1 << 30},
			}}},
			{entry: entry, torrent: &seadex.Torrent{Files: []seadex.File{
				{Name: "Show S01E01-E02 [1080p].mkv", Length: 1 << 30}, {Name: "Show S01E03 [1080p].mkv", Length: 1 << 30},
			}}},
		},
		// Two v2 packs over different episodes.
		"nyaa:11": {
			{entry: entry, torrent: &seadex.Torrent{Files: v2PackFiles}},
			{entry: entry, torrent: &seadex.Torrent{Files: []seadex.File{
				{Name: "Show S01E03v2 [1080p].mkv", Length: 1 << 30}, {Name: "Show S01E04v2 [1080p].mkv", Length: 1 << 30},
			}}},
		},
	}
	original := release.Revision{Version: 1, Marker: release.RevisionNone}
	v2 := release.Revision{Version: 2, Marker: release.RevisionVersion}
	info := func(alID int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID, Season: 2, SeasonKnown: alID == 8} }
	got := censusOver(cur, info)
	single7 := fileFacts{Grade: packEvidenceSingle, Span: payload.EpisodeSpan{Season: 1, First: 7, Last: 7}, Revision: original}
	pack := fileFacts{Grade: packEvidencePack, Season: 1, OwnedSeason: 1, Named: true, OwnedNamed: true, Revision: original}
	want := map[string]struct {
		files    fileFacts
		disputed bool
	}{
		"nyaa:1":  {files: pack},
		"nyaa:2":  {files: single7},
		"nyaa:3":  {files: single7, disputed: true},
		"nyaa:4":  {},
		"nyaa:5":  {files: fileFacts{Grade: packEvidencePack, Season: 1, OwnedSeason: 1, Named: true, OwnedNamed: true, Revision: v2}},
		"nyaa:6":  {files: pack, disputed: true},
		"nyaa:7":  {files: single7},
		"nyaa:8":  {files: single7},
		"nyaa:9":  {files: pack, disputed: true},
		"nyaa:10": {files: fileFacts{Grade: packEvidenceSingle, Span: payload.EpisodeSpan{Season: 2, First: 5, Last: 5}, Revision: v2}, disputed: true},
		"nyaa:11": {files: fileFacts{Grade: packEvidencePack, Season: 1, OwnedSeason: 1, Named: true, OwnedNamed: true, Revision: v2}, disputed: true},
		"nyaa:12": {files: pack},
		"nyaa:13": {files: pack, disputed: true},
	}
	for key, want := range want {
		g := got[key]
		// An absolute reading states no season, so only the file facts can
		// veto its basis; two payloads veto every edit apart (twoPayloads).
		b := g.basis(&lineRead{kind: placeAbsolute})
		files := b.Files
		files.Coverage = ""
		if files != want.files || g.vetoes(&b) != want.disputed {
			t.Errorf("census[%s]: basis files %+v, vetoed %v; want %+v, %v", key, files, g.vetoes(&b), want.files, want.disputed)
		}
	}
	for key, g := range got {
		if g.twoPayloads() != (key == "nyaa:8") {
			t.Errorf("census[%s] names two payloads %v, want it only for nyaa:8", key, g.twoPayloads())
		}
	}
	for _, key := range []string{"nyaa:3", "nyaa:9"} {
		if g := got[key]; !g.saw(packEvidenceSingle) || !g.saw(packEvidencePack) {
			t.Errorf("census[%s] saw a single %v and a pack %v, want both whatever the holder order", key, g.saw(packEvidenceSingle), g.saw(packEvidencePack))
		}
	}
	// nyaa:7's resolved holder knows season 2: a title of season 2 stands, one
	// of season 1 is vetoed.
	seven := got["nyaa:7"]
	for season, vetoed := range map[int]bool{2: false, 1: true} {
		b := seven.basis(&lineRead{kind: placeSeason, season: season})
		if seven.vetoes(&b) != vetoed {
			t.Errorf("census[nyaa:7] under a season %d title: vetoed %v, want %v", season, !vetoed, vetoed)
		}
	}
	if len(got) != len(cur) {
		t.Errorf("censusOver returned %d keys, want %d (one per journal key)", len(got), len(cur))
	}
}

// TestApplyTitlesCorrectsProvablyWrongSeasonClaim pins the one intervention the
// audit makes on a served title: a harvested title claiming a whole SEASON over a
// file list that positively proves ONE episode has its season token rewritten into
// the season+episode form the census names. Sonarr parses FullSeason from such a
// title, ranks it above loose episodes and then treats the season as covered, so
// the operator silently ends up missing that season's real episodes. The rewrite is
// surgical: the tracker's own group, resolution and codec bytes SURVIVE, where
// falling back to the synthesized title would throw exactly those away.
func TestApplyTitlesCorrectsProvablyWrongSeasonClaim(t *testing.T) {
	log, rec := capture.New()
	w := newLoggedTestWriter(filepath.Join(t.TempDir(), "feed.json"), log)
	entry := &seadex.Entry{AniListID: 7}
	cur := map[string][]curatedRef{
		"nyaa:1": {{entry: entry, torrent: &seadex.Torrent{
			Files: []seadex.File{{Name: "Show S01E07.mkv", Length: 1 << 30}},
		}}},
		"nyaa:2": {{entry: entry, torrent: &seadex.Torrent{
			Files: []seadex.File{{Name: "Show - 07.mkv", Length: 1 << 30}},
		}}},
	}
	items := []journalItem{
		{Title: "Synth 1", Key: "nyaa:1"},
		{Title: "Synth 2", Key: "nyaa:2"},
	}
	titles := map[string]string{
		"nyaa:1": "Show - S01 [1080p][x265]-GRP",
		"nyaa:2": "Show Season 2",
	}
	applyTitles(items, titles, titleAudit{census: censusOver(cur, routedInfo), check: testCheck(t), report: w.packDisagreementReporter()})

	if got, want := items[0].Title, "Show - S01E07 [1080p][x265]-GRP"; got != want {
		t.Errorf("served title = %q, want the season token corrected in place %q", got, want)
	}
	// Named explicitly: these are the bytes a whole-title replacement would lose.
	for _, frag := range []string{"[1080p]", "[x265]", "-GRP"} {
		if !strings.Contains(items[0].Title, frag) {
			t.Errorf("corrected title %q lost the tracker's own %q text", items[0].Title, frag)
		}
	}
	// The absolute "- NN" census marker renders against the title's own season.
	if got, want := items[1].Title, "Show S02E07"; got != want {
		t.Errorf("served title = %q, want the absolute census marker as %q", got, want)
	}

	// A corrected title needs nothing from the operator: Info, once per rebuild.
	const msg = "indexer feed title and file list disagree about a season pack"
	if got := rec.CountLevel(slog.LevelInfo, msg); got != 1 {
		t.Errorf("corrected disagreements at Info = %d, want 1 (onset-latched per rebuild); log output:\n%s", got, strings.Join(rec.Messages(), "\n"))
	}
	if got := rec.CountLevel(slog.LevelWarn, msg); got != 0 {
		t.Errorf("corrected disagreements at WARN = %d, want 0", got)
	}
	for key, want := range map[string]string{"key": "nyaa:1", "title_pack": "true", "files_pack": "false", "corrected": "true"} {
		if got, ok := rec.AttrValue(msg, capture.AttrName(key)); !ok || got != want {
			t.Errorf("warning attr %s = %q (found=%v), want %q", key, got, ok, want)
		}
	}
}

// TestTitleAuditLeavesATitleTheReaderRefuses: over a census whose files name
// one episode, a whole-season claim past episode.MaxNameLen is refused with
// no read, and this claim at exactly that length costs a read, which a done
// context cuts: neither is judged or reported, so the item keeps its own
// title. A short claim with time to read is corrected and reported.
func TestTitleAuditLeavesATitleTheReaderRefuses(t *testing.T) {
	const tail = " - S01"
	show := strings.Repeat("The Long Show ", 40)
	census := map[string]packCensus{"nyaa:42": factsCensus(fileFacts{Grade: packEvidenceSingle, Span: payload.EpisodeSpan{Season: 1, First: 5, Last: 5}})}
	done, cancel := context.WithCancel(t.Context())
	cancel()
	for n, fits := range map[int]bool{episode.MaxNameLen: true, episode.MaxNameLen + 1: false} {
		raw := show[:n-len(tail)] + tail
		var calls int
		audit := titleAudit{census: census, check: newTitleCheck(done, testReads), report: func(string, bool, bool, bool) { calls++ }}
		reads := 0
		if fits {
			reads = 1
		}
		served, judged := audit.served("nyaa:42", raw)
		if c := audit.check; served != "" || judged || c.reads != reads || c.skipped != 0 || c.interrupted != reads || calls != 0 {
			t.Errorf("a %d-byte claim under a done context: served %q (judged %v) after %d reads, %d skipped, %d cut, %d reports; want it unjudged after %d reads, none skipped, %d cut, no report",
				n, served, judged, c.reads, c.skipped, c.interrupted, calls, reads, reads)
		}
	}
	var calls int
	audit := titleAudit{census: census, check: testCheck(t), report: func(string, bool, bool, bool) { calls++ }}
	if served, judged := audit.served("nyaa:42", "Show - S01"); served != "Show - S01E05" || !judged || calls != 1 {
		t.Errorf("served(Show - S01) = %q (judged %v), %d reports; want Show - S01E05, judged, and one report", served, judged, calls)
	}
}

// TestApplyTitlesLeavesUnknownCensusEvidenceAlone pins why the census is
// three-valued: zero recognized episode tokens - an absent file list, or naming
// outside the recognized forms - proves NOTHING, so a season-claiming title over
// it is neither a disagreement nor a correction. It is served verbatim and
// silently, exactly as before the correction existed. Reading absence as
// single-episode evidence is the false correction a two-valued census would have
// introduced.
func TestApplyTitlesLeavesUnknownCensusEvidenceAlone(t *testing.T) {
	log, rec := capture.New()
	w := newLoggedTestWriter(filepath.Join(t.TempDir(), "feed.json"), log)
	entry := &seadex.Entry{AniListID: 7}
	cur := map[string][]curatedRef{
		"nyaa:1": {{entry: entry, torrent: &seadex.Torrent{}}},
		"nyaa:2": {{entry: entry, torrent: &seadex.Torrent{
			Files: []seadex.File{{Name: "01.mkv", Length: 1 << 30}},
		}}},
	}
	items := []journalItem{
		{Title: "Synth 1", Key: "nyaa:1"},
		{Title: "Synth 2", Key: "nyaa:2"},
	}
	titles := map[string]string{"nyaa:1": "Show - S01", "nyaa:2": "Show - S01"}
	applyTitles(items, titles, titleAudit{census: censusOver(cur, routedInfo), check: testCheck(t), report: w.packDisagreementReporter()})

	for i := range items {
		if want := titles[items[i].Key]; items[i].Title != want {
			t.Errorf("item %s title = %q, want the harvested title untouched %q", items[i].Key, items[i].Title, want)
		}
	}
	if rec.Contains("disagree about a season pack") {
		t.Errorf("absent episode evidence reported as a disagreement; log output:\n%s", strings.Join(rec.Messages(), "\n"))
	}
}

// TestApplyTitlesServesSeparatedEpisodeFormsVerbatim pins the titles that name
// a season and an episode apart (S01.E02, S01 - E02, S01.Ep.02,
// Season.1.Episode.2): Sonarr reads each as that one episode, so over a file
// list proving the episode they are served verbatim and nothing is reported.
// Sonarr's grouped rule reads "[Grp] Show S01 - E02" as the whole season, but
// other rules on both lines read its E02 too, so it has no plain reading: it
// is reported, uncorrected, and not taken, since Sonarr may take the one
// episode as the season; the item keeps its own title.
func TestApplyTitlesServesSeparatedEpisodeFormsVerbatim(t *testing.T) {
	log, rec := capture.New()
	w := newLoggedTestWriter(filepath.Join(t.TempDir(), "feed.json"), log)
	want := map[string]string{
		"nyaa:1": "Show.S01.E02.1080p.WEB-DL-GRP",
		"nyaa:2": "Show - S01 - E02 [1080p]",
		"nyaa:3": "Show S01.Ep.02 [1080p]",
		"nyaa:4": "Show.Season.1.Episode.2.1080p",
		"nyaa:5": "Synth",
	}
	titles := map[string]string{
		"nyaa:1": "Show.S01.E02.1080p.WEB-DL-GRP",
		"nyaa:2": "Show - S01 - E02 [1080p]",
		"nyaa:3": "Show S01.Ep.02 [1080p]",
		"nyaa:4": "Show.Season.1.Episode.2.1080p",
		"nyaa:5": "[Grp] Show S01 - E02 [1080p]",
	}
	items := make([]journalItem, 0, len(titles))
	census := make(map[string]packCensus, len(titles))
	for key := range titles {
		items = append(items, journalItem{Title: "Synth", Key: key})
		census[key] = factsCensus(fileFacts{Grade: packEvidenceSingle, Span: payload.EpisodeSpan{Season: 1, First: 2, Last: 2}})
	}
	applyTitles(items, titles, titleAudit{census: census, check: testCheck(t), report: w.packDisagreementReporter()})
	for i := range items {
		if got := items[i].Title; got != want[items[i].Key] {
			t.Errorf("served title for %s = %q, want %q", items[i].Key, got, want[items[i].Key])
		}
	}
	const msg = "indexer feed title and file list disagree about a season pack"
	if got := rec.AttrValuesExact(msg, "key"); !slices.Equal(got, []string{"nyaa:5"}) {
		t.Errorf("reported keys = %q, want only nyaa:5; log output:\n%s", got, strings.Join(rec.Messages(), "\n"))
	}
	if got, ok := rec.AttrValue(msg, capture.AttrName("corrected")); !ok || got != "false" {
		t.Errorf("corrected = %q (found=%v), want false", got, ok)
	}
}

// TestCorrectedUpstreamRecordJournalsAsNew is the central behavioural claim of the
// publication log: the ledger write sits on the journal ADMISSION, not on the
// novelty TEST. Recording every keyed torrent the pass merely LOOKED AT burns a
// release's novelty permanently (the log is never pruned) whenever SeaDex publishes
// a record with an empty file list, so a curator adding the file list an hour later
// could never get it onto RSS. Search still found it, which is why the loss was
// silent. Recording on publication instead makes the second pass admit it.
func TestCorrectedUpstreamRecordJournalsAsNew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)

	// Pass 1: the record has a parseable tracker key but no files and no release
	// group, so no title synthesizes and nothing is journaled.
	defective := []seadex.Entry{{
		AniListID: 7,
		Torrents:  []seadex.Torrent{{Tracker: "Nyaa", URL: "https://nyaa.si/view/7", IsBest: true}},
	}}
	w := newTestWriter(path, "", false)
	if err := w.Rebuild(t.Context(), defective, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild (defective record): %v", err)
	}
	snap := readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 0 {
		t.Fatalf("nyaa feed = %+v, want empty: a title-less item cannot be journaled", snap.NyaaFeed)
	}
	if snap.Published["nyaa:7"] {
		t.Fatalf("publication log recorded nyaa:7 though nothing was served: %v", snap.Published)
	}

	// Pass 2: the curator adds the file list. This is a legitimate later
	// republish and must journal as new.
	corrected := []seadex.Entry{nyaaEntry(7, 7, true, "Show - S01E01 (1080p) [G].mkv")}
	if err := newTestWriter(path, "", false).Rebuild(t.Context(), corrected, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild (corrected record): %v", err)
	}
	snap = readSnapshotFile(t, path)
	if len(snap.NyaaFeed) != 1 {
		t.Errorf("nyaa feed = %+v, want the corrected record journaled as new", snap.NyaaFeed)
	}
	if !snap.Published["nyaa:7"] {
		t.Errorf("publication log missing nyaa:7 after it was actually served: %v", snap.Published)
	}
}

// TestPublishedReleaseIsNeverReadmitted is the other half of the same rule, and
// the property that must survive the change: recording on publication must not
// weaken the guard against a catalogue RE-BROADCAST. A release that was served
// once stays recorded forever - you cannot un-serve something - so a later pass
// carries it rather than journaling it again.
func TestPublishedReleaseIsNeverReadmitted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	entries := []seadex.Entry{nyaaEntry(7, 7, true, "Show - S01E01 (1080p) [G].mkv")}

	for pass := 1; pass <= 3; pass++ {
		if err := newTestWriter(path, "", false).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
			t.Fatalf("Rebuild (pass %d): %v", pass, err)
		}
		snap := readSnapshotFile(t, path)
		if len(snap.NyaaFeed) != 1 {
			t.Fatalf("pass %d: nyaa feed = %d items, want exactly 1 (journaled once, carried thereafter): %v",
				pass, len(snap.NyaaFeed), feedKeys(snap.NyaaFeed))
		}
	}
}

// TestCensusIgnoresHoldersWithoutAnEpisode pins how the census reads the
// single episode a title correction writes across an item's holders: a holder
// whose file list names no episode abstains, whichever side of the one that
// names it, and two holders naming different episodes are a dispute,
// whatever their order. Holders of one key are the same torrent
// attached to several SeaDex entries with different Files, so an episode-less
// sibling is reachable.
func TestCensusIgnoresHoldersWithoutAnEpisode(t *testing.T) {
	single := func(name string) *seadex.Torrent {
		return &seadex.Torrent{Files: []seadex.File{{Name: name, Length: 1 << 30}}}
	}
	entry := &seadex.Entry{AniListID: 7}
	cur := map[string][]curatedRef{
		// A marker-less sibling either side of the one that names the episode,
		// and two markers to close the ordering leg.
		"nyaa:5": {
			{entry: entry, torrent: single("Show S01E07 [1080p].mkv")},
			{entry: entry, torrent: &seadex.Torrent{}},
		},
		"nyaa:6": {
			{entry: entry, torrent: &seadex.Torrent{}},
			{entry: entry, torrent: single("Show S01E07 [1080p].mkv")},
		},
		"nyaa:7": {
			{entry: entry, torrent: single("Show S01E09 [1080p].mkv")},
			{entry: entry, torrent: single("Show S01E07 [1080p].mkv")},
		},
		"nyaa:8": {
			{entry: entry, torrent: single("Show S01E07 [1080p].mkv")},
			{entry: entry, torrent: single("Show S01E09 [1080p].mkv")},
		},
	}
	got := censusOver(cur, routedInfo)
	for _, key := range []string{"nyaa:5", "nyaa:6"} {
		g := got[key]
		if b := g.basis(&lineRead{kind: placeSeason, season: 1}); b.Files.Grade != packEvidenceSingle || b.Files.Span != (payload.EpisodeSpan{Season: 1, First: 7, Last: 7}) || g.vetoes(&b) {
			t.Errorf("census[%s] basis %+v, vetoed %v; want the single episode 7, unvetoed (an episode-less holder abstains)", key, b.Files, g.vetoes(&b))
		}
	}
	for _, key := range []string{"nyaa:7", "nyaa:8"} {
		g := got[key]
		if b := g.basis(&lineRead{kind: placeSeason, season: 1}); !g.vetoes(&b) {
			t.Errorf("census[%s] = %+v, want the edit vetoed (two holders name different episodes)", key, g)
		}
	}
}

// TestRebuildCountsNewlyJournaledItems pins journal_new, the counter the pass
// line leads with: it is how an operator tells a rebuild that admitted curation
// from one that admitted none, and it is the number every other journal counter
// is read against. Two entries journal two items, so a count that does not track
// what was actually added shows up here rather than being inferred from the feed
// length on the same line.
func TestRebuildCountsNewlyJournaledItems(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	log, rec := capture.New()
	entries := []seadex.Entry{
		nyaaEntry(7, 42, true, "Show - S01E01 (1080p) [G].mkv"),
		nyaaEntry(8, 43, true, "Other - S01E01 (1080p) [G].mkv"),
	}
	if err := newLoggedTestWriter(path, log).Rebuild(t.Context(), entries, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if snap := readSnapshotFile(t, path); len(snap.NyaaFeed) != 2 {
		t.Fatalf("nyaa feed = %+v, want the two new items journaled", snap.NyaaFeed)
	}
	if got, ok := rec.AttrValue("indexer feed snapshot written", "journal_new"); !ok || got != "2" {
		t.Errorf("journal_new = %q (found=%v), want 2; log:\n%s", got, ok, strings.Join(rec.Messages(), "\n"))
	}
}

// TestRebuildPrunesAndCountsAnAgedCarriedItem pins journal_pruned. Expiry is the
// journal's only bound, so this counter is what tells an operator the window is
// turning over at all: a feed that stopped pruning grows until the snapshot hits
// its byte cap and every later rebuild is refused, and until then the only signal
// is this number staying at zero while items keep arriving.
func TestRebuildPrunesAndCountsAnAgedCarriedItem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	aged := time.Now().UTC().Add(-feedJournalMaxAge - time.Hour).Truncate(time.Second)
	writeSnapshotFile(t, path, &snapshot{
		Owners:    owns(),
		Published: map[string]bool{"nyaa:42": true},
		NyaaFeed: []journalItem{
			{Title: "Aged Show - S01 (1080p) [G]", GUID: "https://nyaa.si/view/42", PubDate: aged, Key: "nyaa:42", AniListID: 7, FirstSeen: aged},
		},
	})
	log, rec := capture.New()
	if err := newLoggedTestWriter(path, log).Rebuild(t.Context(), nil, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if snap := readSnapshotFile(t, path); len(snap.NyaaFeed) != 0 {
		t.Errorf("nyaa feed = %+v, want the aged item pruned", snap.NyaaFeed)
	}
	if got, ok := rec.AttrValue("indexer feed snapshot written", "journal_pruned"); !ok || got != "1" {
		t.Errorf("journal_pruned = %q (found=%v), want 1; log:\n%s", got, ok, strings.Join(rec.Messages(), "\n"))
	}
}

// TestRebuildDropsACarriedItemNamingAnotherTrackerScope pins the scope binding a
// carried item's key carries, and its count. A key naming the OTHER tracker
// reaches only a corrupted or hand-edited snapshot, and carrying it would
// re-render it with the wrong tracker's download link and spend a rate-paced
// harvest query against the wrong upstream, so it is dropped on the feed it was
// loaded from - counted, because a silent drop repeating every rebuild for the
// item's whole journal window looks exactly like a feed that simply has no data.
func TestRebuildDropsACarriedItemNamingAnotherTrackerScope(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	first := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	writeSnapshotFile(t, path, &snapshot{
		Owners:    owns(),
		Published: map[string]bool{"ab:99": true},
		NyaaFeed: []journalItem{
			{Title: "Show - S01 (1080p) [G]", GUID: "https://nyaa.si/view/42", PubDate: first, Key: "ab:99", AniListID: 7, FirstSeen: first},
		},
	})
	log, rec := capture.New()
	if err := newLoggedTestWriter(path, log).Rebuild(t.Context(), nil, routedFeed, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if snap := readSnapshotFile(t, path); len(snap.NyaaFeed) != 0 {
		t.Errorf("nyaa feed = %+v, want the wrong-scope item dropped", snap.NyaaFeed)
	}
	if got, ok := rec.AttrValue("indexer feed snapshot written", "journal_dropped"); !ok || got != "1" {
		t.Errorf("journal_dropped = %q (found=%v), want 1; log:\n%s", got, ok, strings.Join(rec.Messages(), "\n"))
	}
}

// TestRebuildStoredRenderUnderNonAiredOrder pins the carry of a stored render
// for a series in a non-aired order: a de-curated non-film item leaves the
// journal, one nothing renders loses the numbers in its title, a de-curated film keeps its title and loses only its Sonarr item,
// and an aired-order series keeps its render. An item with no NonFilm is a
// film unless the entry's current kind is KindSeries (KindUnknown keeps it).
// The series is the one the current EntryInfo or the stored TVDB id names. An
// item SeaDex still lists that no occurrence renders keeps its title, since
// dropping it would lose it for good, and under a non-aired order loses its
// Sonarr item too.
func TestRebuildStoredRenderUnderNonAiredOrder(t *testing.T) {
	const (
		guid      = "https://nyaa.si/view/42"
		twinTitle = "Monogatari S00E04 1080p [G]"
	)
	// No files, no release group and no title: nothing to synthesize from.
	unrenderable := []seadex.Entry{{
		AniListID: 7,
		Torrents:  []seadex.Torrent{{Tracker: "Nyaa", URL: guid, IsBest: true}},
	}}
	for _, tc := range []struct {
		name      string
		entries   []seadex.Entry
		stored    journalItem
		info      EntryInfo
		wantKept  bool
		wantTwin  string
		wantTitle string
		wantCount string
	}{
		{
			name:   "de-curated series item leaves",
			stored: journalItem{Title: "Monogatari S02 1080p [G]", NonFilm: true},
			info:   EntryInfo{Title: "Monogatari", TvdbID: 102261, NonAiredOrder: true},
		},
		{
			name:      "unrenderable series item keeps its title without the numbers",
			entries:   unrenderable,
			stored:    journalItem{Title: "Monogatari S02 1080p [G]", NonFilm: true},
			info:      EntryInfo{TvdbID: 102261, NonAiredOrder: true},
			wantKept:  true,
			wantTitle: "Monogatari 1080p [G]",
			wantCount: "journal_stored_unrenderable",
		},
		{
			name:      "unrenderable item stored without NonFilm whose entry is a series loses the numbers",
			entries:   unrenderable,
			stored:    journalItem{Title: "Monogatari [Season 2] 1080p [G]"},
			info:      EntryInfo{Kind: KindSeries, TvdbID: 102261, NonAiredOrder: true},
			wantKept:  true,
			wantTitle: "Monogatari 1080p [G]",
			wantCount: "journal_stored_unrenderable",
		},
		{
			name:   "item stored without NonFilm whose entry is now a series leaves",
			stored: journalItem{Title: "Monogatari S02 1080p [G]"},
			info:   EntryInfo{Title: "Monogatari", Kind: KindSeries, TvdbID: 102261, NonAiredOrder: true},
		},
		{
			name:      "de-curated film keeps its title and loses its twin",
			stored:    journalItem{Title: "Kizumonogatari 2016 1080p [G]", SonarrTitle: twinTitle, SonarrGUID: guid + "#sonarr"},
			info:      EntryInfo{Title: "Kizumonogatari", Kind: KindMovie, TvdbID: 102261, NonAiredOrder: true},
			wantKept:  true,
			wantCount: "journal_stored_decurated",
		},
		{
			name:      "unrenderable film keeps its title and loses its twin",
			entries:   unrenderable,
			stored:    journalItem{Title: "Kizumonogatari 2016 1080p [G]", SonarrTitle: twinTitle, SonarrGUID: guid + "#sonarr"},
			info:      EntryInfo{Kind: KindMovie, TvdbID: 102261, NonAiredOrder: true},
			wantKept:  true,
			wantCount: "journal_stored_unrenderable",
		},
		{
			name:      "de-curated aired-order item keeps its stored render",
			stored:    journalItem{Title: "Code Geass OVA 1080p [G]", NonFilm: true, TvdbID: 79525, SonarrTitle: twinTitle, SonarrGUID: guid + "#sonarr"},
			info:      EntryInfo{Title: "Code Geass", TvdbID: 79525},
			wantKept:  true,
			wantTwin:  twinTitle,
			wantCount: "journal_stored_decurated",
		},
		// The entry's mapping record is gone or names another series now; the
		// TVDB id the item stores still names the non-aired series.
		{
			name:   "de-curated series item whose record is gone leaves by its stored TVDB id",
			stored: journalItem{Title: "Monogatari S02 1080p [G]", NonFilm: true, TvdbID: 102261},
		},
		{
			name:      "unrenderable series item whose record is gone keeps its title without the numbers",
			entries:   unrenderable,
			stored:    journalItem{Title: "Monogatari S02 1080p [G]", NonFilm: true, TvdbID: 102261},
			wantKept:  true,
			wantTitle: "Monogatari 1080p [G]",
			wantCount: "journal_stored_unrenderable",
		},
		{
			name:   "de-curated series item whose record moved to an aired series leaves by its stored TVDB id",
			stored: journalItem{Title: "Monogatari S02 1080p [G]", NonFilm: true, TvdbID: 102261},
			info:   EntryInfo{Title: "Code Geass", TvdbID: 79525},
		},
		{
			name:      "unrenderable series item whose record moved to an aired series keeps its title without the numbers",
			entries:   unrenderable,
			stored:    journalItem{Title: "Monogatari S02 1080p [G]", NonFilm: true, TvdbID: 102261},
			info:      EntryInfo{TvdbID: 79525},
			wantKept:  true,
			wantTitle: "Monogatari 1080p [G]",
			wantCount: "journal_stored_unrenderable",
		},
		{
			name:      "de-curated film whose record is gone and whose memo types it keeps its title and loses its twin",
			stored:    journalItem{Title: "Kizumonogatari 2016 1080p [G]", TvdbID: 102261, SonarrTitle: twinTitle, SonarrGUID: guid + "#sonarr"},
			info:      EntryInfo{Title: "Kizumonogatari", Kind: KindMovie},
			wantKept:  true,
			wantCount: "journal_stored_decurated",
		},
		{
			name:      "de-curated film whose record is gone with nothing typing it keeps its title and loses its twin",
			stored:    journalItem{Title: "Kizumonogatari 2016 1080p [G]", TvdbID: 102261, SonarrTitle: twinTitle, SonarrGUID: guid + "#sonarr"},
			wantKept:  true,
			wantCount: "journal_stored_decurated",
		},
		{
			name:      "unrenderable film whose record is gone with nothing typing it loses its twin",
			entries:   unrenderable,
			stored:    journalItem{Title: "Kizumonogatari 2016 1080p [G]", TvdbID: 102261, SonarrTitle: twinTitle, SonarrGUID: guid + "#sonarr"},
			wantKept:  true,
			wantCount: "journal_stored_unrenderable",
		},
		{
			name:      "unrenderable film whose record moved loses its twin",
			entries:   unrenderable,
			stored:    journalItem{Title: "Kizumonogatari 2016 1080p [G]", TvdbID: 102261, SonarrTitle: twinTitle, SonarrGUID: guid + "#sonarr"},
			info:      EntryInfo{Kind: KindMovie, TvdbID: 79525},
			wantKept:  true,
			wantCount: "journal_stored_unrenderable",
		},
		{
			name:      "de-curated item stored under an aired series with no current record keeps its stored render",
			stored:    journalItem{Title: "Code Geass S02 1080p [G]", NonFilm: true, TvdbID: 79525, SonarrTitle: twinTitle, SonarrGUID: guid + "#sonarr"},
			wantKept:  true,
			wantTwin:  twinTitle,
			wantCount: "journal_stored_decurated",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "feed.json")
			first := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
			stored := tc.stored
			stored.GUID, stored.PubDate, stored.Key, stored.AniListID, stored.FirstSeen = guid, first, "nyaa:42", 7, first
			stored.TitlePolicy = titlePolicyVersion
			writeSnapshotFile(t, path, &snapshot{
				Owners:    owns(keyed("nyaa:42", true)),
				Published: map[string]bool{"nyaa:42": true},
				NyaaFeed:  []journalItem{stored},
			})
			info := func(alID int) EntryInfo {
				if alID != 7 {
					return EntryInfo{}
				}
				return tc.info
			}
			log, rec := capture.New()
			// The recorded Sonarr 5 answer lists Monogatari (102261) in its Book
			// Order and Code Geass (79525) in aired order.
			orders := FeedInfo{Entry: info, NonAiredOrder: func(tvdbID int) bool { return tvdbID == 102261 }}
			if err := newLoggedTestWriter(path, log).Rebuild(t.Context(), tc.entries, orders, FullPass); err != nil {
				t.Fatalf("Rebuild: %v", err)
			}
			snap := readSnapshotFile(t, path)
			if !tc.wantKept {
				if len(snap.NyaaFeed) != 0 {
					t.Errorf("feed = %+v, want the stored item gone", snap.NyaaFeed)
				}
				if got, ok := rec.AttrValue("indexer feed snapshot written", "journal_dropped"); !ok || got != "1" {
					t.Errorf("journal_dropped = %q (found=%v), want 1", got, ok)
				}
				return
			}
			if len(snap.NyaaFeed) != 1 {
				t.Fatalf("feed = %+v, want the stored item kept", snap.NyaaFeed)
			}
			got := snap.NyaaFeed[0]
			if want := cmp.Or(tc.wantTitle, tc.stored.Title); got.Title != want {
				t.Errorf("Title = %q, want %q", got.Title, want)
			}
			wantGUID := ""
			if tc.wantTwin != "" {
				wantGUID = guid + "#sonarr"
			}
			if got.SonarrTitle != tc.wantTwin || got.SonarrGUID != wantGUID {
				t.Errorf("twin = (%q, %q), want (%q, %q)", got.SonarrTitle, got.SonarrGUID, tc.wantTwin, wantGUID)
			}
			if v, ok := rec.AttrValue("indexer feed snapshot written", capture.AttrName(tc.wantCount)); !ok || v != "1" {
				t.Errorf("%s = %q (found=%v), want 1", tc.wantCount, v, ok)
			}
			if got.GUID != guid || !got.FirstSeen.Equal(first) {
				t.Errorf("GUID %q, FirstSeen %v; want the stored GUID and FirstSeen", got.GUID, got.FirstSeen)
			}
		})
	}
}

// TestAListedReleaseFollowsItsSeriesOrder: a release with no show title is
// served under its file's name, with its number in aired order and without it
// while Sonarr numbers the series in another order, as one item throughout.
func TestAListedReleaseFollowsItsSeriesOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{showTorrent()}}}
	aired := EntryInfo{Kind: KindSeries, Season: 1, SeasonKnown: true, TvdbID: 102261}
	// The producer sets no season fact under a non-aired order (EntryInfo.NonAiredOrder).
	nonAired := EntryInfo{Kind: KindSeries, TvdbID: 102261, NonAiredOrder: true}
	// Within the reader's journal window of the wall clock.
	first := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	for i, step := range []struct {
		info EntryInfo
		want string
	}{
		{aired, "Show - S01E01 (1080p) [G]"}, {nonAired, "Show (1080p) [G]"}, {aired, "Show - S01E01 (1080p) [G]"},
	} {
		w := newTestWriter(path, "", false)
		w.now = func() time.Time { return first.Add(time.Duration(i) * time.Hour) }
		orders := FeedInfo{Entry: func(int) EntryInfo { return step.info }, NonAiredOrder: func(id int) bool { return step.info.NonAiredOrder && id == 102261 }}
		if err := w.Rebuild(t.Context(), entries, orders, FullPass); err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		if got := titlesOf(served(t, path, requesterTV)); !slices.Equal(got, []string{step.want}) {
			t.Errorf("pass %d serves %q, want [%q]", i, got, step.want)
		}
		if it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:11"); it.GUID != "https://nyaa.si/view/11" || !it.FirstSeen.Equal(first) {
			t.Errorf("pass %d: item (%q, %v), want its first GUID and date %v", i, it.GUID, it.FirstSeen, first)
		}
	}
}

// TestAnEntryWithNoSonarrRoutePlacesNothing: one release, bytes H, as
// nyaa:11 under an entry no mapping record names and as nyaa:12 under a
// series Sonarr numbers in DVD order. With no route of its own, entry 11 gets
// no app-made numbers though its files name S01E07: a page-only search
// serves the tracker title, RSS the show title alone. With a route in
// aired order, RSS places the item; a search places it only where every
// listing agrees: the page reaches the DVD-order listing through the shared
// hash, which vetoes the swap, and an aired-order one does not.
func TestAnEntryWithNoSonarrRoutePlacesNothing(t *testing.T) {
	hash := strings.Repeat("7", 40)
	torrent := func(view string) seadex.Torrent {
		return seadex.Torrent{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/" + view, InfoHash: hash, ReleaseGroup: "G", IsBest: true,
			Files: []seadex.File{{Length: 1 << 30, Name: "Show - S01E07 [G].mkv"}},
		}
	}
	entries := []seadex.Entry{
		{AniListID: 11, Torrents: []seadex.Torrent{torrent("11")}},
		{AniListID: 12, Torrents: []seadex.Torrent{torrent("12")}},
	}
	// The tracker lists the release under a title that places nothing, the
	// one a search swaps, with no info hash: the key is its only signal.
	upstream := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><title>nyaa</title>
<item><title>Show [G]</title><guid>https://nyaa.si/view/11</guid><comments>https://nyaa.si/view/11</comments><size>2200</size>
<link>http://%[1]s/download/11.torrent</link><enclosure url="http://%[1]s/download/11.torrent" length="2200" type="application/x-bittorrent"/>
<torznab:attr name="category" value="5070"/><torznab:attr name="seeders" value="3"/></item>
</channel></rss>`, r.Host)
	}
	for name, tc := range map[string]struct {
		route        int
		otherAired   bool
		search, feed string
	}{
		"no route":           {search: "Show [G]", feed: "Show [G]"},
		"a route of its own": {route: 502, search: "Show [G]", feed: "Show S01E07 [G]"},
		"a route of its own, the other listing in aired order": {route: 502, otherAired: true, search: "Show S01E07 [G]", feed: "Show S01E07 [G]"},
	} {
		t.Run(name, func(t *testing.T) {
			info := func(alID int) EntryInfo {
				if alID == 12 && !tc.otherAired {
					return EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: 501, NonAiredOrder: true}
				}
				return EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: tc.route}
			}
			ix := twinIndexer(t, entries, info, upstream, Config{NyaaTorznabURL: "set"})
			if got, _ := serveTitles(t, ix, "/nyaa?t=search&q=Show&cat=5070&apikey=k"); !slices.Equal(got, []string{tc.search}) {
				t.Errorf("search served %q, want [%q]", got, tc.search)
			}
			if got := titlesOf(ix.feedFor(upstreamNyaa, requesterAny)); !slices.Equal(got, []string{tc.feed}) {
				t.Errorf("RSS serves %q, want [%q]", got, tc.feed)
			}
		})
	}
}

// TestALiveRenderUnderANonAiredOrderPlacesNothing: a live numbered release of
// a series in a non-aired order gets no app-made placement, no swap title and
// no twin, though its files name an episode: RSS serves the show title alone.
func TestALiveRenderUnderANonAiredOrderPlacesNothing(t *testing.T) {
	tor, aired := showTorrent(), showInfo(7)
	const placed = "Show S01E01 1080p [G]"
	if rss, swap := synthesizeTitle(&tor, &aired, true), swapTitle(&tor, &aired); rss != placed || swap != placed {
		t.Fatalf("aired order: RSS title %q, swap title %q, want both %q", rss, swap, placed)
	}
	nonAired := aired
	nonAired.NonAiredOrder, nonAired.SeasonKnown = true, false
	if rss, swap := synthesizeTitle(&tor, &nonAired, true), swapTitle(&tor, &nonAired); rss != "Show 1080p [G]" || swap != "" {
		t.Errorf("non-aired order: RSS title %q, swap title %q, want %q and none", rss, swap, "Show 1080p [G]")
	}
	special, twin := twinTorrent(), twinInfo(7)
	if got := twinTitle(&special, &twin); got != "Code Geass S00E04 1080p [G]" {
		t.Fatalf("aired order: twin %q, want one", got)
	}
	twin.NonAiredOrder = true
	if got := twinTitle(&special, &twin); got != "" {
		t.Errorf("non-aired order: twin %q, want none", got)
	}
}

// TestARowAnOlderBuildHidIsDatedAnewOnce: a row without the stamp, in a file
// whose build stamped its rows, was hidden: the first pass dates it with
// itself, so an arr that reads down to its last visit meets it, and no later
// pass moves it again, whether SeaDex still lists the release or not. A
// stamped row, and every row of a file with no stamp at all, keeps its date.
func TestARowAnOlderBuildHidIsDatedAnewOnce(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	seen, first := now.Add(-72*time.Hour), now.Add(-2*time.Hour)
	const listed, gone, other = "nyaa:11", "nyaa:12", "nyaa:13"
	row := func(key string, stamp int) journalItem {
		return journalItem{
			Key: key, GUID: "https://nyaa.si/view/" + strings.TrimPrefix(key, "nyaa:"), Title: "Stored " + key,
			FirstSeen: seen, PubDate: seen, AniListID: 1, NonFilm: true, Categories: []int{catAnime}, TitlePolicy: stamp,
		}
	}
	for name, tc := range map[string]struct {
		stamps [3]int // of listed, gone and other
		owners map[string][]ownedRelease
		anew   []string
	}{
		"every row hidden, stamped owners":    {owners: map[string][]ownedRelease{ownerKey(1): {{Key: listed, TitlePolicy: 10}}}, anew: []string{listed, gone, other}},
		"two hidden rows beside a served one": {stamps: [3]int{0, 0, 10}, anew: []string{listed, gone}},
		"a served row beside a hidden one":    {stamps: [3]int{10, 10, 0}, anew: []string{other}},
		"a file with no stamp":                {},
		"a row of an older stamp":             {stamps: [3]int{9, 10, 10}},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "feed.json")
			owners := map[string][]ownedRelease{}
			maps.Copy(owners, tc.owners)
			data, err := json.Marshal(&snapshot{
				Version: currentFeedVersion, Owners: owners, Published: publishedSignals(listed, gone, other),
				NyaaFeed: []journalItem{row(listed, tc.stamps[0]), row(gone, tc.stamps[1]), row(other, tc.stamps[2])},
			})
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			w := newTestWriter(path, "", false)
			entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{showTorrent()}}}
			for i := range 2 {
				rebuildWith(t, w, testReads, first.Add(time.Duration(i)*time.Hour), entries, showInfo, QuickPass)
				snap := readSnapshotFile(t, path)
				for _, key := range []string{listed, gone, other} {
					want := seen
					if slices.Contains(tc.anew, key) {
						want = first
					}
					if it := journalItemForKey(t, snap.NyaaFeed, key); !it.FirstSeen.Equal(want) || !it.PubDate.Equal(want) || it.TitlePolicy != 10 {
						t.Errorf("pass %d: %s is (first seen %v, dated %v, stamp %d), want both %v and stamp 10", i, key, it.FirstSeen, it.PubDate, it.TitlePolicy, want)
					}
				}
				if rs := snap.Owners[ownerKey(1)]; len(rs) != 1 || rs[0].TitlePolicy != 10 {
					t.Errorf("pass %d: owner records %+v, want one of stamp 10", i, rs)
				}
				if got := served(t, path, requesterTV); len(got) != 3 {
					t.Errorf("pass %d serves %q, want all three rows", i, titlesOf(got))
				}
			}
		})
	}
}

// TestAnOccurrenceWithAFieldOverTheCapIsPassedOver: an occurrence whose page
// URL cannot be published or whose page URL or title is over the persisted cap
// renders nothing: the next one of the key does, else a new release is
// unresolvable and unpublished, and a carried row keeps its stored title. A
// carried row keeps its own page URL, so one over the cap does not stop it.
func TestAnOccurrenceWithAFieldOverTheCapIsPassedOver(t *testing.T) {
	long, unpublishable := showTorrent(), showTorrent()
	long.URL += "?" + strings.Repeat("a", maxPersistedFieldBytes)
	unpublishable.URL = "https://nyaa.si:65536/view/11"
	film := func(int) EntryInfo {
		return EntryInfo{Title: strings.Repeat("F", maxPersistedFieldBytes), Kind: KindMovie}
	}
	filmThenShow := func(id int) EntryInfo {
		if id == 1 {
			return film(id)
		}
		return showInfo(id)
	}
	for name, tc := range map[string]struct {
		info     EntryInfoFunc
		torrents []seadex.Torrent
		want     string // of a new release
		carried  string
	}{
		"a page URL over the cap":           {info: showInfo, torrents: []seadex.Torrent{long}, carried: "Show S01E01 1080p [G]"},
		"an unpublishable page URL":         {info: showInfo, torrents: []seadex.Torrent{unpublishable}, carried: "Stored title"},
		"a film's title over the cap":       {info: film, torrents: []seadex.Torrent{showTorrent()}, carried: "Stored title"},
		"beside an occurrence that renders": {info: filmThenShow, torrents: []seadex.Torrent{showTorrent(), showTorrent()}, want: "Show S01E01 1080p [G]", carried: "Show S01E01 1080p [G]"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "feed.json")
			log, rec := capture.New()
			w := newLoggedTestWriter(path, log)
			now, entries := time.Now().UTC().Truncate(time.Second), s0Entries(tc.torrents...)
			seedEmptyFeed(t, path)
			rebuildWith(t, w, testReads, now, entries, tc.info, QuickPass)
			skipped := rec.AttrValuesExact("indexer feed snapshot written", "skipped_unresolvable")
			titles, unresolvable := []string{}, "1"
			if tc.want != "" {
				titles, unresolvable = []string{tc.want}, "0"
			}
			if got := titlesOf(served(t, path, requesterTV)); !slices.Equal(got, titles) || readSnapshotFile(t, path).Published["nyaa:11"] != (tc.want != "") || !slices.Equal(skipped, []string{unresolvable}) {
				t.Errorf("a new release is served as %q with %v unresolvable, want %q with %s, published only when served", got, skipped, titles, unresolvable)
			}
			writeSnapshotFile(t, path, &snapshot{Published: publishedSignals("nyaa:11"), NyaaFeed: []journalItem{{
				Key: "nyaa:11", GUID: "https://nyaa.si/view/11", Title: "Stored title", AniListID: 1, NonFilm: true, Categories: []int{catAnime},
			}}})
			rebuildWith(t, w, testReads, now, entries, tc.info, QuickPass)
			if got, want := titlesOf(served(t, path, requesterTV)), []string{tc.carried}; !slices.Equal(got, want) {
				t.Errorf("a carried release is served as %q, want %q", got, want)
			}
		})
	}
}

// TestTheEntryThatNamesARelease: of two entries that list a release, one with
// neither a title nor a series names it only when no other does; one with a
// series and no title still keeps the release with Sonarr beside a film.
func TestTheEntryThatNamesARelease(t *testing.T) {
	show := EntryInfo{Title: "Show", TvdbID: routedTvdbID, Season: 2, SeasonKnown: true}
	film := EntryInfo{Title: "Film", Kind: KindMovie}
	for name, tc := range map[string]struct {
		first, second EntryInfo
		want          int
	}{
		"nothing beside a show":             {second: show, want: 200},
		"a series with no title and a film": {first: EntryInfo{TvdbID: routedTvdbID}, second: film, want: 100},
		"two shows":                         {first: show, second: show, want: 100},
	} {
		t.Run(name, func(t *testing.T) {
			infos := map[int]EntryInfo{100: tc.first, 200: tc.second}
			path := filepath.Join(t.TempDir(), "feed.json")
			seedEmptyFeed(t, path)
			tor := filesTorrent("Show S02E05 (1080p).mkv")
			tor.Tracker, tor.URL = "Nyaa", "https://nyaa.si/view/5"
			entries := []seadex.Entry{{AniListID: 100, Torrents: []seadex.Torrent{tor}}, {AniListID: 200, Torrents: []seadex.Torrent{tor}}}
			rebuildWith(t, newTestWriter(path, "", false), testReads, time.Now().UTC(), entries, func(id int) EntryInfo { return infos[id] }, QuickPass)
			if snap := readSnapshotFile(t, path); len(snap.NyaaFeed) != 1 || snap.NyaaFeed[0].AniListID != tc.want {
				t.Errorf("nyaa feed = %+v, want one item from entry %d", snap.NyaaFeed, tc.want)
			}
		})
	}
}
