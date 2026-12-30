package indexer

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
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

// TestAFullPassHarvestsOnlyWhatSeaDexListsNow: a release that left SeaDex
// before its first harvest keeps its journal row, but the quick pass counts
// one row pending, the listed one, and the full pass spends no query on the
// left one, since the census decides no title for a row SeaDex no longer
// lists; the listed row is harvested.
func TestAFullPassHarvestsOnlyWhatSeaDexListsNow(t *testing.T) {
	mock, srv := newHarvestMock(func(int) string {
		return torznabBody(torznabItem("[G] Show A - S01E01 (1080p)", "https://nyaa.si/view/500"))
	})
	defer srv.Close()
	listed := nyaaEntry(1000, 500, true, "Show A - S01E01 [G].mkv")
	left := nyaaEntry(1001, 501, true, "Show B - S01E01 [G].mkv")
	info := FeedInfo{Entry: func(alID int) EntryInfo {
		return EntryInfo{TvdbID: routedTvdbID, Title: map[int]string{1000: "Show A", 1001: "Show B"}[alID]}
	}}
	path := filepath.Join(t.TempDir(), "feed.json")
	seedLedgerWithCursor(t, path, "")
	w := NewFeedWriter(&FeedWriterConfig{Path: path, NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "k"}, nil, srv.Client())
	if err := w.Rebuild(t.Context(), []seadex.Entry{listed, left}, info, QuickPass); err != nil {
		t.Fatalf("quick pass: %v", err)
	}
	if keys := slices.Sorted(slices.Values(feedKeys(readSnapshotFile(t, path).NyaaFeed))); !slices.Equal(keys, []string{"nyaa:500", "nyaa:501"}) {
		t.Fatalf("journal after the quick pass = %v, want both releases (the fixture's premise)", keys)
	}
	log, rec := capture.New()
	w.log = log
	if err := w.Rebuild(t.Context(), []seadex.Entry{listed}, info, QuickPass); err != nil {
		t.Fatalf("quick pass: %v", err)
	}
	if got, _ := rec.AttrValue("indexer feed snapshot written", "harvest_pending"); got != "1" {
		t.Errorf("harvest_pending after the quick pass = %q, want 1 (the listed row; the left row counts none)", got)
	}
	log, rec = capture.New()
	w.log = log
	if err := w.Rebuild(t.Context(), []seadex.Entry{listed}, info, FullPass); err != nil {
		t.Fatalf("full pass: %v", err)
	}
	if n := mock.calls(); n != 1 {
		t.Errorf("full pass sent %d harvest queries, want 1 (Show A's alone)", n)
	}
	if got, _ := rec.AttrValue("indexer feed snapshot written", "harvest_pending"); got != "0" {
		t.Errorf("harvest_pending = %q, want 0", got)
	}
	snap := readSnapshotFile(t, path)
	if keys := feedKeys(snap.NyaaFeed); !slices.Contains(keys, "nyaa:501") {
		t.Errorf("journal after the full pass = %v, want the de-curated nyaa:501 kept", keys)
	}
	if _, cached := snap.Titles["nyaa:501"]; cached {
		t.Errorf("titles = %v, want none cached for the de-curated nyaa:501", snap.Titles)
	}
}

// TestAHarvestedTitleGivesOnlyWhatIsMissing: once the full pass harvests a
// tracker's title, a series row with a placement and a film's row take its
// quality alone, and a series row the map places nowhere is served under it, in
// that pass and in the quick pass after it.
func TestAHarvestedTitleGivesOnlyWhatIsMissing(t *testing.T) {
	for name, tc := range map[string]struct {
		info               EntryInfo
		rss                string
		harvested          string
		first, file, wants string
	}{
		"no route": {
			info: EntryInfo{Title: "Show", Kind: KindSeries}, rss: routeSonarrRSS,
			harvested: "Show - S01 1080p WEB-DL [G]", file: "Show - S01E07 [G].mkv", first: "Show [G]", wants: "Show - S01 1080p WEB-DL [G]",
		},
		"a route of its own": {
			info: EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID}, rss: routeSonarrRSS,
			harvested: "Show - S01 1080p WEB-DL [G]", file: "Show - S01E07 [G].mkv", first: "Show S01E07 [G]", wants: "Show S01E07 1080p WEB-DL [G]",
		},
		"a film with both routes": {
			info: EntryInfo{Title: "Film", Kind: KindMovie, TvdbID: routedTvdbID}, rss: routeRadarrRSS,
			harvested: "Film - S01 1080p WEB-DL [G]", file: "Film - S01E07 [G].mkv", first: "Film [G]", wants: "Film 1080p WEB-DL [G]",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, srv := newHarvestMock(func(int) string {
				return torznabBody(torznabItem(tc.harvested, "https://nyaa.si/view/500"))
			})
			defer srv.Close()
			entry := nyaaEntry(1000, 500, true, tc.file)
			entry.Torrents[0].ReleaseGroup = "G"
			entry.Torrents[0].Files[0].Length = 1 << 30
			info := FeedInfo{Entry: func(int) EntryInfo { return tc.info }}
			path := filepath.Join(t.TempDir(), "feed.json")
			seedLedgerWithCursor(t, path, "")
			w := NewFeedWriter(&FeedWriterConfig{Path: path, NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "k"}, nil, srv.Client())
			wants := []string{tc.first, tc.wants, tc.wants}
			for i, kind := range []Pass{QuickPass, FullPass, QuickPass} {
				if err := w.Rebuild(t.Context(), []seadex.Entry{entry}, info, kind); err != nil {
					t.Fatalf("pass %d: %v", i, err)
				}
				if got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:500").Title; got != wants[i] {
					t.Errorf("after pass %d the item's title is %q, want %q", i, got, wants[i])
				}
				if got := rssItem(t, path, tc.rss, "https://nyaa.si/view/500"); got.title != wants[i] {
					t.Errorf("after pass %d RSS serves %+v, want %q", i, got, wants[i])
				}
			}
		})
	}
}

