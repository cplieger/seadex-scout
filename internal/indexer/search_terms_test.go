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

	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/slogx/capture"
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
		"only the broad query finds the pack": {season: emptyFeed, broad: packUnder(searchPackTitle, searchPackURL), want: []string{searchPackTitle}},
		"the season query fails":              {broad: packUnder(searchPackTitle, searchPackURL), want: []string{searchPackTitle}, failed: []string{"1"}},
		"the broad query fails":               {season: packUnder(searchSeasonPick, searchPackURL), want: []string{searchSeasonPick}, failed: []string{""}},
		"one guid, two titles": {
			season: packUnder(searchSeasonPick, searchPackURL), broad: packUnder(searchPackTitle, searchPackURL),
			want: []string{searchSeasonPick},
		},
		"distinct guids": {
			season: packUnder(searchSeasonPick, searchPackURL), broad: packUnder(searchPackTitle, "alias-1100100"),
			want: []string{searchSeasonPick, searchPackTitle},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			log, rec := capture.New()
			ix := loggedTwinIndexer(t, searchPackEntries(3080), searchPackInfo, seasonLegUpstream(tt.season, tt.broad), Config{NyaaTorznabURL: "set"}, log)
			if got, body := serveTitles(t, ix, target); !slices.Equal(got, tt.want) {
				t.Errorf("season search = %q, want %q\n%s", got, tt.want, body)
			}
			if got := rec.AttrValuesExact("upstream query failed", "season"); !slices.Equal(got, tt.failed) {
				t.Errorf("failed query seasons warned = %q, want %q", got, tt.failed)
			}
		})
	}
}
