package indexer

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

const (
	searchPackHash   = "0123456789abcdef0123456789abcdef01234567"
	searchPackURL    = "https://nyaa.si/view/1100100"
	searchPackTitle  = "[hchcsen] Michiko and Hatchin [BDRip 1080p x264 Hi10P 2xFLAC] (Dual Audio) (Michiko to Hatchin)"
	searchSeasonPick = "[Group] Michiko and Hatchin S01 [1080p]"
	// searchPackSynth is the title the feed synthesizes for the pack, the one
	// a search serves in place of searchPackTitle.
	searchPackSynth = "Michiko and Hatchin S01 1080p BluRay Dual Audio [hchcsen]"
)

// searchPackTorrent is a one-season pack whose tracker title carries no
// season or episode token, the shape of issue 1036.
func searchPackTorrent() seadex.Torrent {
	episodes := make([]int, 0, 22)
	for ep := 1; ep <= 22; ep++ {
		episodes = append(episodes, ep)
	}
	return searchPackTorrentOf(episodes)
}

// searchPackTorrentOf is searchPackTorrent holding only the given episodes.
func searchPackTorrentOf(episodes []int) seadex.Torrent {
	files := make([]seadex.File, 0, len(episodes))
	for _, ep := range episodes {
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
		writeSearchPack(w, r, title, searchPackURL)
	}
}

