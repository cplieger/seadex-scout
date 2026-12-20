package indexer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// passFixture is a current-schema snapshot (so loadPrevious does not baseline)
// whose Nyaa journal holds one already-published item, nyaa:42, first seen at
// firstSeen.
func passFixture(firstSeen time.Time) *snapshot {
	return &snapshot{
		Version:   currentFeedVersion,
		Owners:    ownsBy(7, hashed("nyaa:42", strings.Repeat("a", 40), true)),
		Published: map[string]bool{"nyaa:42": true},
		NyaaFeed: []journalItem{{
			Key:       "nyaa:42",
			FirstSeen: firstSeen,
			AniListID: 7,
			Title:     "Harvested Show S01 [Group]",
			// The journal GUID is the tracker's page URL: both carry arms and the
			// reader's link rebuild gate a carried item on
			// trackerKeyFromURL(GUID) == Key.
			GUID:    "https://nyaa.si/view/42",
			PubDate: firstSeen,
		}},
		ABFeed: []journalItem{},
	}
}

// rawSnapshotMembers reads the persisted snapshot as raw JSON members, so a
// test can compare a member byte for byte across a pass rather than through a
// decode that would normalize a difference away.
func rawSnapshotMembers(t *testing.T, path string) map[string]json.RawMessage {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		t.Fatalf("unmarshal snapshot members: %v", err)
	}
	return members
}

// clockedWriter is newTestWriter with the clock pinned to now.
func clockedWriter(path string, now time.Time) *FeedWriter {
	w := newTestWriter(path, "", false)
	w.now = func() time.Time { return now }
	return w
}

// feedKeys lists a journal's keys in order.
func feedKeys(feed []journalItem) []string {
	keys := make([]string, 0, len(feed))
	for i := range feed {
		keys = append(keys, feed[i].Key)
	}
	return keys
}

// TestOnlyTheFullPassHarvests: a quick pass sends Prowlarr no query and keeps
// the title cache and the harvest cursor byte for byte; a full pass over the
// same catalogue queries, moves the cursor and serves the harvested title.
func TestOnlyTheFullPassHarvests(t *testing.T) {
	const harvested = "[G] Show A - S01E01 (1080p)"
	mock, srv := newHarvestMock(func(int) string {
		return torznabBody(torznabItem(harvested, "https://nyaa.si/view/500"))
	})
	defer srv.Close()

	entries := []seadex.Entry{nyaaEntry(1000, 500, true, "Show A - S01E01 (1080p) [G].mkv")}
	info := FeedInfo{Entry: func(int) EntryInfo { return EntryInfo{Title: "Show A"} }}
	path := filepath.Join(t.TempDir(), "feed.json")
	seedLedgerWithCursor(t, path, "nyaa:1500")
	w := NewFeedWriter(&FeedWriterConfig{Path: path, NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "k"},
		nil, srv.Client())

	// The first quick pass journals the release, the second carries it.
	for range 2 {
		before := rawSnapshotMembers(t, path)
		if err := w.Rebuild(t.Context(), entries, info, QuickPass); err != nil {
			t.Fatalf("quick pass: %v", err)
		}
		after := rawSnapshotMembers(t, path)
		for _, member := range []string{"harvested_titles", "harvest_cursor"} {
			if string(after[member]) != string(before[member]) {
				t.Errorf("%s changed across a quick pass: before %s, after %s", member, before[member], after[member])
			}
		}
	}
	if n := mock.calls(); n != 0 {
		t.Fatalf("quick passes sent %d harvest queries, want 0", n)
	}
	if got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:500").Title; got == harvested {
		t.Fatalf("the quick passes already serve %q, so the full pass below proves nothing", got)
	}

	if err := w.Rebuild(t.Context(), entries, info, FullPass); err != nil {
		t.Fatalf("full pass: %v", err)
	}
	if n := mock.calls(); n != 1 {
		t.Fatalf("full pass sent %d harvest queries, want 1", n)
	}
	snap := readSnapshotFile(t, path)
	if got, want := snap.HarvestCursor, "nyaa:1000"; got != want {
		t.Errorf("harvest cursor = %q, want %q (the show that consumed the query)", got, want)
	}
	if got := snap.Titles["nyaa:500"]; got != harvested {
		t.Errorf("cached title = %q, want %q", got, harvested)
	}
	if got := journalItemForKey(t, snap.NyaaFeed, "nyaa:500").Title; got != harvested {
		t.Errorf("served title = %q, want the harvested %q", got, harvested)
	}
}

