package indexer

import (
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestAStamp9JournalIsWithheldBeforeAndAfterTheRebuild: a snapshot a stamp-9
// build wrote holds the season label stamp 9 gave a torrent of an episode 0
// and one episode, and the row of a release SeaDex no longer lists. The
// reader serves neither before the first rebuild, and the rebuild serves
// neither: it holds the listed release, since no title of it passes, and
// keeps the other row withheld under its GUID and first-seen time.
func TestAStamp9JournalIsWithheldBeforeAndAfterTheRebuild(t *testing.T) {
	seen := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	at := seen.Format(time.RFC3339)
	const listed, gone = "https://nyaa.si/view/1", "https://nyaa.si/view/9"
	doc := `{"version":2,"owners":{},"published":{"nyaa:1":true,"nyaa:9":true},"nyaa_feed":[` +
		`{"FirstSeen":"` + at + `","TitlePolicy":9,"Key":"nyaa:1","Title":"Show S01 1080p WEB-DL [G]","GUID":"` + listed + `","NonFilm":true},` +
		`{"FirstSeen":"` + at + `","TitlePolicy":9,"Key":"nyaa:9","Title":"Gone S01 1080p WEB-DL [G]","GUID":"` + gone + `","NonFilm":true}],"ab_feed":[]}`
	path := filepath.Join(t.TempDir(), "feed.json")
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
	servedGUIDs := func() []string {
		var guids []string
		for _, it := range served(t, path, requesterTV) {
			guids = append(guids, it.GUID)
		}
		return guids
	}
	if got := servedGUIDs(); slices.Contains(got, listed) || slices.Contains(got, gone) {
		t.Errorf("before the rebuild the reader serves %v, want neither stamp-9 item", got)
	}
	file := func(episode int) seadex.File {
		return seadex.File{Length: 1 << 30, Name: fmt.Sprintf("Show - S01E%02d (WEB 1080p) [G].mkv", episode)}
	}
	entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{{
		Tracker: "Nyaa", URL: listed, IsBest: true, ReleaseGroup: "G", Files: []seadex.File{file(0), file(1)},
	}}}}
	info := func(int) EntryInfo {
		return EntryInfo{TvdbID: routedTvdbID, Title: "Show", Kind: KindSeries, Season: 1, SeasonKnown: true}
	}
	rebuildWith(t, newTestWriter(path, "", false), testReads, time.Now().UTC(), entries, info, FullPass)
	feed := readSnapshotFile(t, path).NyaaFeed
	for key, guid := range map[string]string{"nyaa:1": listed, "nyaa:9": gone} {
		if it := journalItemForKey(t, feed, key); it.GUID != guid || !it.FirstSeen.Equal(seen) || it.TitlePolicy == titlePolicyVersion {
			t.Errorf("%s after the rebuild: (GUID, first seen, policy) = (%q, %v, %d), want %q and %v kept, withheld", key, it.GUID, it.FirstSeen, it.TitlePolicy, guid, seen)
		}
	}
	if got := servedGUIDs(); slices.Contains(got, listed) || slices.Contains(got, gone) {
		t.Errorf("after the rebuild the reader serves %v, want neither item", got)
	}
}

