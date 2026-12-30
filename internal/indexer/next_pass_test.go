package indexer

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestCorrectedFilesMoveTheTitle: SeaDex corrects a listing's files to another
// episode after the tracker's title was fetched. The next pass names the new
// episode in the same row, under the same date.
func TestCorrectedFilesMoveTheTitle(t *testing.T) {
	_, srv := newHarvestMock(func(int) string {
		return torznabBody(torznabItem("Show - S01 1080p WEB-DL [G]", "https://nyaa.si/view/500"))
	})
	defer srv.Close()
	listing := func(hash, file string) []seadex.Entry {
		e := nyaaEntry(1000, 500, true, file)
		e.Torrents[0].ReleaseGroup, e.Torrents[0].InfoHash = "G", strings.Repeat(hash, 40)
		e.Torrents[0].Files[0].Length = 1 << 30
		return []seadex.Entry{e}
	}
	info := func(int) EntryInfo { return EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID} }
	path := filepath.Join(t.TempDir(), "feed.json")
	seedLedgerWithCursor(t, path, "")
	w := NewFeedWriter(onStore(t, path, &FeedWriterConfig{Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "k"})}), nil, srv.Client())
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rebuildWith(t, w, start, listing("1", "Show - S01E07 [G].mkv"), info)
	rebuildWith(t, w, start.Add(time.Hour), listing("1", "Show - S01E07 [G].mkv"), info)
	before := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:500")
	if want := "Show S01E07 1080p WEB-DL [G]"; before.Title != want {
		t.Fatalf("title before the correction = %q, want %q", before.Title, want)
	}

	rebuildWith(t, w, start.Add(2*time.Hour), listing("2", "Show - S01E08 [G].mkv"), info)
	after := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:500")
	if want := "Show S01E08 1080p WEB-DL [G]"; after.Title != want {
		t.Errorf("title after the correction = %q, want %q", after.Title, want)
	}
	if after.GUID != before.GUID || !after.PubDate.Equal(before.PubDate) {
		t.Errorf("the corrected row is (%q, %v), want the row before it (%q, %v)", after.GUID, after.PubDate, before.GUID, before.PubDate)
	}
}

// TestASpecialFollowsItsHoldersFromPassToPass: an entry that gives a special no
// episode keeps its number away only while it lists the release, and the number
// follows the ID map when that moves the special. Sonarr is offered it each time.
func TestASpecialFollowsItsHoldersFromPassToPass(t *testing.T) {
	entry := func(id int) seadex.Entry {
		return seadex.Entry{AniListID: id, Torrents: []seadex.Torrent{twinTorrent()}}
	}
	episode := 4
	info := func(id int) EntryInfo {
		in := twinInfo(id)
		in.Kind = KindMovie
		if in.TwinEpisodes = []int{episode}; id == 2 {
			in.TwinEpisodes = nil
		}
		return in
	}
	_, srv := newHarvestMock(func(int) string { return emptyTorznab() })
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := newTestWriter(t, path, "", false)
	now := time.Now().Add(-4 * time.Hour) // the feed serves no row older than two weeks
	for _, pass := range []struct {
		name        string
		entries     []seadex.Entry
		episode     int
		row, search string
	}{
		{"with an entry that names no episode", []seadex.Entry{entry(1), entry(2)}, 4, "Some OVA 1080p [G]", ""},
		{"after that entry dropped the release", []seadex.Entry{entry(1)}, 4, "Code Geass S00E04 1080p [G]", "Code Geass S00E04 1080p [G]"},
		{"after the ID map moved the special", []seadex.Entry{entry(1)}, 5, "Code Geass S00E05 1080p [G]", "Code Geass S00E05 1080p [G]"},
	} {
		episode, now = pass.episode, now.Add(time.Hour)
		rebuildWith(t, w, now, pass.entries, info)
		if got := titlesOf(served(t, path, requesterTV)); !slices.Equal(got, []string{pass.row}) {
			t.Errorf("%s: Sonarr is offered %q, want %q alone", pass.name, got, pass.row)
		}
		// A search for one special is answered from SeaDex's list, the tracker finding none.
		ix := warmedIndexer(&Config{Keys: envKey("k"), Feed: storeAt(t, path).feed, Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "pk"})}, nil, srv.Client())
		for _, ep := range []int{4, 5} {
			want := []string{}
			if title := fmt.Sprintf("Code Geass S00E%02d 1080p [G]", ep); title == pass.search {
				want = append(want, title)
			}
			if got, _ := serveTitles(t, ix, fmt.Sprintf("/nyaa?t=tvsearch&q=Code+Geass&season=00&ep=%d&cat=5070&apikey=k", ep)); !slices.Equal(got, want) {
				t.Errorf("%s: a search for S00E%02d finds %q, want %q", pass.name, ep, got, want)
			}
		}
	}
}