// TestQuickPassPrunesTheTitleCache: a quick pass ages items out as the full
// pass does, and the harvested title of an aged-out item leaves the cache.
func TestQuickPassPrunesTheTitleCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	now := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
	fixture := passFixture(now.Add(-feedJournalMaxAge - time.Hour))
	fixture.Titles = map[string]string{"nyaa:42": "Harvested Show S01 [Group]"}
	writeSnapshotFile(t, path, fixture)

	if err := clockedWriter(path, now).Rebuild(t.Context(), nil, FeedInfo{}, QuickPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	snap := readSnapshotFile(t, path)
	if keys := feedKeys(snap.NyaaFeed); slices.Contains(keys, "nyaa:42") {
		t.Errorf("nyaa feed = %v, want nyaa:42 aged out", keys)
	}
	if title, cached := snap.Titles["nyaa:42"]; cached {
		t.Errorf("title cache keeps %q for the aged-out nyaa:42", title)
	}
}

// TestPassDropsForeignScopedCarriedItems pins carryItem's scope gate: a
// journal item whose key does not belong to the feed it sits in is corruption
// (a hand-edited or cross-wired snapshot), and serving it would hand an arr a
// download link built for the wrong tracker.
func TestPassDropsForeignScopedCarriedItems(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	now := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)

	fixture := passFixture(now.Add(-time.Hour))
	// An AB-keyed item sitting in the Nyaa feed.
	fixture.NyaaFeed = append(fixture.NyaaFeed, journalItem{
		Key:       "ab:1000",
		FirstSeen: now.Add(-30 * time.Minute),
		AniListID: 10,
		Title:     "Misfiled AB S01", GUID: "ab:1000", PubDate: now.Add(-30 * time.Minute),
	})
	writeSnapshotFile(t, path, fixture)

	entries := []seadex.Entry{nyaaEntry(8, 77, true, "New Show - S01E01 (1080p) [G].mkv")}
	if err := clockedWriter(path, now).Rebuild(t.Context(), entries, FeedInfo{}, QuickPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}

	keys := feedKeys(readSnapshotFile(t, path).NyaaFeed)
	if slices.Contains(keys, "ab:1000") {
		t.Errorf("nyaa feed = %v, want the AB-scoped item dropped", keys)
	}
	if !slices.Contains(keys, "nyaa:42") || !slices.Contains(keys, "nyaa:77") {
		t.Errorf("nyaa feed = %v, want the correctly-scoped carried and new items kept", keys)
	}
}

// TestSnapshotDecodeIgnoresTheEditAndHashesMembers: an earlier build of this
// line stored an edit's basis on a journal item as "Edit" and its hashes as
// "Hashes". This build decodes such an item with both members ignored, and
// serves it as stored because its stamp names the current title policy: the
// stamp identifies the policy, so an earlier build that stamped this policy
// is accepted (approvedItems).
func TestSnapshotDecodeIgnoresTheEditAndHashesMembers(t *testing.T) {
	doc := `{"version":2,"owners":{},"published":{"nyaa:1":true},` +
		`"harvested_titles":{"nyaa:1":"Show S02 1080p"},"nyaa_feed":[` +
		`{"FirstSeen":"2026-12-01T00:00:00Z","Key":"nyaa:1","Title":"Show S02E05 1080p","GUID":"https://nyaa.si/view/1",` +
		`"PubDate":"2026-12-01T00:00:00Z","Categories":[5070],"TitlePolicy":` + strconv.Itoa(titlePolicyVersion) + `,` +
		`"Hashes":["` + strings.Repeat("a", 40) + `"],` +
		`"Edit":{"Files":{"First":5,"Last":5,"Grade":1},"Season":2,"Seasoned":true}}],"ab_feed":[]}`
	snap, _, reason, err := decodeSnapshot([]byte(doc))
	if err != nil || reason != "" {
		t.Fatalf("decodeSnapshot: reason %q, err %v; want the snapshot kept", reason, err)
	}
	it := journalItemForKey(t, snap.NyaaFeed, "nyaa:1")
	if it.Title != "Show S02E05 1080p" || len(approvedItems([]journalItem{it})) != 1 {
		t.Errorf("item = %q, stamp %d; want the stored title, served", it.Title, it.TitlePolicy)
	}
}
