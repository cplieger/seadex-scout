package indexer

import (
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
	"github.com/cplieger/slogx/capture"
)

const (
	searchPackHash   = "0123456789abcdef0123456789abcdef01234567"
	searchPackURL    = "https://nyaa.si/view/1100100"
	searchPackTitle  = "[hchcsen] Michiko and Hatchin [BDRip 1080p x264 Hi10P 2xFLAC] (Dual Audio) (Michiko to Hatchin)"
	searchSeasonPick = "[Group] Michiko and Hatchin S01 [1080p]"
	searchSeason     = "/nyaa?t=tvsearch&q=Michiko+and+Hatchin&season=1&cat=5070&apikey=k"
	broadFailedMsg   = "upstream query without the season failed; serving the season query's results"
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
// a season, an episode or a year but no query text, a special asked by id and
// episode included, is a search the caps do not offer, so it gets no feed
// items and queries no tracker; the RSS check itself still gets the journaled
// release.
func TestSearchTermsWithoutQueryTextAreNotTheFeed(t *testing.T) {
	var calls atomic.Int64
	ix := twinIndexer(t, searchPackEntries(3080), searchPackInfo, searchPackUpstream(searchPackTitle, &calls, nil), Config{NyaaTorznabURL: "set"})
	for _, target := range []string{
		"/nyaa?t=tvsearch&tvdbid=83475&apikey=k",
		"/nyaa?t=tvsearch&tvdbid=83475&season=1&apikey=k",
		"/nyaa?t=tvsearch&tvdbid=83475&season=00&ep=4&apikey=k",
		"/nyaa?t=tvsearch&season=1&apikey=k",
		"/nyaa?t=search&ep=5&apikey=k",
		"/nyaa?t=movie&imdbid=tt0000001&apikey=k",
		"/nyaa?t=movie&year=2008&cat=2000&apikey=k",
	} {
		if got, _ := serveTitles(t, ix, target); len(got) != 0 {
			t.Errorf("serve(%s) = %q, want no items", target, got)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("tracker queried %d times, want 0", n)
	}
	_, body := serveTitles(t, ix, "/nyaa?t=tvsearch&cat=5070&apikey=k")
	items, err := parseTorznab([]byte(body))
	if err != nil || len(items) != 1 || items[0].GUID != searchPackURL {
		t.Errorf("RSS check = %d items (%v), want the journaled release %s:\n%s", len(items), err, searchPackURL, body)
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
	if code != http.StatusOK || strings.Contains(body, "<error") || strings.Contains(body, "<item>") {
		t.Errorf("/ab id search without a passkey = %d %s, want an empty feed", code, body)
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

// TestSeasonSearchMergesBothQueries pins how the two queries' results merge:
// a pack only the query without the season finds is served; that query's
// failure costs only its own results, after one attempt, and is warned once; a
// result both return under one guid is served once, with the season query's
// title; results under distinct guids are both served, the season query's
// first. The request line's raw count sums both pages.
func TestSeasonSearchMergesBothQueries(t *testing.T) {
	const aliasGUID = searchPackURL + "?alias=1"
	tests := map[string]struct {
		season, broad http.HandlerFunc
		want, guids   []string
		warned        int
		fetched       string
	}{
		"only the query without the season finds the pack": {
			season: emptyFeed, broad: packUnder(searchPackTitle, searchPackURL),
			want: []string{searchPackTitle}, guids: []string{searchPackURL}, fetched: "1",
		},
		"the season query finds nothing and the other fails": {
			season: emptyFeed, want: []string{}, guids: []string{}, warned: 1, fetched: "0",
		},
		"the query without the season fails": {
			season: packUnder(searchSeasonPick, searchPackURL),
			want:   []string{searchSeasonPick}, guids: []string{searchPackURL}, warned: 1, fetched: "1",
		},
		"one guid, two titles": {
			season: packUnder(searchSeasonPick, searchPackURL), broad: packUnder(searchPackTitle, searchPackURL),
			want: []string{searchSeasonPick}, guids: []string{searchPackURL}, fetched: "2",
		},
		"distinct guids": {
			season: packUnder(searchSeasonPick, searchPackURL), broad: packUnder(searchPackTitle, aliasGUID),
			want: []string{searchSeasonPick, searchPackTitle}, guids: []string{searchPackURL, aliasGUID}, fetched: "2",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var broadCalls atomic.Int64
			log, rec := capture.New()
			ix := loggedTwinIndexer(t, searchPackEntries(3080), searchPackInfo, seasonLegUpstream(tt.season, tt.broad, &broadCalls), Config{NyaaTorznabURL: "set"}, log)
			got, body := serveTitles(t, ix, searchSeason)
			if !slices.Equal(got, tt.want) || strings.Contains(body, "<error") {
				t.Errorf("season search = %q, want %q and no error\n%s", got, tt.want, body)
			}
			items, err := parseTorznab([]byte(body))
			if err != nil {
				t.Fatalf("parseTorznab: %v", err)
			}
			guids := make([]string, 0, len(items))
			for i := range items {
				guids = append(guids, items[i].GUID)
			}
			if !slices.Equal(guids, tt.guids) {
				t.Errorf("served guids = %q, want %q", guids, tt.guids)
			}
			if n := broadCalls.Load(); n != 1 {
				t.Errorf("query without the season sent %d times, want 1", n)
			}
			if n := rec.CountExact(broadFailedMsg); n != tt.warned {
				t.Errorf("warned %d times that the query without the season failed, want %d", n, tt.warned)
			}
			if got, _ := rec.AttrValueExact("indexer request", "upstream_fetched"); got != tt.fetched {
				t.Errorf("request line upstream_fetched = %q, want %q", got, tt.fetched)
			}
		})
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
	restore := searchReplyBudget
	searchReplyBudget = minBroadTime
	t.Cleanup(func() { searchReplyBudget = restore })
	if got := ix.broadResults(t.Context(), u, broad, time.Now()); got != nil || calls.Load() != 1 {
		t.Errorf("with less than minBroadTime left got %d items from %d queries, want none sent", len(got), calls.Load()-1)
	}
}

// TestSeasonSearchCutsTheSecondQueryAtTheReplyBudget: a second query that
// stalls is cut when the reply budget runs out, so the season query's results
// still reach the arr in time, and the cut is warned once.
func TestSeasonSearchCutsTheSecondQueryAtTheReplyBudget(t *testing.T) {
	restoreBudget, restoreMin := searchReplyBudget, minBroadTime
	searchReplyBudget, minBroadTime = 300*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { searchReplyBudget, minBroadTime = restoreBudget, restoreMin })
	stall := func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
		emptyFeed(w, r)
	}
	var broadCalls atomic.Int64
	log, rec := capture.New()
	ix := loggedTwinIndexer(t, searchPackEntries(3080), searchPackInfo, seasonLegUpstream(packUnder(searchSeasonPick, searchPackURL), stall, &broadCalls), Config{NyaaTorznabURL: "set"}, log)
	began := time.Now()
	got, body := serveTitles(t, ix, searchSeason)
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("season search took %v with a stalled second query, want it cut at the 300ms budget", took)
	}
	if !slices.Equal(got, []string{searchSeasonPick}) || strings.Contains(body, "<error") {
		t.Errorf("season search = %q, want the season query's result and no error\n%s", got, body)
	}
	if n := broadCalls.Load(); n != 1 {
		t.Errorf("query without the season sent %d times, want 1", n)
	}
	if n := rec.CountExact(broadFailedMsg); n != 1 {
		t.Errorf("warned %d times that the query without the season was cut, want 1", n)
	}
}