// rssItem is the item with guid in the RSS reply the feed at path gives the
// request target, as that requester decodes it, with an upstream that adds
// nothing; a reply without it fails.
func rssItem(t *testing.T, path, target, guid string) wireItem {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = io.WriteString(w, emptyUpstreamFeed)
	}))
	defer srv.Close()
	cfg := Config{APIKey: "k", SnapshotPath: path, NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "pk"}
	items := serveWire(t, warmedIndexer(&cfg, nil, srv.Client()), target)
	if i := slices.IndexFunc(items, func(w wireItem) bool { return w.guid == guid }); i >= 0 {
		return items[i]
	}
	t.Fatalf("serve(%s) = %+v, want an item %s", target, items, guid)
	return wireItem{}
}

// TestAnUntitledFilmIsServedItsOwnFileName: Radarr's RSS item for a film with
// no title is its representative file's own name, never a folder's or a
// series placement. A film whose files number two or more parts in its
// representative's form, folder and name drops the last number and takes the
// payload's revision; a folder's number counts only for an SxxExx form.
func TestAnUntitledFilmIsServedItsOwnFileName(t *testing.T) {
	for name, tc := range map[string]struct {
		files []string
		want  string
	}{
		"one file":                                 {[]string{"Film S01E01 (1080p) [G].mkv"}, "Film S01E01 (1080p) [G]"},
		"absolute parts":                           {[]string{"Film - 01 (1080p) [G].mkv", "Film - 02 (1080p) [G].mkv"}, "Film (1080p) [G]"},
		"a reissued part":                          {[]string{"Film S01E01 (1080p) [G].mkv", "Film S01E02v2 (1080p) [G].mkv"}, "Film [v2] (1080p) [G]"},
		"a reissued part led by its number":        {[]string{"S01E01 Film (1080p) [G].mkv", "S01E02v2 Film (1080p) [G].mkv"}, "Film [v2] (1080p) [G]"},
		"a batch folder":                           {[]string{"Film S02E01-E02/Film (2020) - Part 1.mkv", "Film S02E01-E02/Film (2020) - Part 2.mkv"}, "Film (2020) - Part 1"},
		"a year beside a bonus":                    {[]string{"Film S01E01-E02/Film - 2001 (1080p) [G].mkv", "Film S01E01-E02/Bonus (1080p) [G].mkv"}, "Film - 2001 (1080p) [G]"},
		"a part number in one name and one folder": {[]string{"Film S01E01 (1080p) [G].mkv", "Film S01E02 (1080p) [G]/Film.mkv"}, "Film (1080p) [G]"},
		"a year beside a bonus's numbered folder": {
			[]string{"Solaris S01E01-E02/Solaris - 2002 (1080p) [G].mkv", "Solaris S01E01-E02/Bonus - 02 (1080p)/Making Of (1080p) [G].mkv"},
			"Solaris - 2002 (1080p) [G]",
		},
		"dotted part names": {[]string{"Film.S01E01.1080p.mkv", "Film.S01E02.1080p.mkv"}, "Film 1080p"},
		"a bonus folder's number beside an SxxExx film": {
			[]string{"Film S01E01-E02/Film S01E01 (1080p) [G].mkv", "Film S01E01-E02/Bonus - 02 (1080p)/Making Of [v2].mkv"},
			"Film S01E01 (1080p) [G]",
		},
		"a year beside a numbered bonus":      {[]string{"Solaris - 2002 (1080p) [G].mkv", "Making Of - 02v2 (1080p) [G].mkv"}, "Solaris - 2002 (1080p) [G]"},
		"parts in two forms":                  {[]string{"Film - 01 (1080p) [G].mkv", "Film - S01E02v2 (1080p) [G].mkv"}, "Film - S01E02v2 (1080p) [G]"},
		"a group tag names no film":           {[]string{"[G] S01E01 Solaris (2002).mkv", "[G] S01E02 Making Of (1080p) [v2].mkv"}, "[G] S01E01 Solaris (2002)"},
		"a bonus label after the group tag":   {[]string{"[G] Film S01E01 (1080p).mkv", "[G] [Making Of] Film S01E02 (1080p) [v2].mkv"}, "[G] Film S01E01 (1080p)"},
		"tags that differ between the parts":  {[]string{"[G] [1080p] S01E01 Solaris (2002).mkv", "[G] [1080p] S01E02 Making Of [v2].mkv"}, "[G] [1080p] S01E01 Solaris (2002)"},
		"parts that name no title":            {[]string{"Solaris/S01E01.mkv", "Making Of/S01E02.mkv"}, "S01E01"},
		"a bonus's revision beside the parts": {[]string{"S01E01 Film (1080p).mkv", "S01E02 Film (1080p).mkv", "Making Of [v2].mkv"}, "Film (1080p)"},
		"a numbered bonus's revision beside the parts": {
			[]string{"S01E01 Film (1080p).mkv", "S01E02 Film (1080p).mkv", "S01E03 Making Of (1080p) [v2].mkv"}, "Film [v2] (1080p)",
		},
		"an absolute part in a folder":     {[]string{"Film - 01 (1080p) [G].mkv", "Film - 02 (1080p) [G]/Film.mkv"}, "Film - 01 (1080p) [G]"},
		"tags alike in two folders":        {[]string{"Solaris/[G] S01E01 (1080p).mkv", "Making Of/[G] S01E02v2 (1080p).mkv"}, "[G] S01E01 (1080p)"},
		"parts in one folder":              {[]string{"Film/Film S01E01 (1080p).mkv", "Film/Film S01E02v2 (1080p).mkv"}, "Film [v2] (1080p)"},
		"parts named only by their folder": {[]string{"Solaris/S01E01.mkv", "Solaris/S01E02.mkv"}, "S01E01"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "feed.json")
			seedEmptyFeed(t, path)
			entries := []seadex.Entry{nyaaEntry(9, 900, true, tc.files...)}
			info := func(int) EntryInfo { return EntryInfo{Kind: KindMovie} }
			rebuildWith(t, newTestWriter(path, "", false), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), entries, info, QuickPass)
			if got := rssItem(t, path, routeRadarrRSS, "https://nyaa.si/view/900"); got.title != tc.want || !slices.Contains(got.cats, catMovies) || got.twin {
				t.Errorf("Radarr is served %+v, want %q under Movies", got, tc.want)
			}
		})
	}
}