// TestSearchWithholdsAWholeSeasonOverOneEpisode: a season search serves a
// tracker title naming one whole season only over files that do not refute
// it (payload.Episodes.RefutesSeason), whatever their order, nor over files
// naming two real seasons; over one episode the swap stands in.
func TestSearchWithholdsAWholeSeasonOverOneEpisode(t *testing.T) {
	file := func(name string) seadex.File { return seadex.File{Length: 1 << 30, Name: name} }
	entry := func(id int, names ...string) seadex.Entry {
		files := make([]seadex.File, 0, len(names))
		for _, n := range names {
			files = append(files, file(n))
		}
		url := "https://nyaa.si/view/" + strconv.Itoa(id)
		return seadex.Entry{AniListID: id, Torrents: []seadex.Torrent{{Tracker: "Nyaa", URL: url, IsBest: true, ReleaseGroup: "G", Files: files}}}
	}
	entries := []seadex.Entry{
		entry(1, "Show - S01E00 [G].mkv", "Show - S01E01 [G].mkv"),
		entry(2, "[G] Show - 01.mkv", "[G] Show - 00.mkv"),
		entry(3, "Show - S01E01 [G].mkv", "Show - S01E02 [G].mkv"),
		entry(4, "Show - S01E09-E03 [G].mkv", "Show - S01E05 [G].mkv"),
		entry(5, "Show - S01E05 [G].mkv"),
		entry(6, "Show - S01E0001-E2001 [G].mkv", "Show - S01E05 [G].mkv"),
		entry(7, "Show - S01E01-E02 [G].mkv", "Show - S01E00 [G].mkv"),
		entry(8, "Show - S01E05 [G].mkv", "Show Finale [G].mkv"),
		entry(9, "Show - S01E05 [G].mkv", "Show - S00E02 [G].mkv"),
		entry(10, "Show - S01E01 [G].mkv", "Show - S01E02 [G].mkv", "Show - S00E01 [G].mkv"),
		entry(11, "Show S00E01-E05 [G]/[G] Show - 03.mkv", "[G] Show - 05.mkv"),
		entry(12, "[G] Show - 05.mkv", "Show S00E01-E05 [G]/[G] Show - 03.mkv"),
		entry(13, "Show - S00E01 [G].mkv", "Show - S00E02 [G].mkv"),
		entry(14, "Show - S01E01 [G].mkv", "Show - S01E02 [G].mkv", "Show - S02E01 [G].mkv"),
		entry(15, "Show - S01E01 [G].mkv", "Show - S01E02 [G].mkv", "Show Recap [G].mkv"),
		entry(16, "Show - S01E05 [G].mkv", "Show S00E02 Part A [G].mkv", "Show S00E02 Part B [G].mkv"),
		entry(17, "Show - S01E05 [G].mkv", "Show S01E01-E12 [G]/[G] Show - 05.mkv", "Show S01E01-E12 [G]/[G] Show - 05v2.mkv"),
		entry(18, "[G] Show - 05.mkv", "Show S00E01-E12 [G]/[G] Show - 05.mkv", "Show S00E01-E12 [G]/Show S00E05 [G].mkv", "Show - S01E06 [G].mkv"),
		entry(19, "Show S00E01-E12 [G]/[G] Show - 05.mkv", "Show S00E01-E12 [G]/Show S00E05 [G].mkv", "[G] Show - 05.mkv", "Show - S01E06 [G].mkv"),
		entry(20, "[G] Show - 05.mkv", "Show S00E01-E12 [G]/[G] Show - 05.mkv", "Show S00E01-E12 [G]/Show S00E05 [G].mkv"),
		entry(21, "Show S00E01-E12 [G]/[G] Show - 05.mkv", "Show S00E01-E12 [G]/Show S00E05 [G].mkv", "[G] Show - 05.mkv"),
		entry(22, "Show S01E01-E12 [G]/[G] Show - 05.mkv", "Show S00E01-E12 [G]/[G] Show - 05.mkv", "Show - S01E05 [G].mkv"),
		entry(23, "[G] Show - 05.mkv", "Show - S01E05 [G].mkv"),
		entry(24, "Show - S01E05 [G].mkv", "Show S01E00 Part A [G].mkv", "Show S01E00 Part B [G].mkv"),
		entry(25, "Show - S01E05 [G].mkv", "Show S01E00 [G]/A.mkv", "Show S01E00 [G]/B.mkv"),
	}
	info := func(int) EntryInfo {
		return EntryInfo{TvdbID: routedTvdbID, Title: "Show", Kind: KindSeries, Season: 1, SeasonKnown: true}
	}
	upstream := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><title>nyaa</title>`)
		for i := range entries {
			_, _ = fmt.Fprintf(w, `<item><title>Show S01 [G]</title><guid>https://nyaa.si/view/%[2]d</guid><comments>https://nyaa.si/view/%[2]d</comments><size>2200</size>
<link>http://%[1]s/download/%[2]d.torrent</link><enclosure url="http://%[1]s/download/%[2]d.torrent" length="2200" type="application/x-bittorrent"/>
<torznab:attr name="category" value="5070"/><torznab:attr name="seeders" value="3"/></item>`, r.Host, entries[i].AniListID)
		}
		_, _ = fmt.Fprint(w, `</channel></rss>`)
	}
	ix := twinIndexer(t, entries, info, upstream, Config{NyaaTorznabURL: "set"})
	got := map[string]string{}
	for _, it := range serveWire(t, ix, "/nyaa?t=tvsearch&q=Show&season=1&cat=5070&apikey=k") {
		got[it.guid] = it.title
	}
	want := map[string]string{
		"https://nyaa.si/view/3":  "Show S01 [G]",
		"https://nyaa.si/view/5":  "Show S01E05 [G]",
		"https://nyaa.si/view/10": "Show S01 [G]",
		"https://nyaa.si/view/15": "Show S01 [G]",
		"https://nyaa.si/view/18": "Show S01 [G]",
		"https://nyaa.si/view/19": "Show S01 [G]",
	}
	if !maps.Equal(got, want) {
		t.Errorf("search served %v, want %v", got, want)
	}
}

// TestSearchWithholdsAOneSeasonTitleOverTwoSeasons: over files naming two
// real seasons, a season search's tracker title naming one season, either
// one, is left out (no swap fits such files), while one naming both seasons
// is served: a multi-season title is judged by its episode count alone.
func TestSearchWithholdsAOneSeasonTitleOverTwoSeasons(t *testing.T) {
	titles := map[int]string{1: "Show S01 [G]", 2: "Show S02 [G]", 3: "Show S01-S02 [G]"}
	var entries []seadex.Entry
	for id := 1; id <= len(titles); id++ {
		url := "https://nyaa.si/view/" + strconv.Itoa(id)
		files := []seadex.File{
			{Length: 1 << 30, Name: "Show - S01E01 [G].mkv"}, {Length: 1 << 30, Name: "Show - S01E02 [G].mkv"}, {Length: 1 << 30, Name: "Show - S02E01 [G].mkv"},
		}
		entries = append(entries, seadex.Entry{AniListID: id, Torrents: []seadex.Torrent{{Tracker: "Nyaa", URL: url, IsBest: true, ReleaseGroup: "G", Files: files}}})
	}
	info := func(int) EntryInfo {
		return EntryInfo{TvdbID: routedTvdbID, Title: "Show", Kind: KindSeries, Season: 1, SeasonKnown: true}
	}
	upstream := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><title>nyaa</title>`)
		for id := 1; id <= len(titles); id++ {
			_, _ = fmt.Fprintf(w, `<item><title>%[3]s</title><guid>https://nyaa.si/view/%[2]d</guid><comments>https://nyaa.si/view/%[2]d</comments><size>2200</size>
<link>http://%[1]s/download/%[2]d.torrent</link><enclosure url="http://%[1]s/download/%[2]d.torrent" length="2200" type="application/x-bittorrent"/>
<torznab:attr name="category" value="5070"/><torznab:attr name="seeders" value="3"/></item>`, r.Host, id, titles[id])
		}
		_, _ = fmt.Fprint(w, `</channel></rss>`)
	}
	ix := twinIndexer(t, entries, info, upstream, Config{NyaaTorznabURL: "set"})
	got := map[string]string{}
	for _, it := range serveWire(t, ix, "/nyaa?t=tvsearch&q=Show&season=1&cat=5070&apikey=k") {
		got[it.guid] = it.title
	}
	if want := map[string]string{"https://nyaa.si/view/3": "Show S01-S02 [G]"}; !maps.Equal(got, want) {
		t.Errorf("search served %v, want %v", got, want)
	}
}
