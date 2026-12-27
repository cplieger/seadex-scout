package indexer

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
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
	searchPackSynth = "Michiko and Hatchin S01 x264 10bit FLAC Dual Audio [hchcsen]"
)

// searchPackTorrent is a one-season pack whose tracker title carries no
// season or episode token, the shape of issue 1036. Its files name no
// resolution, so the title built for it does not stand (stands) and a tracker
// title that places the pack is served.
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
		files = append(files, seadex.File{Length: 100, Name: fmt.Sprintf("[hchcsen] Michiko and Hatchin - %02d [BDRip x264 Hi10P 2xFLAC].mkv", ep)})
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

// TestSearchServesTheFeedTitleForATokenlessTrackerTitle: a curated result
// whose tracker title names no season or episode is served under the title
// the feed synthesizes for it, which carries the mapping's season; a tracker
// title naming a season or episodes keeps its own, as does every Radarr
// search, and holders that disagree on the synthesized title leave the
// tracker title.
func TestSearchServesTheFeedTitleForATokenlessTrackerTitle(t *testing.T) {
	torrent, info := searchPackTorrent(), searchPackInfo(0)
	const want = searchPackSynth
	if got := synthesizeTitle(&torrent, &info, true); got != want {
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

// TestANumberOfTheShowsNameIsNoEpisode: Sonarr reads the tracker's title of
// "Mob Psycho 100 III" as episode 100 of "Mob Psycho", so a search serves the
// title built for the release, wherever the number stands in the show's name. A
// season or a real episode keeps its title, since no title built here states a
// quality.
func TestANumberOfTheShowsNameIsNoEpisode(t *testing.T) {
	const mob = "Mob Psycho 100 S03 [DIY]"
	served := func(tracker, built string, budget readBudget, more ...searchResult) []string {
		results := append([]searchResult{{Title: tracker, agreed: built, original: true}}, more...)
		var titles []string
		for _, it := range servedResults(replyCheck(t.Context(), budget), results, requesterTV) {
			titles = append(titles, it.Title)
		}
		return titles
	}
	for tracker, title := range map[string]struct{ built, want string }{
		"[DIY] Mob Psycho 100 III (BD 1080p HEVC FLAC) [Dual-Audio]": {mob, mob},
		"[MTBB] Mob Psycho 100 S2 (BD 1080p)":                        {mob, "[MTBB] Mob Psycho 100 S2 (BD 1080p)"},
		"[X] Mob Psycho 100 - 07 [1080p]":                            {mob, "[X] Mob Psycho 100 - 07 [1080p]"},
		"[X] Mob Psycho - 100 [1080p]":                               {mob, mob},
		"[X] Mob Psycho - 10 [1080p]":                                {mob, "[X] Mob Psycho - 10 [1080p]"},
		"[X] Another Show - 100 [1080p]":                             {mob, "[X] Another Show - 100 [1080p]"},
		"[Y] Mob Psycho - 100 [1080p]":                               {"Show \xff", "[Y] Mob Psycho - 100 [1080p]"},
		"[X] 86 EIGHTY-SIX (BD 1080p)":                               {"86 EIGHTY-SIX S01 [X]", "86 EIGHTY-SIX S01 [X]"},
		"[X] 86 EIGHTY-SIX - 05 [1080p]":                             {"86 EIGHTY-SIX S01 [X]", "[X] 86 EIGHTY-SIX - 05 [1080p]"},
		"[X] Zom 100: Bucket List of the Dead (WEB 1080p)":           {"Zom 100: Bucket List of the Dead S01 [X]", "Zom 100: Bucket List of the Dead S01 [X]"},
		"[X] Mobile Suit Gundam 00 (BD 1080p)":                       {"Mobile Suit Gundam 00 S01 [X]", "Mobile Suit Gundam 00 S01 [X]"},
	} {
		t.Run(tracker, func(t *testing.T) {
			if got := served(tracker, title.built, testReads); !slices.Equal(got, []string{title.want}) {
				t.Errorf("served as %q; want %q", got, title.want)
			}
		})
	}
	const tracker = "[DIY] Mob Psycho 100 III (BD 1080p HEVC FLAC) [Dual-Audio]"
	if got := served(tracker, "", testReads); !slices.Equal(got, []string{tracker}) {
		t.Errorf("with no title built for it, %q is served as %q; want it unchanged", tracker, got)
	}
	// The built title is read last, and stands in when no read is left for it.
	const other = "Another Show S01 1080p [G]"
	for reads, want := range map[int]string{1: mob, 2: mob} {
		got := served(tracker, mob, readBudget{reads: reads, within: time.Hour}, searchResult{Title: other, original: true})
		if !slices.Equal(got, []string{want, other}) {
			t.Errorf("under a budget of %d reads, a full page is served as %q; want %q", reads, got, []string{want, other})
		}
	}
}

// TestSearchReplacesATitleReadByTheShowsNumber is that rule over a whole
// request: Sonarr gets the title the feed builds, and Radarr the tracker's.
func TestSearchReplacesATitleReadByTheShowsNumber(t *testing.T) {
	const tracker, built = "[hchcsen] Mob Psycho 100 III (BD 1080p HEVC FLAC)", "Mob Psycho 100 S03 x264 10bit FLAC Dual Audio [hchcsen]"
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
// feed: the full pass finds the tracker's title and keeps its own, and the
// next quick pass corrects an item an earlier build stored under it.
func TestTheFeedTakesNoEpisodeFromTheShowsName(t *testing.T) {
	const tracker, built = "[DIY] Mob Psycho 100 III (BD 1080p HEVC FLAC) [Dual-Audio]", "Mob Psycho 100 S03 x265 FLAC [DIY]"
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

// TestSearchChecksOnlyTheTitlesItServes: a search reads a tracker title only
// for a result its reply keeps, once the page trim and the cap have decided,
// and never one already equal to its swap title. Under a budget of one read,
// the request line counts no skipped read for a result the reply drops, the
// read a title equal to its swap would take goes to the next result, and a
// title the budget leaves unread is served under its swap.
func TestSearchChecksOnlyTheTitlesItServes(t *testing.T) {
	// Each result lists the pack under a GUID of its own, the pack's page with
	// a query, so no two results are one result to the dedupe.
	page := func(leg string, titles ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			results := make([]packResult, len(titles))
			for i, title := range titles {
				results[i] = packResult{title, fmt.Sprintf("%s?r=%s%d", searchPackURL, leg, i), "http://" + r.Host + "/download/1100100.torrent"}
			}
			writePackPage(w, results...)
		}
	}
	search := func(t *testing.T, upstream http.HandlerFunc, target string) (titles, skipped []string) {
		t.Helper()
		log, rec := capture.New()
		ix := loggedTwinIndexer(t, searchPackEntries(3080), searchPackInfo, upstream, Config{NyaaTorznabURL: "set"}, log)
		ix.searchReads = oneRead
		titles, _ = serveTitles(t, ix, target)
		return titles, rec.AttrValuesExact("indexer request", "title_reads_skipped")
	}
	t.Run("a tracker title equal to its swap", func(t *testing.T) {
		titles, skipped := search(t, page("g", searchPackSynth, searchPackTitle), "/nyaa?t=search&q=Michiko+and+Hatchin&cat=5070&apikey=k")
		if want := []string{searchPackSynth, searchPackSynth}; !slices.Equal(titles, want) || !slices.Equal(skipped, []string{"0"}) {
			t.Errorf("served %q with %v reads skipped, want %q with [0]: the equal title takes no read", titles, skipped, want)
		}
	})
	t.Run("results the page trim drops", func(t *testing.T) {
		var broad atomic.Int64
		upstream := seasonLegUpstream(page("s", searchPackTitle), page("b", searchPackTitle, searchPackTitle), &broad)
		titles, skipped := search(t, upstream, searchSeason+"&limit=2")
		if !slices.Equal(titles, []string{searchPackSynth}) || !slices.Equal(skipped, []string{"0"}) || broad.Load() != 1 {
			t.Errorf("served %q with %v reads skipped after %d broad queries, want [%q] with [0] after 1", titles, skipped, broad.Load(), searchPackSynth)
		}
	})
	t.Run("results past the cap", func(t *testing.T) {
		var broad atomic.Int64
		upstream := seasonLegUpstream(page("s", slices.Repeat([]string{searchPackTitle}, maxItems-1)...), page("b", searchPackTitle, searchPackTitle), &broad)
		titles, skipped := search(t, upstream, searchSeason)
		if len(titles) != maxItems || slices.ContainsFunc(titles, func(title string) bool { return title != searchPackSynth }) || !slices.Equal(skipped, []string{strconv.Itoa(maxItems - 1)}) {
			t.Errorf("served %d results with %v reads skipped, want %d, each as %q, with [%d]: the result past the cap is not asked",
				len(titles), skipped, maxItems, searchPackSynth, maxItems-1)
		}
	})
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

// TestACancelledCallerHoldsNoReadPastTheReadBudget: a caller that leaves
// during the upstream leg ends the search with no read made. Once the
// upstream answered, the reply's reads run under the read budget alone
// (replyCheck): under the caller's done context they stop at the budget's
// count, none cut by the caller, and with no time for a reader call none is
// made; every original is served, read or not.
func TestACancelledCallerHoldsNoReadPastTheReadBudget(t *testing.T) {
	const n = 6
	page := make([]packResult, n)
	results := make([]searchResult, n)
	for i := range n {
		title, guid := fmt.Sprintf("[G%d] Michiko and Hatchin [1080p]", i), fmt.Sprintf("%s?r=%d", searchPackURL, i)
		page[i] = packResult{title, guid, "http://prowlarr.test/download/1100100.torrent"}
		results[i] = searchResult{Title: title, GUID: guid, agreed: searchPackSynth, original: true}
	}
	t.Run("the caller leaves during the upstream leg", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		ix := memIndexer(searchPackFeed(t), nil, func(*http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			writePackPage(rec, page...)
			resp := rec.Result()
			resp.Body = &cancelAtEOF{Reader: rec.Body, cancel: cancel}
			return resp, nil
		})
		ix.searchReads = testReads
		items, stats, _ := ix.search(ctx, mustQuery(t, "t=search&q=Michiko+and+Hatchin&cat=5070"), upstreamNyaa, requesterTV, true)
		if ctx.Err() == nil || len(items) != 0 || stats.upstream != 0 || stats.readsSkipped+stats.readsInterrupted != 0 {
			t.Errorf("after the caller left during the upstream leg (%v): %d served from %d upstream results, %d reads skipped, %d cut, want nothing read",
				ctx.Err(), len(items), stats.upstream, stats.readsSkipped, stats.readsInterrupted)
		}
	})
	done, cancel := context.WithCancel(t.Context())
	cancel()
	for name, tc := range map[string]struct {
		budget         readBudget
		reads, skipped int
	}{
		"two reads":    {budget: readBudget{reads: 2, within: time.Hour}, reads: 2, skipped: n - 2},
		"no read time": {budget: readBudget{reads: 1 << 30}, skipped: n},
	} {
		t.Run(name, func(t *testing.T) {
			c := replyCheck(done, tc.budget)
			if items := servedResults(c, results, requesterTV); len(items) != n || c.reads != tc.reads || c.skipped != tc.skipped || c.interrupted != 0 {
				t.Errorf("under the caller's done context: %d served after %d reads, %d skipped, %d cut, want %d after %d, %d skipped, none cut",
					len(items), c.reads, c.skipped, c.interrupted, n, tc.reads, tc.skipped)
			}
		})
	}
}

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

// TestTheSearchReadCountNeverDecides: the search read budget's count covers
// every item a reply can serve, so with time to read, every curated original
// within the item cap is read, and keeps the episode it names.
func TestTheSearchReadCountNeverDecides(t *testing.T) {
	results := make([]searchResult, maxItems)
	want := make([]string, maxItems)
	for i := range results {
		want[i] = fmt.Sprintf("Show S01E%03d 1080p [G]", i+1)
		results[i] = searchResult{Title: want[i], agreed: "Show S01 [G]", original: true}
	}
	c := replyCheck(t.Context(), readBudget{reads: searchReadBudget.reads, within: time.Hour})
	if got := titlesOf(servedResults(c, results, requesterTV)); !slices.Equal(got, want) || c.skipped != 0 {
		t.Errorf("served %d originals with %d reads skipped, want all %d under their own titles with none", len(got), c.skipped, maxItems)
	}
}

// TestASearchWithNoReadTimeServesEveryResult: a reply whose read budget is
// spent serves every curated original: under the swap its holders agree on,
// else, and for Radarr always, under the tracker's title.
func TestASearchWithNoReadTimeServesEveryResult(t *testing.T) {
	const swap = "Show S01E05 [G]"
	results := []searchResult{
		{Title: "[A] Show - 05 [1080p]", agreed: swap, original: true},
		{Title: "[B] Show S00E01 [1080p]", original: true},
		{Title: "[C] Show S01 [1080p]", original: true, veto: seasonVeto{count: true}},
	}
	tracker := []string{results[0].Title, results[1].Title, results[2].Title}
	swapped := []string{swap, results[1].Title, results[2].Title}
	for class, want := range map[requester][]string{requesterTV: swapped, requesterAny: swapped, requesterMovies: tracker} {
		if got := titlesOf(servedResults(replyCheck(t.Context(), noReads), results, class)); !slices.Equal(got, want) {
			t.Errorf("requester %v is served %q, want %q", class, got, want)
		}
	}
}