// writeSearchPack answers one query with one result: the pack under title and
// guid, carrying its hash and page URL.
func writeSearchPack(w http.ResponseWriter, r *http.Request, title, guid string) {
	w.Header().Set("Content-Type", "application/rss+xml")
	dl := "http://" + r.Host + "/download/1100100.torrent"
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><title>nyaa</title>
<item><title>%s</title><guid>%s</guid><comments>%s</comments><size>2200</size><link>%s</link>
<enclosure url="%s" length="2200" type="application/x-bittorrent"/>
<torznab:attr name="category" value="5070"/><torznab:attr name="infohash" value="%s"/><torznab:attr name="seeders" value="3"/></item>
</channel></rss>`, title, guid, searchPackURL, dl, dl, searchPackHash)
}

// seasonLegUpstream answers the season query with season and the query
// without the season with broad; a nil handler answers 400.
func seasonLegUpstream(season, broad http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		leg := broad
		if r.URL.Query().Has("season") {
			leg = season
		}
		if leg == nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		leg(w, r)
	}
}

// packUnder answers with the pack under title and guid.
func packUnder(title, guid string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { writeSearchPack(w, r, title, guid) }
}

// emptyFeed answers with an empty result list.
func emptyFeed(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/rss+xml")
	_, _ = io.WriteString(w, emptyUpstreamFeed)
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

// TestSeasonSearchAlsoQueriesWithoutTheSeason: a season search sends the
// tracker query with its season, as before, and the same query without it,
// which finds a pack whose tracker title names no season; the arr filters the
// merged results by title. A special search (season 0 with an episode) sends
// its one query unchanged.
func TestSeasonSearchAlsoQueriesWithoutTheSeason(t *testing.T) {
	var calls atomic.Int64
	queries := make(chan url.Values, 8)
	ix := twinIndexer(t, searchPackEntries(3080), searchPackInfo, searchPackUpstream(searchPackTitle, &calls, queries), Config{NyaaTorznabURL: "set"})
	got, _ := serveTitles(t, ix, "/nyaa?t=tvsearch&q=Michiko+and+Hatchin&season=1&cat=5070&apikey=k")
	if len(got) != 1 {
		t.Fatalf("season search = %q, want the curated pack once", got)
	}
	sent := drainQueries(queries)
	slices.SortFunc(sent, func(a, b url.Values) int { return strings.Compare(b.Get("season"), a.Get("season")) })
	if len(sent) != 2 || sent[0].Get("season") != "1" || sent[1].Has("season") || sent[1].Get("q") != "Michiko and Hatchin" {
		t.Errorf("tracker queries = %v, want the season query and q alone", sent)
	}
	for _, target := range []string{
		"/nyaa?t=tvsearch&q=Michiko+and+Hatchin&season=1&offset=100&cat=5070&apikey=k",
		"/nyaa?t=tvsearch&q=Michiko+and+Hatchin&season=abc&cat=5070&apikey=k",
	} {
		serveTitles(t, ix, target)
		if sent := drainQueries(queries); len(sent) != 1 {
			t.Errorf("serve(%s) sent %d tracker queries, want only its own", target, len(sent))
		}
	}
	serveTitles(t, ix, "/nyaa?t=tvsearch&q=Michiko+and+Hatchin&season=0&ep=5&cat=5070&apikey=k")
	if sent := drainQueries(queries); len(sent) != 1 || sent[0].Get("season") != "0" || sent[0].Get("ep") != "5" {
		t.Errorf("special search queries = %v, want one query with season 0 and ep 5", sent)
	}
}

func drainQueries(c <-chan url.Values) []url.Values {
	var out []url.Values
	for {
		select {
		case q := <-c:
			out = append(out, q)
		default:
			return out
		}
	}
}

// TestSeasonSearchReportsTheSeasonQueryFailure: when the season query fails
// and the broad one finds nothing curated, the search answers the upstream
// fault the released code gave, not an empty no-match.
func TestSeasonSearchReportsTheSeasonQueryFailure(t *testing.T) {
	ix := twinIndexer(t, searchPackEntries(3080), searchPackInfo, seasonLegUpstream(nil, emptyFeed), Config{NyaaTorznabURL: "set"})
	body, _ := serveRaw(ix, "/nyaa", "t=tvsearch&q=Michiko+and+Hatchin&season=1&cat=5070")
	if !strings.Contains(body, "<error") {
		t.Errorf("season search with a failed season query = %s, want a Torznab error", body)
	}
}

// TestSeasonSearchMergesBothQueries pins how the two queries' results merge:
// a pack only one query finds is served whichever query found it, when the
// other finds nothing or fails; a result both return under one guid is served
// once, with the season query's title; results under distinct guids are both
// served, the season query's first. A failed query's warning names its season,
// so the two can be told apart.
func TestSeasonSearchMergesBothQueries(t *testing.T) {
	const target = "/nyaa?t=tvsearch&q=Michiko+and+Hatchin&season=1&cat=5070&apikey=k"
	tests := map[string]struct {
		season, broad http.HandlerFunc
		want          []string
		failed        []string
	}{
		"only the broad query finds the pack": {season: emptyFeed, broad: packUnder(searchPackTitle, searchPackURL), want: []string{searchPackSynth}},
		"the season query fails":              {broad: packUnder(searchPackTitle, searchPackURL), want: []string{searchPackSynth}, failed: []string{"1"}},
		"the broad query fails":               {season: packUnder(searchSeasonPick, searchPackURL), want: []string{searchSeasonPick}, failed: []string{""}},
		"one guid, two titles": {
			season: packUnder(searchSeasonPick, searchPackURL), broad: packUnder(searchPackTitle, searchPackURL),
			want: []string{searchSeasonPick},
		},
		"distinct guids": {
			season: packUnder(searchSeasonPick, searchPackURL), broad: packUnder(searchPackTitle, "alias-1100100"),
			want: []string{searchSeasonPick, searchPackSynth},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			log, rec := capture.New()
			ix := loggedTwinIndexer(t, searchPackEntries(3080), searchPackInfo, seasonLegUpstream(tt.season, tt.broad), Config{NyaaTorznabURL: "set"}, log)
			if got, body := serveTitles(t, ix, target); !slices.Equal(got, tt.want) {
				t.Errorf("season search = %q, want %q\n%s", got, tt.want, body)
			}
			if got := rec.AttrValuesExact("upstream query failed", capture.AttrName("season")); !slices.Equal(got, tt.failed) {
				t.Errorf("failed query seasons warned = %q, want %q", got, tt.failed)
			}
		})
	}
}

// TestSearchServesTheFeedTitleForATokenlessTrackerTitle: a curated result
// whose tracker title names no season or episode is served under the title
// the feed synthesizes for it, which carries the mapping's season; a tracker
// title naming a season or episodes keeps its own, as does every Radarr
// search, and holders that disagree on the synthesized title leave the
// tracker title.
func TestSearchServesTheFeedTitleForATokenlessTrackerTitle(t *testing.T) {
	torrent, info := searchPackTorrent(), searchPackInfo(0)
	const want = searchPackSynth
	if got := synthesizeTitle(&torrent, &info); got != want {
		t.Fatalf("fixture: synthesized title = %q, want %q", got, want)
	}
	const target = "/nyaa?t=search&q=Michiko+and+Hatchin&cat=5070&apikey=k"
	var calls atomic.Int64

	ix := twinIndexer(t, searchPackEntries(3080), searchPackInfo, searchPackUpstream(searchPackTitle, &calls, nil), Config{NyaaTorznabURL: "set"})
	if got, _ := serveTitles(t, ix, target); len(got) != 1 || got[0] != want {
		t.Errorf("tokenless tracker title served as %q, want [%q]", got, want)
	}

	if got, _ := serveTitles(t, ix, "/nyaa?t=search&q=Michiko+and+Hatchin&cat=2000&apikey=k"); len(got) != 1 || got[0] != searchPackTitle {
		t.Errorf("Radarr search served %q, want the tracker title [%q]", got, searchPackTitle)
	}

	for _, kept := range []string{
		searchSeasonPick,
		"[Group] Michiko and Hatchin - 01~13 [1080p]",
		"[Group] Michiko and Hatchin - S01 05 [1080p]",
		"[Group] Michiko and Hatchin Season 1 [1080p]",
		"[Group] Michiko and Hatchin 1x05 [1080p]",
		// Cour batches Sonarr reads as absolute episode runs.
		"[Group] Michiko and Hatchin - 01-12 [1080p]",
		"[Group] Michiko and Hatchin EP01-12 [1080p]",
		"Michiko and Hatchin EP01-12 [1080p]",
		"[Group] Michiko and Hatchin - 01 ~ 12 [1080p]",
		// A season and an episode Sonarr reads apart.
		"Michiko and Hatchin.S01.E02.1080p.WEB-DL-GRP",
		"Michiko and Hatchin - S01 - E02 [1080p]",
		"Michiko and Hatchin S01.Ep.02 [1080p]",
		"Michiko and Hatchin.Season.1.Episode.2.1080p",
		// One absolute episode, bare and bracketed.
		"[Group] Michiko and Hatchin - 07 [1080p]",
		"[Group] Michiko and Hatchin [07] [1080p]",
	} {
		ix = twinIndexer(t, searchPackEntries(3080), searchPackInfo, searchPackUpstream(kept, &calls, nil), Config{NyaaTorznabURL: "set"})
		if got, _ := serveTitles(t, ix, target); len(got) != 1 || got[0] != kept {
			t.Errorf("tracker title naming a season or episodes served as %q, want [%q]", got, kept)
		}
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

// TestSwapTitleIsBounded: a synthesized title over the persisted field cap
// is never stored, so the search render serves what a reload would.
func TestSwapTitleIsBounded(t *testing.T) {
	torrent, info := searchPackTorrent(), searchPackInfo(0)
	info.Title = strings.Repeat("a", maxPersistedFieldBytes)
	if got := testCheck(t).swapTitle(&torrent, &info); got != "" {
		t.Errorf("swapTitle over the cap = %d bytes, want none", len(got))
	}
}

// TestPartialPackInsideOneMappedSeasonReadsAsTheSeason pins the known limit
// decisions.md feed-synthesize-missing-season-token accepts, in RSS and search
// alike: a tokenless pack the mapping places inside one season is labeled with
// that season, which Sonarr reads as the whole season, though the pack holds
// one cour of it or misses an episode inside its span.
func TestPartialPackInsideOneMappedSeasonReadsAsTheSeason(t *testing.T) {
	info := func(int) EntryInfo {
		return EntryInfo{
			Title: "Michiko and Hatchin", TvdbID: 83475, Kind: KindSeries,
			Seasons: []SeasonRange{{Season: 1, First: 1, Last: 22}},
		}
	}
	// The title the whole season's pack gets.
	const want = searchPackSynth
	for name, episodes := range map[string][]int{
		"one cour of the season":       {1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12},
		"an episode missing inside it": {1, 2, 3, 4, 5, 7, 8, 9, 10, 11, 12},
	} {
		t.Run(name, func(t *testing.T) {
			torrent, meta := searchPackTorrentOf(episodes), info(0)
			if got := synthesizeTitle(&torrent, &meta); got != want {
				t.Errorf("RSS title = %q, want %q", got, want)
			}
			entries := []seadex.Entry{{AniListID: 3080, Torrents: []seadex.Torrent{torrent}}}
			var calls atomic.Int64
			ix := twinIndexer(t, entries, info, searchPackUpstream(searchPackTitle, &calls, nil), Config{NyaaTorznabURL: "set"})
			if got, _ := serveTitles(t, ix, "/nyaa?t=tvsearch&q=Michiko+and+Hatchin&season=1&cat=5070&apikey=k"); !slices.Equal(got, []string{want}) {
				t.Errorf("season search = %q, want [%q]", got, want)
			}
		})
	}
}
