package indexer

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

const (
	searchPackHash  = "0123456789abcdef0123456789abcdef01234567"
	searchPackURL   = "https://nyaa.si/view/1100100"
	searchPackTitle = "[hchcsen] Michiko and Hatchin [BDRip 1080p x264 Hi10P 2xFLAC] (Dual Audio) (Michiko to Hatchin)"
)

const (
	searchSeasonPick = "[Group] Michiko and Hatchin S01 [1080p]"
	searchSeason     = "/nyaa?t=tvsearch&q=Michiko+and+Hatchin&season=1&cat=5070&apikey=k"
	broadFailedMsg   = "indexer.second_query.failed"
	// searchPackSynth is the title the feed synthesizes for the pack, the one
	// a search serves in place of searchPackTitle.
	searchPackSynth = "Michiko and Hatchin S01 1080p BluRay x264 10bit FLAC Dual Audio [hchcsen]"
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

// TestSearchTermsWithoutQueryTextAreNotTheFeed: a request with a non-blank
// search term (an id, a season, an episode, a year or a genre) is a search,
// even with no query text, a special asked by id and episode included; with
// no query text it queries no tracker, and this curation answers none of
// them. A request whose search terms are all absent or blank is the RSS
// check and gets the journaled release, also without a tracker query.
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
	for _, query := range []string{
		"t=tvsearch&cat=5070",
		"t=tvsearch&cat=5070&q=&season=+&ep=%09&tvdbid=&tvmazeid=+&rid=&imdbid=&tmdbid=+&traktid=&doubanid=&year=%20&genre=",
	} {
		body, code := serveRaw(ix, "/nyaa", query)
		items, err := parseTorznab([]byte(body))
		if code != http.StatusOK || err != nil || len(items) != 1 || items[0].GUID != searchPackURL {
			t.Errorf("RSS check %s = %d, %d items (%v), want the journaled release %s:\n%s", query, code, len(items), err, searchPackURL, body)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("tracker queried %d times, want 0", n)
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
	var feed struct {
		XMLName xml.Name `xml:"rss"`
		Channel *struct {
			Items []struct{} `xml:"item"`
		} `xml:"channel"`
	}
	err := xml.Unmarshal([]byte(body), &feed)
	if code != http.StatusOK || err != nil || feed.Channel == nil || len(feed.Channel.Items) != 0 {
		t.Errorf("/ab id search without a passkey = %d (%v) %s, want an RSS channel with no items", code, err, body)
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

// TestSearchServesTheFeedTitle: a curated result is served to Sonarr under the
// title the feed synthesizes for it, which carries the mapping's season,
// whatever season or episodes its tracker title names or leaves out; a Radarr
// search keeps the tracker's, and so do holders that disagree on the
// synthesized title.
func TestSearchServesTheFeedTitle(t *testing.T) {
	torrent, info := searchPackTorrent(), searchPackInfo(0)
	const want = searchPackSynth
	if got := synthesizeTitle(&torrent, &info, true); got != want {
		t.Fatalf("fixture: synthesized title = %q, want %q", got, want)
	}
	const target = "/nyaa?t=search&q=Michiko+and+Hatchin&cat=5070&apikey=k"
	var calls atomic.Int64
	for _, tracker := range []string{
		searchPackTitle, searchSeasonPick,
		"[Group] Michiko and Hatchin - 01~13 [1080p]",
		"[Group] Michiko and Hatchin Season 2 [1080p]",
		"Michiko and Hatchin - S01 - E02 [1080p]",
		"[Group] Michiko and Hatchin - 07 [1080p]",
	} {
		ix := twinIndexer(t, searchPackEntries(3080), searchPackInfo, searchPackUpstream(tracker, &calls, nil), Config{NyaaTorznabURL: "set"})
		if got, _ := serveTitles(t, ix, target); !slices.Equal(got, []string{want}) {
			t.Errorf("tracker title %q served as %q, want [%q]", tracker, got, want)
		}
		if got, _ := serveTitles(t, ix, "/nyaa?t=search&q=Michiko+and+Hatchin&cat=2000&apikey=k"); !slices.Equal(got, []string{tracker}) {
			t.Errorf("Radarr search served %q, want the tracker title [%q]", got, tracker)
		}
	}

	disagree := func(alID int) EntryInfo {
		e := searchPackInfo(alID)
		if alID == 3081 {
			e.Title = "Michiko to Hatchin"
		}
		return e
	}
	ix := twinIndexer(t, searchPackEntries(3080, 3081), disagree, searchPackUpstream(searchPackTitle, &calls, nil), Config{NyaaTorznabURL: "set"})
	if got, _ := serveTitles(t, ix, target); !slices.Equal(got, []string{searchPackTitle}) {
		t.Errorf("contested synthesized title served as %q, want the tracker title [%q]", got, searchPackTitle)
	}
}

// TestSearchReplacesATitleReadByTheShowsNumber: Sonarr would read the tracker's
// title of "Mob Psycho 100 III" as episode 100 of "Mob Psycho", and gets the
// title the feed builds; Radarr gets the tracker's.
func TestSearchReplacesATitleReadByTheShowsNumber(t *testing.T) {
	const tracker, built = "[hchcsen] Mob Psycho 100 III (BD 1080p HEVC FLAC)", "Mob Psycho 100 S03 1080p BluRay x264 10bit FLAC Dual Audio [hchcsen]"
	info := func(alID int) EntryInfo {
		e := searchPackInfo(alID)
		e.Title, e.Season = "Mob Psycho 100", 3
		e.Seasons = []SeasonRange{{Season: 3, First: 1, Last: 22}}
		return e
	}
	var calls atomic.Int64
	ix := twinIndexer(t, searchPackEntries(3080), info, searchPackUpstream(tracker, &calls, nil), Config{NyaaTorznabURL: "set"})
	for query, want := range map[string]string{
		"t=tvsearch&q=Mob+Psycho+100&season=3&cat=5070": built,
		"t=search&q=Mob+Psycho+100&cat=2000":            tracker,
	} {
		if got, _ := serveTitles(t, ix, "/nyaa?"+query+"&apikey=k"); !slices.Equal(got, []string{want}) {
			t.Errorf("%s is served %q, want [%q]", query, got, want)
		}
	}
}

// TestTheFeedTakesNoEpisodeFromTheShowsName is the same rule for the RSS
// feed: the full pass takes the quality from the tracker's title and keeps its own, and the
// next quick pass corrects an item an earlier build stored under it.
func TestTheFeedTakesNoEpisodeFromTheShowsName(t *testing.T) {
	const tracker, built = "[DIY] Mob Psycho 100 III (BD 1080p HEVC FLAC) [Dual-Audio]", "Mob Psycho 100 S03 1080p BluRay x265 FLAC [DIY]"
	_, srv := newHarvestMock(func(int) string { return torznabBody(torznabItem(tracker, "https://nyaa.si/view/500")) })
	defer srv.Close()
	entries := []seadex.Entry{{AniListID: 140439, Torrents: []seadex.Torrent{{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/500", IsBest: true, ReleaseGroup: "DIY",
		Files: episodeFiles("[DIY] Mob Psycho 100 III - S03E%02d (BD HEVC FLAC).mkv", 12),
	}}}}
	info := func(int) EntryInfo {
		return EntryInfo{TvdbID: routedTvdbID, Title: "Mob Psycho 100", Season: 3, SeasonKnown: true}
	}
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := NewFeedWriter(&FeedWriterConfig{Path: path, NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "k"}, nil, srv.Client())
	feedTitles := func() []string {
		ix := warmedIndexer(&Config{SnapshotPath: path, APIKey: "k", NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "k"}, nil, srv.Client())
		titles, _ := serveTitles(t, ix, "/nyaa?t=tvsearch&cat=5070&apikey=k")
		return titles
	}
	for _, pass := range []Pass{FullPass, QuickPass} {
		if err := w.Rebuild(t.Context(), entries, FeedInfo{Entry: info}, pass); err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		snap := readSnapshotFile(t, path)
		if len(snap.NyaaFeed) != 1 || snap.Titles["nyaa:500"] != tracker {
			t.Fatalf("feed = %+v, titles = %v; want one item whose tracker title was found", snap.NyaaFeed, snap.Titles)
		}
		if got := feedTitles(); !slices.Equal(got, []string{built}) {
			t.Errorf("%s pass: the feed serves %q, want [%q]", pass.name(), got, built)
		}
		snap.NyaaFeed[0].Title = tracker
		writeSnapshotFile(t, path, &snap)
	}
	// SeaDex no longer lists the release: no files are left to build a title
	// from, and the feed goes on offering it as stored.
	other := []seadex.Entry{{AniListID: 1}}
	if err := w.Rebuild(t.Context(), other, FeedInfo{Entry: info}, QuickPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if got := feedTitles(); !slices.Equal(got, []string{tracker}) {
		t.Errorf("with the release off SeaDex, the feed serves %q, want [%q]", got, tracker)
	}
}

// cancelAtEOF is a response body that cancels the caller's context once the
// whole body is read: the caller leaves the moment the upstream answered.
type cancelAtEOF struct {
	io.Reader
	cancel context.CancelFunc
}

func (b *cancelAtEOF) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF {
		b.cancel()
	}
	return n, err
}

func (*cancelAtEOF) Close() error { return nil }

// TestSwapTitleIsBounded: a synthesized title over the persisted field cap
// is never stored, so the search render serves what a reload would.
func TestSwapTitleIsBounded(t *testing.T) {
	torrent, info := searchPackTorrent(), searchPackInfo(0)
	info.Title = strings.Repeat("a", maxPersistedFieldBytes)
	if got := swapTitle(&torrent, &info); got != "" {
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
			if got := synthesizeTitle(&torrent, &meta, true); got != want {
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
