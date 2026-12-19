package indexer

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// The pack of issue 1036: its info hash, page URL and tracker title.
const (
	searchPackHash  = "0123456789abcdef0123456789abcdef01234567"
	searchPackURL   = "https://nyaa.si/view/1100100"
	searchPackTitle = "[hchcsen] Michiko and Hatchin [BDRip 1080p x264 Hi10P 2xFLAC] (Dual Audio) (Michiko to Hatchin)"
)

// The season search for that pack: a release its season query finds, the
// request, and the event a failed second query logs.
const (
	searchSeasonPick = "[Group] Michiko and Hatchin S01 [1080p]"
	searchSeason     = "/nyaa?t=tvsearch&q=Michiko+and+Hatchin&season=1&cat=5070&apikey=k"
	broadFailedMsg   = "indexer.second_query.failed"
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
	writePackPage(w, packResult{title, guid, "http://" + r.Host + "/download/1100100.torrent"})
}

// packResult is one result listing the pack: its tracker title, its guid and
// its download URL.
type packResult struct{ title, guid, download string }

// writePackPage answers one query with a page of results, each the pack with
// its hash and page URL.
func writePackPage(w http.ResponseWriter, results ...packResult) {
	w.Header().Set("Content-Type", "application/rss+xml")
	var b strings.Builder
	for _, r := range results {
		fmt.Fprintf(&b, `<item><title>%s</title><guid>%s</guid><comments>%s</comments><size>2200</size><link>%s</link>
<enclosure url="%s" length="2200" type="application/x-bittorrent"/>
<torznab:attr name="category" value="5070"/><torznab:attr name="infohash" value="%s"/><torznab:attr name="seeders" value="3"/></item>
`, r.title, r.guid, searchPackURL, r.download, r.download, searchPackHash)
	}
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><title>nyaa</title>
%s</channel></rss>`, b.String())
}

// seasonLegUpstream answers the season query with season and the query
// without the season with broad, counting the latter in broadCalls; a nil
// handler answers 503, a status the upstream retries.
func seasonLegUpstream(season, broad http.HandlerFunc, broadCalls *atomic.Int64) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		leg := season
		if !r.URL.Query().Has("season") {
			leg = broad
			broadCalls.Add(1)
		}
		if leg == nil {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		leg(w, r)
	}
}

func packUnder(title, guid string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { writeSearchPack(w, r, title, guid) }
}

func emptyFeed(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/rss+xml")
	_, _ = io.WriteString(w, emptyUpstreamFeed)
}

// TestSearchTermsWithoutQueryTextAreNotTheFeed: a request carrying an id,
// a season, an episode, a year or a genre but no query text, a special asked
// by id and episode included, is a search with nothing to send a tracker, so
// it gets no feed items and queries no tracker; the RSS check itself still
// gets the journaled release, and so does one whose search terms are all
// blank.
func TestSearchTermsWithoutQueryTextAreNotTheFeed(t *testing.T) {
	var calls atomic.Int64
	ix := twinIndexer(t, searchPackEntries(3080), searchPackInfo, searchPackUpstream(searchPackTitle, &calls, nil), Config{NyaaTorznabURL: "set"})
	for _, target := range []string{
		"/nyaa?t=tvsearch&tvdbid=83475&season=1&apikey=k",
		"/nyaa?t=tvsearch&tvdbid=83475&season=00&ep=4&apikey=k",
		"/nyaa?t=tvsearch&tvdbid=&tvdbid=83475&apikey=k",
		"/nyaa?t=movie&year=2008&cat=2000&apikey=k",
		// Each term of the Torznab and Newznab search params on its own.
		"/nyaa?t=tvsearch&season=1&apikey=k",
		"/nyaa?t=search&ep=5&apikey=k",
		"/nyaa?t=tvsearch&tvdbid=83475&apikey=k",
		"/nyaa?t=tvsearch&tvmazeid=1&apikey=k",
		"/nyaa?t=tvsearch&rid=1&apikey=k",
		"/nyaa?t=movie&imdbid=tt0000001&apikey=k",
		"/nyaa?t=movie&tmdbid=1&apikey=k",
		"/nyaa?t=movie&traktid=1&apikey=k",
		"/nyaa?t=movie&doubanid=1&apikey=k",
		"/nyaa?t=movie&year=2008&apikey=k",
		"/nyaa?t=search&genre=Anime&apikey=k",
	} {
		if got, _ := serveTitles(t, ix, target); len(got) != 0 {
			t.Errorf("serve(%s) = %q, want no items", target, got)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("tracker queried %d times, want 0", n)
	}
	for _, target := range []string{
		"/nyaa?t=tvsearch&cat=5070&apikey=k",
		"/nyaa?t=tvsearch&cat=5070&q=&season=+&ep=%09&tvdbid=&tvmazeid=+&rid=&imdbid=&tmdbid=+&traktid=&doubanid=&year=%20&genre=&apikey=k",
	} {
		_, body := serveTitles(t, ix, target)
		items, err := parseTorznab([]byte(body))
		if err != nil || len(items) != 1 || items[0].GUID != searchPackURL {
			t.Errorf("RSS check %s = %d items (%v), want the journaled release %s:\n%s", target, len(items), err, searchPackURL, body)
		}
	}
}

// TestABPasskeyErrorCoversOnlyTheFeed: on an AnimeBytes scope with no
// passkey, the RSS check answers the passkey error, while an id search with
// no query text is a search and answers an empty feed without a tracker
// query.
func TestABPasskeyErrorCoversOnlyTheFeed(t *testing.T) {
	var calls atomic.Int64
	ix := twinIndexer(t, searchPackEntries(3080), searchPackInfo, searchPackUpstream(searchPackTitle, &calls, nil), Config{ABTorznabURL: "set"})
	body, code := serveRaw(ix, "/ab", "t=tvsearch&cat=5070")
	if code != http.StatusOK || !strings.Contains(body, "<error") || !strings.Contains(body, "passkey") {
		t.Errorf("/ab RSS check without a passkey = %d %s, want the Torznab passkey error", code, body)
	}
	body, code = serveRaw(ix, "/ab", "t=tvsearch&tvdbid=83475")
	items, err := parseTorznab([]byte(body))
	if code != http.StatusOK || err != nil || len(items) != 0 || !strings.Contains(body, "<channel>") {
		t.Errorf("/ab id search without a passkey = %d (%d items, %v) %s, want an empty feed", code, len(items), err, body)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("tracker queried %d times, want 0", n)
	}
}

// TestSeasonSearchAlsoQueriesWithoutTheSeason: a season search sends the
// tracker query with its season, as before, and then the same query without
// it, which finds a pack whose tracker title names no season. A later page, a
// season that is not a number and a special search (season 0 with an
// episode) send their one query unchanged.
func TestSeasonSearchAlsoQueriesWithoutTheSeason(t *testing.T) {
	var calls atomic.Int64
	queries := make(chan url.Values, 8)
	ix := twinIndexer(t, searchPackEntries(3080), searchPackInfo, searchPackUpstream(searchPackTitle, &calls, queries), Config{NyaaTorznabURL: "set"})
	forwarded := func(pairs ...string) url.Values {
		v := url.Values{"t": {"tvsearch"}, "q": {"Michiko and Hatchin"}, "cat": {"5070"}, "limit": {"1000"}}
		for i := 0; i+1 < len(pairs); i += 2 {
			v.Set(pairs[i], pairs[i+1])
		}
		return v
	}
	sameQuery := func(a, b url.Values) bool { return maps.EqualFunc(a, b, slices.Equal[[]string]) }
	tests := []struct {
		target string
		want   []url.Values
	}{
		{searchSeason, []url.Values{forwarded("season", "1"), forwarded()}},
		{
			"/nyaa?t=tvsearch&q=Michiko+and+Hatchin&season=1&offset=100&cat=5070&apikey=k",
			[]url.Values{forwarded("season", "1", "offset", "100")},
		},
		{
			"/nyaa?t=tvsearch&q=Michiko+and+Hatchin&season=abc&cat=5070&apikey=k",
			[]url.Values{forwarded("season", "abc")},
		},
		{
			"/nyaa?t=tvsearch&q=Michiko+and+Hatchin&season=0&ep=5&cat=5070&apikey=k",
			[]url.Values{forwarded("season", "0", "ep", "5")},
		},
		{
			"/nyaa?t=search&q=Michiko+and+Hatchin&season=1&ep=5&cat=5070&apikey=k",
			[]url.Values{forwarded("t", "search", "season", "1", "ep", "5")},
		},
	}
	for _, tt := range tests {
		serveTitles(t, ix, tt.target)
		if sent := drainQueries(queries); !slices.EqualFunc(sent, tt.want, sameQuery) {
			t.Errorf("serve(%s) sent tracker queries %v, want %v in that order", tt.target, sent, tt.want)
		}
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

// TestSeasonSearchReportsTheSeasonQueryFailure: when the season query fails,
// the search answers the upstream fault it gave before, and the query without
// the season is not sent to a tracker that is failing.
func TestSeasonSearchReportsTheSeasonQueryFailure(t *testing.T) {
	var broadCalls atomic.Int64
	ix := twinIndexer(t, searchPackEntries(3080), searchPackInfo, seasonLegUpstream(nil, packUnder(searchPackTitle, searchPackURL), &broadCalls), Config{NyaaTorznabURL: "set"})
	body, _ := serveRaw(ix, "/nyaa", "t=tvsearch&q=Michiko+and+Hatchin&season=1&cat=5070")
	if !strings.Contains(body, "<error") {
		t.Errorf("season search with a failed season query = %s, want a Torznab error", body)
	}
	if n := broadCalls.Load(); n != 0 {
		t.Errorf("query without the season sent %d times after the season query failed, want 0", n)
	}
}

// TestBroadQuerySkippedWithoutTime: the query without the season is optional
// work, so it is not sent when the season query took longer than one attempt
// may, nor when less than minBroadTime of the reply budget is left, and is
// sent otherwise.
func TestBroadQuerySkippedWithoutTime(t *testing.T) {
	var calls atomic.Int64
	ix := twinIndexer(t, searchPackEntries(3080), searchPackInfo, searchPackUpstream(searchPackTitle, &calls, nil), Config{NyaaTorznabURL: "set"})
	u := upstreamForScope(ix.upstreams, upstreamNyaa)
	broad := broadParams(mustQuery(t, "t=tvsearch&q=Michiko+and+Hatchin&season=1"))
	if got := ix.broadResults(t.Context(), u, broad, time.Now().Add(-upstreamAttemptTimeout-time.Second)); got != nil || calls.Load() != 0 {
		t.Errorf("after a slow season query got %d items from %d queries, want none sent", len(got), calls.Load())
	}
	if got := ix.broadResults(t.Context(), u, broad, time.Now()); len(got) != 1 || calls.Load() != 1 {
		t.Errorf("after a quick season query got %d items from %d queries, want 1 from 1", len(got), calls.Load())
	}
	short, cancel := context.WithDeadline(t.Context(), time.Now().Add(minBroadTime-time.Second))
	defer cancel()
	if got := ix.broadResults(short, u, broad, time.Now()); got != nil || calls.Load() != 1 {
		t.Errorf("with less than minBroadTime left got %d items from %d queries, want none sent", len(got), calls.Load()-1)
	}
}
