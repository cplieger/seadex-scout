package indexer

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

const (
	searchPackHash   = "0123456789abcdef0123456789abcdef01234567"
	searchPackURL    = "https://nyaa.si/view/1100100"
	searchPackTitle  = "[hchcsen] Michiko and Hatchin [BDRip 1080p x264 Hi10P 2xFLAC] (Dual Audio) (Michiko to Hatchin)"
	searchSeasonPick = "[Group] Michiko and Hatchin S01 [1080p]"
)

// searchPackTorrent is a one-season pack whose tracker title carries no
// season or episode token, the shape of issue 1036.
func searchPackTorrent() seadex.Torrent {
	files := make([]seadex.File, 0, 22)
	for ep := 1; ep <= 22; ep++ {
		files = append(files, seadex.File{Length: 100, Name: fmt.Sprintf("[hchcsen] Michiko and Hatchin - %02d [BDRip 1080p x264 Hi10P 2xFLAC].mkv", ep)})
	}
	return seadex.Torrent{
		Tracker: "Nyaa", URL: searchPackURL, InfoHash: searchPackHash, IsBest: true,
		ReleaseGroup: "hchcsen", DualAudio: true, Files: files,
	}
}

func searchPackInfo(int) EntryInfo {
	return EntryInfo{
		Title: "Michiko and Hatchin", TvdbID: 83475, Kind: KindSeries, Season: 1, SeasonKnown: true,
		Seasons: []SeasonRange{{Season: 1, First: 1, Last: 22}},
	}
}

func searchPackEntries(alIDs ...int) []seadex.Entry {
	out := make([]seadex.Entry, 0, len(alIDs))
	for _, id := range alIDs {
		out = append(out, seadex.Entry{AniListID: id, Torrents: []seadex.Torrent{searchPackTorrent()}})
	}
	return out
}

// searchPackUpstream answers every query with one result: the pack under
// title, carrying its hash and page URL, and records each query it got.
func searchPackUpstream(title string, calls *atomic.Int64, queries chan<- url.Values) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if queries != nil {
			select {
			case queries <- r.URL.Query():
			default:
			}
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		dl := "http://" + r.Host + "/download/1100100.torrent"
		_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><title>nyaa</title>
<item><title>%s</title><guid>%s</guid><comments>%s</comments><size>2200</size><link>%s</link>
<enclosure url="%s" length="2200" type="application/x-bittorrent"/>
<torznab:attr name="category" value="5070"/><torznab:attr name="infohash" value="%s"/><torznab:attr name="seeders" value="3"/></item>
</channel></rss>`, title, searchPackURL, searchPackURL, dl, dl, searchPackHash)
	}
}

// TestSearchTermsWithoutQueryTextAreNotTheFeed: a request carrying an id,
// a season or an episode but no query text is a search the caps do not
// offer, so it gets no feed items and queries no tracker; the RSS check
// itself still gets the feed.
func TestSearchTermsWithoutQueryTextAreNotTheFeed(t *testing.T) {
	var calls atomic.Int64
	ix := twinIndexer(t, searchPackEntries(3080), searchPackInfo, searchPackUpstream(searchPackTitle, &calls, nil), Config{NyaaTorznabURL: "set"})
	for _, target := range []string{
		"/nyaa?t=tvsearch&tvdbid=83475&apikey=k",
		"/nyaa?t=tvsearch&tvdbid=83475&season=1&apikey=k",
		"/nyaa?t=tvsearch&season=1&apikey=k",
		"/nyaa?t=movie&imdbid=tt0000001&apikey=k",
	} {
		if got, _ := serveTitles(t, ix, target); len(got) != 0 {
			t.Errorf("serve(%s) = %q, want no items", target, got)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("tracker queried %d times, want 0", n)
	}
	if got, _ := serveTitles(t, ix, "/nyaa?t=tvsearch&cat=5070&apikey=k"); len(got) != 1 {
		t.Errorf("RSS check = %q, want the one journaled release", got)
	}
}

// TestSearchDoesNotForwardSeasonOrEpisode: a season search queries the
// tracker with the query text alone, since a pack's tracker title often
// carries no season token; the arr filters the results by their titles.
func TestSearchDoesNotForwardSeasonOrEpisode(t *testing.T) {
	var calls atomic.Int64
	queries := make(chan url.Values, 1)
	ix := twinIndexer(t, searchPackEntries(3080), searchPackInfo, searchPackUpstream(searchPackTitle, &calls, queries), Config{NyaaTorznabURL: "set"})
	got, _ := serveTitles(t, ix, "/nyaa?t=tvsearch&q=Michiko+and+Hatchin&season=1&cat=5070&apikey=k")
	if len(got) != 1 {
		t.Fatalf("season search = %q, want the curated pack", got)
	}
	q := <-queries
	if q.Get("season") != "" || q.Get("ep") != "" || q.Get("q") != "Michiko and Hatchin" {
		t.Errorf("tracker query = %v, want q alone, no season or ep", q)
	}
}

// TestSearchServesTheFeedTitleForATokenlessTrackerTitle: a curated result
// whose tracker title names no season or episode is served under the title
// the feed synthesizes for it, which carries the mapping's season; a tracker
// title with a token keeps its own, and holders that disagree on the
// synthesized title leave the tracker title.
func TestSearchServesTheFeedTitleForATokenlessTrackerTitle(t *testing.T) {
	torrent, info := searchPackTorrent(), searchPackInfo(0)
	want := synthesizeTitle(&torrent, &info)
	if !strings.Contains(want, "S01") {
		t.Fatalf("fixture: synthesized title %q carries no S01", want)
	}
	const target = "/nyaa?t=search&q=Michiko+and+Hatchin&cat=5070&apikey=k"
	var calls atomic.Int64

	ix := twinIndexer(t, searchPackEntries(3080), searchPackInfo, searchPackUpstream(searchPackTitle, &calls, nil), Config{NyaaTorznabURL: "set"})
	if got, _ := serveTitles(t, ix, target); len(got) != 1 || got[0] != want {
		t.Errorf("tokenless tracker title served as %q, want [%q]", got, want)
	}

	ix = twinIndexer(t, searchPackEntries(3080), searchPackInfo, searchPackUpstream(searchSeasonPick, &calls, nil), Config{NyaaTorznabURL: "set"})
	if got, _ := serveTitles(t, ix, target); len(got) != 1 || got[0] != searchSeasonPick {
		t.Errorf("tracker title with a season token served as %q, want [%q]", got, searchSeasonPick)
	}

	disagree := func(alID int) EntryInfo {
		e := searchPackInfo(alID)
		if alID == 3081 {
			e.Title = "Michiko to Hatchin"
		}
		return e
	}
	ix = twinIndexer(t, searchPackEntries(3080, 3081), disagree, searchPackUpstream(searchPackTitle, &calls, nil), Config{NyaaTorznabURL: "set"})
	if got, _ := serveTitles(t, ix, target); len(got) != 1 || got[0] != searchPackTitle {
		t.Errorf("contested synthesized title served as %q, want the tracker title [%q]", got, searchPackTitle)
	}
}