// TestOnlyTheFullPassHarvests: a quick pass sends Prowlarr no query and keeps
// the title cache and the harvest cursor byte for byte; a full pass over the
// same catalogue queries, moves the cursor and serves the harvested title.
func TestOnlyTheFullPassHarvests(t *testing.T) {
	const harvested, completed = "[G] Show A - S01E01 (BD 1080p)", "Show A S01E01 1080p BluRay"
	mock, srv := newHarvestMock(func(int) string {
		return torznabBody(torznabItem(harvested, "https://nyaa.si/view/500"))
	})
	defer srv.Close()

	entries := []seadex.Entry{nyaaEntry(1000, 500, true, "Show A - S01E01 [G].mkv")}
	info := FeedInfo{Entry: func(int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID, Title: "Show A"} }}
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
	if got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:500").Title; got == completed {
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
	if got := journalItemForKey(t, snap.NyaaFeed, "nyaa:500").Title; got != completed {
		t.Errorf("served title = %q, want %q", got, completed)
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

	if err := clockedWriter(path, now).Rebuild(t.Context(), nil, routedFeed, QuickPass); err != nil {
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
	if err := clockedWriter(path, now).Rebuild(t.Context(), entries, routedFeed, QuickPass); err != nil {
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
// keeps the rest.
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
	if it.Title != "Show S02E05 1080p" || it.TitlePolicy != titlePolicyVersion {
		t.Errorf("item = %q, stamp %d; want both as stored", it.Title, it.TitlePolicy)
	}
}

// TestARestartedWriterWritesTheSameSnapshot: no state outside the snapshot
// decides what a pass writes: a fresh writer over the file a pass starts from
// writes, byte for byte, what the running writer writes.
func TestARestartedWriterWritesTheSameSnapshot(t *testing.T) {
	dir := t.TempDir()
	running, restarted := filepath.Join(dir, "running.json"), filepath.Join(dir, "restarted.json")
	seedEmptyFeed(t, running)
	w := newTestWriter(running, "", false)
	entries := []seadex.Entry{{AniListID: 5, Torrents: []seadex.Torrent{showTorrent()}}, {AniListID: 6, Torrents: []seadex.Torrent{twinTorrent()}}}
	info := func(id int) EntryInfo {
		if id == 5 {
			return showInfo(id)
		}
		return twinInfo(id)
	}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rebuildWith(t, w, start, entries, info, QuickPass)
	data, err := os.ReadFile(running)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := os.WriteFile(restarted, data, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	rebuildWith(t, w, start.Add(time.Hour), entries, info, QuickPass)
	rebuildWith(t, newTestWriter(restarted, "", false), start.Add(time.Hour), entries, info, QuickPass)
	a, errA := os.ReadFile(running)
	b, errB := os.ReadFile(restarted)
	if errA != nil || errB != nil || !bytes.Equal(a, b) {
		t.Errorf("restarted writer wrote (%v)\n%s\nwant the running writer's (%v)\n%s", errB, b, errA, a)
	}
}
