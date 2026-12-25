package indexer

import (
	"io"
	"net/http"
	"net/http/httptest"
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
			Title:     "Stored Show S01 [Group]",
			// The journal GUID is the tracker's page URL: both carry arms and the
			// reader's link rebuild gate a carried item on
			// trackerKeyFromURL(GUID) == Key.
			GUID:    "https://nyaa.si/view/42",
			PubDate: firstSeen,
		}},
		ABFeed: []journalItem{},
	}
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
			rebuildWith(t, newTestWriter(path, "", false), testReads, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), entries, info, QuickPass)
			if got := rssItem(t, path, routeRadarrRSS, "https://nyaa.si/view/900"); got.title != tc.want || !slices.Contains(got.cats, catMovies) || got.twin {
				t.Errorf("Radarr is served %+v, want %q under Movies", got, tc.want)
			}
		})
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
