package indexer

import (
	"fmt"
	"maps"
	"net/http"
	"strconv"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestSearchSwapsAWholeSeasonOverOneEpisode: a season search serves every
// tracker title naming one whole season: over files that prove one episode
// the agreed episode stands in, and over files that prove no placement, though
// they refute the season, there is no swap and the tracker's title stays.
func TestSearchSwapsAWholeSeasonOverOneEpisode(t *testing.T) {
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
	want := map[string]string{}
	for i := range entries {
		want["https://nyaa.si/view/"+strconv.Itoa(entries[i].AniListID)] = "Show S01 [G]"
	}
	want["https://nyaa.si/view/5"] = "Show S01E05 [G]"
	if !maps.Equal(got, want) {
		t.Errorf("search served %v, want %v", got, want)
	}
}

// TestSearchServesASeasonTitleOverTwoSeasons: no swap fits files naming two
// real seasons, so a season search serves the tracker's title as it is,
// naming either season or both.
func TestSearchServesASeasonTitleOverTwoSeasons(t *testing.T) {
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
	want := map[string]string{"https://nyaa.si/view/1": titles[1], "https://nyaa.si/view/2": titles[2], "https://nyaa.si/view/3": titles[3]}
	if !maps.Equal(got, want) {
		t.Errorf("search served %v, want %v", got, want)
	}
}
