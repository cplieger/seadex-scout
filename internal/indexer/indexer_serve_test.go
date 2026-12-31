package indexer

import (
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestWriteRefusalEscapes pins that a description reaches the <error>
// attribute XML-escaped, so a recovered panic's message cannot break the
// document.
func TestWriteRefusalEscapes(t *testing.T) {
	rec := httptest.NewRecorder()
	writeRefusal(rec, http.StatusOK, codeUnknown, `boom & <panic> "quoted"`)
	want := `<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<error code="900" description="boom &amp; &lt;panic&gt; &#34;quoted&#34;"/>`
	if got := rec.Body.String(); got != want {
		t.Errorf("body = %q, want %q", got, want)
	}
}

// TestUpstreamParams pins the search-proxy parameter gate: only the known
// Torznab params are forwarded to Prowlarr, the feed's own apikey (the
// operator's feed secret) is NEVER forwarded upstream, a missing t defaults to
// a basic search, and the forwarded limit is always the decoder's own window
// (maxItems) rather than the client's - the client's limit counts CURATED
// items, so forwarding it truncated the upstream page before curation ran and
// hid a curated release sitting past the arr's page size.
func TestUpstreamParams(t *testing.T) {
	in := url.Values{
		"t": {"tvsearch"}, "q": {"Frieren"}, "season": {"1"}, "limit": {"50"},
		"apikey": {"feed-secret"}, "extended": {"1"},
	}
	out := upstreamParams(in)
	if got := out.Get("apikey"); got != "" {
		t.Errorf("apikey forwarded upstream = %q, want it stripped (feed secret must not reach Prowlarr)", got)
	}
	if got := out.Get("extended"); got != "" {
		t.Errorf("unknown param forwarded upstream = %q, want it dropped", got)
	}
	if out.Get("t") != "tvsearch" || out.Get("q") != "Frieren" || out.Get("season") != "1" {
		t.Errorf("forwarded params = %v, want t/q/season passed through", out)
	}
	if got := out.Get("limit"); got != strconv.Itoa(maxItems) {
		t.Errorf("forwarded limit = %q, want the full decoder window %d", got, maxItems)
	}
	if got := upstreamParams(url.Values{"q": {"Frieren"}}); got.Get("t") != "search" {
		t.Errorf("default t = %q, want search", got.Get("t"))
	}
	// offset still rides through: it names a position in the upstream's own
	// result list, which local curation filtering does not reinterpret.
	if got := upstreamParams(url.Values{"q": {"x"}, "offset": {"100"}}); got.Get("offset") != "100" {
		t.Errorf("forwarded offset = %q, want 100", got.Get("offset"))
	}
}

// TestQueryTotalUpstreamFailureReturnsFault pins the failure contract of
// the search proxy: an upstream whose response cannot be parsed (Prowlarr down
// or misbehaving) yields an empty result plus a torznabFault - so serve
// renders a Torznab <error>, never a fake-empty 200 feed that would read as a
// clean no-match to the arr - plus one warning. With per-tracker scoping a
// request queries exactly one upstream, so this single-upstream failure IS the
// total upstream failure (there is no partial case). Also exercises the AB
// upstream wiring in New.
func TestQueryTotalUpstreamFailureReturnsFault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "not xml at all")
	}))
	defer srv.Close()

	log, rec := capture.New()
	ix := New(&Config{Feed: servedEmpty(), Upstreams: on(UpstreamConfig{ABTorznabURL: srv.URL, ProwlarrAPIKey: "k"})}, log, srv.Client())

	items, stats, fault := ix.query(t.Context(), url.Values{"t": {"tvsearch"}, "q": {"Frieren"}}, "ab", ix.liveConfig())
	if len(items) != 0 {
		t.Errorf("got %d items from a failed upstream, want 0", len(items))
	}
	if !stats.answered || stats.feed || stats.upstream != 0 || stats.curated != 0 {
		t.Errorf("stats = %+v, want answered search with 0 upstream/curated", stats)
	}
	if fault == nil {
		t.Errorf("fault = nil, want a torznabFault (a total upstream failure must render a Torznab <error>, not an empty feed)")
	} else if fault.summary != "upstream query failed" {
		t.Errorf("fault.summary = %q, want %q", fault.summary, "upstream query failed")
	}
	if !rec.Contains("upstream query failed") {
		t.Errorf("upstream failure not warned; log output:\n%s", strings.Join(rec.Messages(), "\n"))
	}
}

// TestServeTotalUpstreamFailureRendersTorznabError pins the wire shape of a
// total Prowlarr upstream failure end to end: the search response the arr
// receives is a Torznab <error> document (code 900, XML content type, no <rss>
// feed), matching the endpoint's other <error> responses, so a Prowlarr outage
// surfaces as a failed search rather than being recorded as a successful
// no-results one.
func TestServeTotalUpstreamFailureRendersTorznabError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "not xml at all")
	}))
	defer srv.Close()

	ix := New(&Config{Feed: servedEmpty(), Keys: envKey("k"), Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "pk"})},
		nil, srv.Client())
	rec := httptest.NewRecorder()
	ix.answer(rec, httptest.NewRequest(http.MethodGet, "/nyaa?t=tvsearch&q=Frieren&apikey=k", nil))

	if ct := rec.Header().Get("Content-Type"); ct != "application/xml; charset=utf-8" {
		t.Errorf("content type = %q, want application/xml; charset=utf-8", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `<error code="900"`) || !strings.Contains(body, "upstream Prowlarr query failed") {
		t.Errorf("body = %q, want a Torznab <error code=\"900\"> naming the upstream failure", body)
	}
	if strings.Contains(body, "<rss") {
		t.Errorf("body = %q, want no RSS feed on a total upstream failure", body)
	}
}

// TestServeStartupSnapshotFailureRendersTorznabError pins the false-empty gate:
// with no snapshot installed (the start snapshot could not be read and no pass
// has published), a search must not contact Prowlarr and both request kinds
// answer a Torznab <error> (code 900) rather than an empty 200 feed the arr
// would record as a clean no-match. The next publish restores serving.
func TestServeStartupSnapshotFailureRendersTorznabError(t *testing.T) {
	upstreamCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls++
		_, _ = io.WriteString(w, `<rss><channel></channel></rss>`)
	}))
	defer srv.Close()

	feed := &Feed{}
	ix := New(&Config{Keys: envKey("k"), Feed: feed, Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "pk"})}, nil, srv.Client())

	rec := httptest.NewRecorder()
	ix.answer(rec, httptest.NewRequest(http.MethodGet, "/nyaa?t=tvsearch&q=Frieren&apikey=k", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `<error code="900"`) || !strings.Contains(body, "feed snapshot unavailable") {
		t.Errorf("search body = %q, want a Torznab <error code=\"900\"> naming the unavailable snapshot", body)
	}
	if strings.Contains(body, "<rss") {
		t.Errorf("search body = %q, want no RSS feed while the snapshot is unavailable", body)
	}
	if upstreamCalls != 0 {
		t.Errorf("Prowlarr queried %d times during a snapshot-unavailable search, want 0", upstreamCalls)
	}

	rec = httptest.NewRecorder()
	ix.answer(rec, httptest.NewRequest(http.MethodGet, "/nyaa?t=search&apikey=k", nil))
	if body := rec.Body.String(); !strings.Contains(body, `<error code="900"`) {
		t.Errorf("RSS body = %q, want a Torznab <error code=\"900\"> instead of a false-empty feed", body)
	}

	feed.Swap(&Snapshot{gen: 1})
	rec = httptest.NewRecorder()
	ix.answer(rec, httptest.NewRequest(http.MethodGet, "/nyaa?t=search&apikey=k", nil))
	if body := rec.Body.String(); !strings.Contains(body, "<rss") || strings.Contains(body, "<error") {
		t.Errorf("body after a publish = %q, want a normal RSS feed", body)
	}
}

// TestServeStampsTheTvdbIDOnBothRenderPaths walks the attribute end to end over
// the whole chain the search side needs: an EntryInfo's TVDB id, recorded in the
// persisted ownership fact, projected back into the curation index at load,
// stamped on a proxied Prowlarr result, rendered as a torznab:attr.
//
// The SEARCH leg is the one that matters: it is the only path reaching a curation
// older than the 14-day journal. The RSS leg is asserted beside it on the same
// server, pinning the two render paths to one answer for one release.
func TestServeStampsTheTvdbIDOnBothRenderPaths(t *testing.T) {
	const hash = "ABCDEF1234567890abcdef1234567890abcdef12"
	entries := []seadex.Entry{{
		AniListID: 123,
		Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/1234567", InfoHash: hash, IsBest: true,
			Files: []seadex.File{{Length: 100, Name: "Some Anime - S01E01 (1080p) [PMR].mkv"}},
		}},
	}}
	path := filepath.Join(t.TempDir(), "feed")
	seedEmptyFeed(t, path)
	info := func(int) EntryInfo {
		return EntryInfo{Title: "Some Anime", TvdbID: 79525}
	}
	if err := newTestWriter(t, path, "", false).rebuild(t.Context(), entries, FeedInfo{Entry: info}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		// The fixture's download link has to sit on this mock's own origin, or the
		// search path's origin filter drops the item before curation runs.
		_, _ = io.WriteString(w, strings.ReplaceAll(sampleFeed, "http://prowlarr:9696", "http://"+r.Host))
	}))
	defer srv.Close()

	ix := warmedIndexer(&Config{
		Keys:      envKey("k"),
		Feed:      storeAt(t, path).feed,
		Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "pk"}),
	}, nil, srv.Client())

	const wantAttr = `<torznab:attr name="tvdbid" value="79525"/>`
	for name, target := range map[string]string{
		"proxied search":        "/nyaa?t=tvsearch&q=Some+Anime&apikey=k",
		"synthesized RSS check": "/nyaa?t=search&apikey=k",
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			ix.answer(rec, httptest.NewRequest(http.MethodGet, target, nil))
			body := rec.Body.String()
			if !strings.Contains(body, "<item>") {
				t.Fatalf("no item served, so the attribute assertion would pass vacuously:\n%s", body)
			}
			if !strings.Contains(body, wantAttr) {
				t.Errorf("served response is missing %s:\n%s", wantAttr, body)
			}
		})
	}
}

// TestServeEmitsTheFilmTwinOnBothRenderPaths walks the film twin end to end over
// both render paths from ONE persisted record: a film on a Sonarr series whose
// mapping names special episode 4 is journaled once, then a request no arr can
// be told from gets, on RSS, the original under Movies only beside its
// "<Series> S00E04" twin under Anime, and on a proxied search Prowlarr's own
// result untouched beside the same
// twin derived from the result's GUID. Both twins carry the series' tvdb id.
func TestServeEmitsTheFilmTwinOnBothRenderPaths(t *testing.T) {
	const hash = "ABCDEF1234567890abcdef1234567890abcdef12"
	const twinTitle = "Code Geass S00E04 1080p [PMR]"
	entries := []seadex.Entry{{
		AniListID: 21519,
		Torrents: []seadex.Torrent{{
			Tracker: "Nyaa", URL: "https://nyaa.si/view/1234567", InfoHash: hash, IsBest: true, ReleaseGroup: "PMR",
			Files: []seadex.File{{Length: 100, Name: "Lelouch of the Resurrection (1080p) [PMR].mkv"}},
		}},
	}}
	path := filepath.Join(t.TempDir(), "feed")
	seedEmptyFeed(t, path)
	info := func(int) EntryInfo {
		return EntryInfo{Title: "Lelouch of the Resurrection", Kind: KindMovie, TvdbID: 79525, TwinEpisodes: []int{4}, SeriesTitle: "Code Geass", SeasonKnown: true}
	}
	if err := newTestWriter(t, path, "", false).rebuild(t.Context(), entries, FeedInfo{Entry: info}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if snap := readSnapshotFile(t, path); len(snap.NyaaFeed) != 1 {
		t.Fatalf("journal = %d rows, want the one record both paths expand from", len(snap.NyaaFeed))
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = io.WriteString(w, strings.ReplaceAll(sampleFeed, "http://prowlarr:9696", "http://"+r.Host))
	}))
	defer srv.Close()
	ix := warmedIndexer(&Config{
		Keys:      envKey("k"),
		Feed:      storeAt(t, path).feed,
		Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "pk"}),
	}, nil, srv.Client())

	const wantAttr = `<torznab:attr name="tvdbid" value="79525"/>`
	tests := map[string]struct {
		target        string
		wantOrigTitle string
		wantOrigCats  []int
	}{
		"synthesized RSS check": {
			target: "/nyaa?t=search&apikey=k", wantOrigTitle: "Lelouch of the Resurrection 1080p [PMR]", wantOrigCats: []int{catMovies},
		},
		"proxied search": {
			target: "/nyaa?t=search&q=Code+Geass&apikey=k", wantOrigTitle: "[Group] Some Anime S01 [1080p]", wantOrigCats: []int{catAnime},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			ix.answer(rec, httptest.NewRequest(http.MethodGet, tc.target, nil))
			body := rec.Body.String()
			items, err := parseTorznab([]byte(body))
			if err != nil {
				t.Fatalf("parseTorznab(served body): %v\n%s", err, body)
			}
			if len(items) != 2 {
				t.Fatalf("served %d items, want the release plus its twin:\n%s", len(items), body)
			}
			orig, twin := items[0], items[1]
			if orig.Title != tc.wantOrigTitle || !slices.Equal(orig.Categories, tc.wantOrigCats) {
				t.Errorf("original = %q %v, want %q %v", orig.Title, orig.Categories, tc.wantOrigTitle, tc.wantOrigCats)
			}
			if twin.Title != twinTitle || !slices.Equal(twin.Categories, []int{catAnime}) {
				t.Errorf("twin = %q %v, want %q [%d]", twin.Title, twin.Categories, twinTitle, catAnime)
			}
			if twin.GUID != "https://nyaa.si/view/1234567#sonarr" || twin.GUID == orig.GUID {
				t.Errorf("twin GUID = %q, want the fragment form of the original %q", twin.GUID, orig.GUID)
			}
			if got := strings.Count(body, wantAttr); got != 2 {
				t.Errorf("served %d tvdbid attrs, want one per item:\n%s", got, body)
			}
		})
	}
}

// TestQuerySkipsPerEpisodeQuery pins the skip path through query itself: a
// per-episode basic search returns nothing WITHOUT being marked answered, so
// the request log reads as a deliberate skip rather than a no-match.
func TestQuerySkipsPerEpisodeQuery(t *testing.T) {
	ix := New(&Config{Upstreams: on(UpstreamConfig{})}, nil, nil)
	items, stats, _ := ix.query(t.Context(), url.Values{"t": {"search"}, "q": {"Frieren 01"}}, "nyaa", ix.liveConfig())
	if len(items) != 0 {
		t.Errorf("skipped query returned %d items, want 0", len(items))
	}
	if stats.answered || stats.feed || stats.upstream != 0 || stats.curated != 0 {
		t.Errorf("stats = %+v, want the zero queryStats (deliberate skip)", stats)
	}
}

// seedNyaaFeed installs n synthesized Nyaa journal items (GUIDs "0".."n-1", newest-first order),
// the shape the paging tests need without a writer round-trip.
func seedNyaaFeed(t *testing.T, ix *Indexer, n int) {
	t.Helper()
	feed := make([]journalItem, n)
	for i := range feed {
		feed[i] = journalItem{Title: "t", GUID: strconv.Itoa(i)}
	}
	seedJournal(t, ix, upstreamNyaa, feed...)
}

// seedJournal swaps in a snapshot whose journal for scope is items, keeping
// the serving snapshot's other scope and curation; an item with no FirstSeen
// is journaled at the indexer's now. An indexer built with no Feed gets one.
func seedJournal(t *testing.T, ix *Indexer, scope string, items ...journalItem) {
	t.Helper()
	if ix.feed == nil {
		ix.feed = &Feed{}
	}
	for i := range items {
		if items[i].FirstSeen.IsZero() {
			items[i].FirstSeen = ix.now()
		}
	}
	next := &Snapshot{gen: 1}
	if cur := ix.feed.Current(); cur != nil {
		*next = *cur
		next.gen = cur.gen + 1
	}
	switch scope {
	case upstreamNyaa:
		next.snap.NyaaFeed = items
	case upstreamAB:
		next.snap.ABFeed = items
	default:
		t.Fatalf("seedJournal: unknown scope %q", scope)
	}
	ix.feed.Swap(next)
}

// TestQueryCapsResults pins the maxItems safety bound at its boundary, in both
// directions: a synthesized feed larger than the cap is truncated - even when the
// request's explicit limit exceeds it - so a rendered response can never grow
// unboundedly, while a feed standing exactly ON the cap is served whole and SILENTLY. (A
// limit-less request is trimmed to defaultCapsLimit first; see TestQueryFeedDefaultLimit.)
// The WARN is the operator's only way to tell a short feed from a short catalogue, so a
// line on a feed that lost nothing would report a truncation on every full journal and
// teach an operator to ignore the one that matters.
func TestQueryCapsResults(t *testing.T) {
	const warnMsg = "feed trimmed to the rendered-item cap"
	tests := map[string]struct {
		feed          int
		wantTrimWarns int
	}{
		"a feed exactly at the cap is served whole and silently": {
			feed: maxItems, wantTrimWarns: 0,
		},
		"a feed past the cap is trimmed and the loss reported": {
			feed: maxItems + 5, wantTrimWarns: 1,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			log, rec := capture.New()
			ix := New(&Config{Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}, log, nil)
			seedNyaaFeed(t, ix, tc.feed)
			items, _, _ := ix.query(t.Context(), url.Values{"t": {"search"}, "limit": {strconv.Itoa(tc.feed)}}, "nyaa", ix.liveConfig())
			if len(items) != maxItems {
				t.Fatalf("query(feed of %d, limit %d) = %d items, want the maxItems cap %d",
					tc.feed, tc.feed, len(items), maxItems)
			}
			if got := rec.Count(warnMsg); got != tc.wantTrimWarns {
				t.Errorf("query(feed of %d) emitted the trim WARN %d times, want %d; log:\n%s",
					tc.feed, got, tc.wantTrimWarns, strings.Join(rec.Messages(), "\n"))
			}
			if tc.wantTrimWarns == 0 {
				return
			}
			if got, ok := rec.AttrValue(warnMsg, "available"); !ok || got != strconv.Itoa(tc.feed) {
				t.Errorf("trim WARN available = %q (found=%v), want %d; log:\n%s",
					got, ok, tc.feed, strings.Join(rec.Messages(), "\n"))
			}
		})
	}
}

// TestQueryFeedDefaultLimit pins the advertised caps default (t=caps declares
// limits default=defaultCapsLimit) on the synthesized-feed path: an empty-q
// request with NO explicit limit returns exactly defaultCapsLimit newest items
// when the feed holds more - never the whole window - so the caps document is
// honest. The window stays anchored at the newest item (the feed is sorted
// newest-first), and an explicit limit still wins over the default.
func TestQueryFeedDefaultLimit(t *testing.T) {
	ix := New(&Config{Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}, nil, nil)
	seedNyaaFeed(t, ix, defaultCapsLimit+50)

	items, stats, _ := ix.query(t.Context(), url.Values{"t": {"search"}}, "nyaa", ix.liveConfig())
	if !stats.feed {
		t.Fatal("empty-q query not served from the synthesized feed")
	}
	if len(items) != defaultCapsLimit {
		t.Fatalf("limit-less feed request returned %d items, want the advertised default %d", len(items), defaultCapsLimit)
	}
	if items[0].GUID != "0" || items[defaultCapsLimit-1].GUID != strconv.Itoa(defaultCapsLimit-1) {
		t.Errorf("default window = GUIDs %s..%s, want 0..%d (anchored at the newest item)",
			items[0].GUID, items[defaultCapsLimit-1].GUID, defaultCapsLimit-1)
	}

	explicit, _, _ := ix.query(t.Context(), url.Values{"t": {"search"}, "limit": {"7"}}, "nyaa", ix.liveConfig())
	if len(explicit) != 7 {
		t.Errorf("explicit limit=7 returned %d items, want 7 (an explicit limit wins over the default)", len(explicit))
	}
}

// TestQueryCallerCancellationIsNotWarnedAsUpstreamFault pins fetchRaw's
// error classification: when the caller (the arr) cancels its request context,
// the failed upstream search returns empty WITHOUT the "upstream query failed"
// WARN, so a client disconnect never reads as a Prowlarr fault in the Loki
// stream. A genuine upstream failure
// (TestQueryTotalUpstreamFailureSetsUpstreamFailed) still warns.
func TestQueryCallerCancellationIsNotWarnedAsUpstreamFault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = io.WriteString(w, `<rss><channel></channel></rss>`)
	}))
	defer srv.Close()

	log, rec := capture.New()
	ix := New(&Config{Feed: servedEmpty(), Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "k"})}, log, srv.Client())

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	items, stats, fault := ix.query(ctx, url.Values{"t": {"tvsearch"}, "q": {"Frieren"}}, "nyaa", ix.liveConfig())
	if len(items) != 0 {
		t.Errorf("cancelled search returned %d items, want 0", len(items))
	}
	if !stats.answered || stats.feed || stats.upstream != 0 || stats.curated != 0 {
		t.Errorf("stats = %+v, want an answered search with 0 upstream/curated", stats)
	}
	if fault != nil {
		t.Errorf("fault = %+v on caller cancellation, want nil (a client disconnect must not render a Torznab <error>)", fault)
	}
	if rec.Contains("upstream query failed") {
		t.Errorf("caller cancellation warned as an upstream fault; log output:\n%s", strings.Join(rec.Messages(), "\n"))
	}
}

// TestHandlerRoutesTorznabEndpoint pins the mux wiring run actually serves:
// the catch-all "/" route hands every path to serve, so a scoped Torznab path
// like /nyaa reaches serve (200 caps) and an unscoped path is refused at serve,
// not at the mux.
func TestHandlerRoutesTorznabEndpoint(t *testing.T) {
	h := New(&Config{Keys: envKey("k"), Upstreams: on(nyaaOnly)}, nil, nil).Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nyaa?t=caps&apikey=k", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<caps>") {
		t.Errorf("handler /nyaa caps = %d %q, want 200 with a caps document", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/other?t=caps&apikey=k", nil))
	if !strings.Contains(rec.Body.String(), `<error code="300"`) {
		t.Errorf("handler /other = %d %q, want the no-scope refusal", rec.Code, rec.Body.String())
	}
}

// TestServeThrottlesFailedAuth pins the failed-auth throttle at the served
// middleware chain. After ten wrong keys from one address, that address gets the
// same 429 for a wrong key and for the right one, so an answer never tells which
// key was right. Another address is not affected. The first is served again when
// its oldest wrong key is 15 minutes old, and throttled requests do not extend
// that. They stay outside the access logger, so a flood cannot fill the log.
func TestServeThrottlesFailedAuth(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log, rec := capture.New()
		h := New(&Config{Keys: envKey("k"), Upstreams: on(nyaaOnly)}, log, nil).Handler()
		const guesser, other = "192.0.2.10:40001", "192.0.2.20:40001"
		for i := range 10 {
			if i > 0 {
				time.Sleep(time.Minute)
			}
			if w := getCaps(h, guesser, "&apikey=wrong"); w.Body.String() != badKeyBody {
				t.Fatalf("wrong key %d = %d %q, want the bad-key answer", i+1, w.Code, w.Body)
			}
		}
		wrong, right := getCaps(h, guesser, "&apikey=wrong"), getCaps(h, "192.0.2.10:40002", "&apikey=k")
		if wrong.Code != http.StatusTooManyRequests || right.Code != http.StatusTooManyRequests {
			t.Errorf("throttled address: wrong key status = %d, right key status = %d, want %d for both", wrong.Code, right.Code, http.StatusTooManyRequests)
		}
		if wrong.Body.String() != right.Body.String() || !maps.EqualFunc(wrong.Header(), right.Header(), slices.Equal) {
			t.Errorf("throttled answers differ:\nwrong key: %v %q\nright key: %v %q", wrong.Header(), wrong.Body, right.Header(), right.Body)
		}
		if got := wrong.Header().Get("Retry-After"); got != "360" {
			t.Errorf("Retry-After = %q, want %q", got, "360")
		}
		if got := rec.CountExact("httpserver.request.answered"); got != 10 {
			t.Errorf("access lines = %d, want 10, none for a throttled request", got)
		}
		if got := rec.CountExact("indexer request rejected"); got != 10 {
			t.Errorf("rejection lines = %d, want 10, none for a throttled request", got)
		}
		if w := getCaps(h, other, "&apikey=k"); w.Code != http.StatusOK || w.Body.String() == badKeyBody {
			t.Errorf("right key from another address = %d %q, want the caps", w.Code, w.Body)
		}
		if w := getCaps(h, other, "&apikey=wrong"); w.Body.String() != badKeyBody {
			t.Errorf("wrong key from another address = %d %q, want the bad-key answer", w.Code, w.Body)
		}
		time.Sleep(6*time.Minute - time.Second)
		if w := getCaps(h, guesser, "&apikey=k"); w.Code != http.StatusTooManyRequests {
			t.Errorf("right key one second before the end status = %d, want %d", w.Code, http.StatusTooManyRequests)
		}
		time.Sleep(time.Second)
		if w := getCaps(h, guesser, "&apikey=k"); w.Code != http.StatusOK {
			t.Errorf("right key at the end status = %d, want %d", w.Code, http.StatusOK)
		}
	})
}

// TestServeMissingKeyDoesNotLockOut pins that requests without an apikey share
// one limit of their own, which touches no request that carries a key.
func TestServeMissingKeyDoesNotLockOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log, rec := capture.New()
		h := New(&Config{Keys: envKey("k"), Upstreams: on(nyaaOnly)}, log, nil).Handler()
		const proxy, other = "192.0.2.10:40001", "192.0.2.20:40001"
		for i := 1; i <= 10; i++ {
			if w := getCaps(h, proxy, ""); w.Body.String() != badKeyBody {
				t.Errorf("request %d without a key = %d %q, want the bad-key answer", i, w.Code, w.Body)
			}
		}
		if w := getCaps(h, other, ""); w.Code != http.StatusTooManyRequests {
			t.Errorf("request 11 without a key, from another address, status = %d, want %d", w.Code, http.StatusTooManyRequests)
		}
		if got := rec.CountExact("httpserver.request.answered"); got != 10 {
			t.Errorf("access lines = %d, want 10, none for the throttled request", got)
		}
		if w := getCaps(h, proxy, "&apikey=k"); w.Code != http.StatusOK || w.Body.String() == badKeyBody {
			t.Errorf("right key after requests without one = %d %q, want the caps", w.Code, w.Body)
		}
		if w := getCaps(h, proxy, "&apikey=wrong"); w.Body.String() != badKeyBody {
			t.Errorf("wrong key after requests without one = %d %q, want the bad-key answer", w.Code, w.Body)
		}
	})
}

// TestServeCountsPrivateIPv6Alone pins which IPv6 peers share one count: two
// containers of a Docker network, whose private addresses share a /64, do not,
// and two addresses of one public /64 do.
func TestServeCountsPrivateIPv6Alone(t *testing.T) {
	for _, tc := range []struct {
		name, guesser, neighbour string
		want                     int
	}{
		{"private", "[fd00:1::17]:40001", "[fd00:1::26]:40001", http.StatusOK},
		{"public", "[2001:db8:1::17]:40001", "[2001:db8:1::26]:40001", http.StatusTooManyRequests},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := New(&Config{Keys: envKey("k"), Upstreams: on(nyaaOnly)}, slog.New(slog.DiscardHandler), nil).Handler()
			for range 10 {
				getCaps(h, tc.guesser, "&apikey=wrong")
			}
			if w := getCaps(h, tc.guesser, "&apikey=k"); w.Code != http.StatusTooManyRequests {
				t.Fatalf("guesser status = %d, want %d", w.Code, http.StatusTooManyRequests)
			}
			if w := getCaps(h, tc.neighbour, "&apikey=k"); w.Code != tc.want {
				t.Errorf("neighbour status = %d, want %d", w.Code, tc.want)
			}
		})
	}
}

// TestServeCountsTheVisitorBehindAProxy: behind a trusted proxy the wrong keys count
// against the visitor it names, not against the proxy, which everybody comes through.
func TestServeCountsTheVisitorBehindAProxy(t *testing.T) {
	proxy := []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}
	h := New(&Config{Keys: envKey("k"), Upstreams: on(nyaaOnly), TrustedProxies: func() []netip.Prefix { return proxy }},
		slog.New(slog.DiscardHandler), nil).Handler()
	from := func(visitor, key string) int {
		r := httptest.NewRequest(http.MethodGet, "/nyaa?t=caps&apikey="+key, nil)
		r.RemoteAddr = "192.0.2.1:40001"
		r.Header.Set("X-Forwarded-For", visitor)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	for range 10 {
		from("198.51.100.7", "wrong")
	}
	if got := from("198.51.100.7", "k"); got != http.StatusTooManyRequests {
		t.Errorf("the guesser behind the proxy = %d, want %d", got, http.StatusTooManyRequests)
	}
	if got := from("198.51.100.8", "k"); got != http.StatusOK {
		t.Errorf("another visitor behind the proxy = %d, want %d", got, http.StatusOK)
	}
}

// getCaps asks h for the Nyaa feed's capabilities as the peer addr.
func getCaps(h http.Handler, addr, query string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/nyaa?t=caps"+query, nil)
	r.RemoteAddr = addr
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// nyaaFeedIndexer warms an indexer whose snapshot journals n Nyaa items.
func nyaaFeedIndexer(t *testing.T, n int, log *slog.Logger) *Indexer {
	t.Helper()
	path := filepath.Join(t.TempDir(), "feed")
	feed := make([]journalItem, n)
	now := time.Now().UTC()
	for i := range feed {
		id := strconv.Itoa(i + 1)
		feed[i] = journalItem{
			Title: "[Group] Show - " + id + " [1080p]", GUID: "https://nyaa.si/view/" + id, PubDate: now,
			Key: "nyaa:" + id, FirstSeen: now,
		}
	}
	writeSnapshotFile(t, path, &snapshot{Owners: owns(), Published: map[string]bool{}, NyaaFeed: feed})
	return warmedIndexer(&Config{Keys: envKey("k"), Feed: storeAt(t, path).feed, Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}, log, nil)
}

// TestServeGzipsTheFeedForAGzipClient pins content coding on the served chain
// (RFC 9110 sections 8.4 and 12.5.3): an arr offering gzip gets the RSS feed
// gzip-coded with Vary: Accept-Encoding, and one offering nothing gets it as
// identity; both decode to the same items.
func TestServeGzipsTheFeedForAGzipClient(t *testing.T) {
	const items = 20
	h := nyaaFeedIndexer(t, items, nil).Handler()

	t.Run("gzip offered", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/nyaa?t=search&apikey=k", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if got := rr.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("Content-Encoding = %q, want gzip", got)
		}
		if got := rr.Header().Get("Vary"); got != "Accept-Encoding" {
			t.Errorf("Vary = %q, want Accept-Encoding", got)
		}
		zr, err := gzip.NewReader(rr.Body)
		if err != nil {
			t.Fatalf("gzip.NewReader: %v", err)
		}
		body, err := io.ReadAll(zr)
		if err != nil {
			t.Fatalf("decompress: %v", err)
		}
		got, err := parseTorznab(body)
		if err != nil {
			t.Fatalf("decompressed body is not parseable Torznab: %v", err)
		}
		if len(got) != items {
			t.Errorf("decompressed items = %d, want %d", len(got), items)
		}
	})

	t.Run("nothing offered", func(t *testing.T) {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/nyaa?t=search&apikey=k", nil))
		if got := rr.Header().Get("Content-Encoding"); got != "" {
			t.Errorf("Content-Encoding = %q, want identity", got)
		}
		got, err := parseTorznab(rr.Body.Bytes())
		if err != nil {
			t.Fatalf("identity body is not parseable Torznab: %v", err)
		}
		if len(got) != items {
			t.Errorf("identity items = %d, want %d", len(got), items)
		}
	})

	// net/http sets Content-Length only for a handler that returns unflushed with
	// under 2 KiB written; a flush on the identity path would send it chunked.
	t.Run("small identity feed keeps Content-Length", func(t *testing.T) {
		srv := httptest.NewServer(nyaaFeedIndexer(t, 1, nil).Handler())
		t.Cleanup(srv.Close)
		client := &http.Client{Transport: &http.Transport{DisableCompression: true}, Timeout: 10 * time.Second}
		t.Cleanup(client.CloseIdleConnections)
		resp, err := client.Get(srv.URL + "/nyaa?t=search&apikey=k")
		if err != nil {
			t.Fatalf("GET: %v", err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if got := resp.Header.Get("Content-Encoding"); got != "" {
			t.Fatalf("Content-Encoding = %q, want identity", got)
		}
		if resp.ContentLength != int64(len(body)) {
			t.Errorf("ContentLength = %d, want %d (TransferEncoding %v)", resp.ContentLength, len(body), resp.TransferEncoding)
		}
	})
}

// deadlineFlushWriter accepts every byte and fails every flush with an expired
// write deadline, the error net/http returns once WriteTimeout passes.
type deadlineFlushWriter struct{ *httptest.ResponseRecorder }

func (deadlineFlushWriter) FlushError() error { return os.ErrDeadlineExceeded }

// TestServeWarnsWhenTheGzipTailMissesTheDeadline pins that a deadline hit while
// Gzip flushes the feed's last deflate block still logs the partial-feed WARN on
// the served chain: Gzip drops errors from what it writes after the handler
// returns, and Logging's recorder sits between it and the connection.
func TestServeWarnsWhenTheGzipTailMissesTheDeadline(t *testing.T) {
	log, rec := capture.New()
	h := nyaaFeedIndexer(t, 20, log).Handler()

	w := deadlineFlushWriter{httptest.NewRecorder()}
	req := httptest.NewRequest(http.MethodGet, "/nyaa?t=search&apikey=k", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	h.ServeHTTP(w, req)
	if got := w.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip (the tail flush under test is the compressor's)", got)
	}
	const msg = "indexer feed write deadline expired mid-body; the arr received a partial feed"
	if got := rec.CountExact(msg); got != 1 {
		t.Errorf("deadline WARN count = %d, want 1; log output:\n%s", got, strings.Join(rec.Messages(), "\n"))
	}
}

// unflushableWriter hides httptest.ResponseRecorder's Flush, so a flush through
// it answers http.ErrNotSupported.
type unflushableWriter struct{ http.ResponseWriter }

// TestServeTreatsAnUnflushableWriterAsDelivered pins that a writer with nothing
// to flush is not a partial feed: Write already accepted every byte.
func TestServeTreatsAnUnflushableWriterAsDelivered(t *testing.T) {
	log, rec := capture.New()
	h := nyaaFeedIndexer(t, 20, log).Handler()

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/nyaa?t=search&apikey=k", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	h.ServeHTTP(unflushableWriter{rr}, req)
	if got := rr.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip (only the compressed path flushes)", got)
	}
	for _, msg := range []string{
		"indexer feed write failed; client received a partial feed",
		"indexer feed write deadline expired mid-body; the arr received a partial feed",
	} {
		if n := rec.CountExact(msg); n != 0 {
			t.Errorf("an unflushable writer logged %q %d times, want 0:\n%s", msg, n, strings.Join(rec.Messages(), "\n"))
		}
	}
}

// TestServeQueryWarnsOnRenderTruncation pins serveQuery's render-budget
// degradation contract end to end: a feed whose rendered document blows
// maxRenderedFeedBytes still answers 200 with a truncated-but-parseable
// Torznab document, and the truncation WARN fires exactly once so the
// request log never falsely reports the full result count while the arr
// silently received a partial feed.
func TestServeQueryWarnsOnRenderTruncation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	// Escape-amplified titles: each at-cap "&" title renders ~5x larger
	// (&amp;), so 500 items overshoot the 8 MiB render budget while every
	// item passes the persisted-item limits.
	title := strings.Repeat("&", maxPersistedFieldBytes)
	feed := make([]journalItem, 500)
	now := time.Now().UTC()
	for i := range feed {
		id := strconv.Itoa(i + 1)
		feed[i] = journalItem{
			Title: title, GUID: "https://nyaa.si/view/" + id, PubDate: now,
			Key:       "nyaa:" + id,
			FirstSeen: now,
		}
	}
	writeSnapshotFile(t, path, &snapshot{
		Owners: owns(), Published: map[string]bool{},
		NyaaFeed: feed,
	})
	log, rec := capture.New()
	ix := warmedIndexer(&Config{Keys: envKey("k"), Feed: storeAt(t, path).feed, Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}, log, nil)

	rr := httptest.NewRecorder()
	ix.answer(rr, httptest.NewRequest(http.MethodGet, "/nyaa?t=search&apikey=k&limit=1000", nil))
	if rr.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 (a truncated feed is still a valid document)", rr.Code)
	}
	if got := rec.CountExact("indexer feed truncated by the render byte budget"); got != 1 {
		t.Errorf("truncation WARN count = %d, want 1; log output:\n%s", got, strings.Join(rec.Messages(), "\n"))
	}
	parsed, err := parseTorznab(rr.Body.Bytes())
	if err != nil {
		t.Fatalf("truncated response is not parseable Torznab: %v", err)
	}
	if len(parsed) == 0 || len(parsed) >= 500 {
		t.Errorf("truncated response items = %d, want 0 < n < 500", len(parsed))
	}
}

// TestServeNeverLogsTheFeedAPIKey: the feed key arrives as a QUERY parameter, so a line that logged the
// query string - or a future domain attr carrying it - would persist the operator's feed
// secret into Loki, durable and readable by anyone with log access. Every request kind
// that logs is exercised (authorized caps, authorized RSS, unscoped, bad key)
// through the SERVED chain, and the wrong-key value embeds the real key. The property
// rests on httpserver's RequestLogger recording r.URL.Path only, and httpserver is bumped.
func TestServeNeverLogsTheFeedAPIKey(t *testing.T) {
	const feedKey = "feed-key-not-a-secret"
	log, rec := capture.New()
	h := New(&Config{Keys: envKey(feedKey), Upstreams: on(nyaaOnly)}, log, nil).Handler()
	for _, target := range []string{
		"/nyaa?t=caps&apikey=" + feedKey,
		"/nyaa?t=search&apikey=" + feedKey,
		"/other?t=caps&apikey=" + feedKey,
		"/nyaa?t=caps&apikey=" + feedKey + "-wrong",
	} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
	}
	if rec.Len() == 0 {
		t.Fatal("no log records captured; the guard is vacuous unless the requests logged")
	}
	if rec.Contains(feedKey) || rec.AttrContains("", "", feedKey) {
		t.Errorf("log records leak the feed API key: %v", rec.Records())
	}
}

// TestServeLogsNoTextOfTheCaller: the feed's own lines name the tracker, the
// function, the numbers and the words of the search a request asks for, and none of its
// text.
func TestServeLogsNoTextOfTheCaller(t *testing.T) {
	const text = "sentinel"
	log, rec := capture.New()
	ix := New(&Config{Feed: servedEmpty(), Keys: envKey("k"), Upstreams: on(nyaaOnly)}, log, nil)
	for _, target := range []string{
		"/nyaa/" + text + "?t=caps&apikey=wrong",
		"/" + text + "?t=caps&apikey=k",
		"/nyaa?t=search&apikey=k&limit=" + text + "&offset=" + text,
		"/nyaa?t=search&apikey=k&cat=" + text,
		"/ab?t=tvsearch&apikey=k&season=2&q=Frieren:%0A+level%3DERROR+http://x.example/%E2%80%AE2&ep=" + text + "&cat=5070," + text,
	} {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.Host = text + ".example"
		ix.answer(httptest.NewRecorder(), r)
	}
	if rec.Contains(text) || rec.AttrContains("", "", text) {
		t.Errorf("a line holds the caller's text: %v", rec.Records())
	}
	for key, want := range map[capture.AttrName]string{"season": "2", "has_q": "true", "ep": logattr.NotShown, "q": "frieren level error http x example 2"} {
		if !rec.HasAttr("indexer request", key, want) {
			t.Errorf("no request line has %s = %s: %v", key, want, rec.Records())
		}
	}
	if !rec.HasAttr("indexer request rejected", "scope", "nyaa") {
		t.Errorf("the refused key's line does not name the tracker: %v", rec.Records())
	}
}

// TestServeSummaryLineReportsTheUpstreamFilterLadder pins the ATTRIBUTE semantics of
// serve's one INFO line per request - the feed's only per-request diagnostic - on the
// search path, the one path where the three counts differ. A mock Prowlarr returns two
// items, one carrying an off-origin download URL, against an empty curation set:
// upstream_fetched is the raw page count, upstream the origin-filter survivors, curated
// the post-curation result, and returned what was rendered. The gap between the first two
// is the only standing signal that the origin filter is dropping items, so an operator
// reads it to tell "the tracker returned nothing" from "everything was dropped".
func TestServeSummaryLineReportsTheUpstreamFilterLadder(t *testing.T) {
	const feed = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed">
  <channel>
    <title>Nyaa.si</title>
    <item>
      <title>[G] Kept S01 [BD 1080p]</title>
      <guid>https://nyaa.si/view/42</guid>
      <comments>https://nyaa.si/view/42</comments>
      <size>1</size>
      <enclosure url="ORIGIN/1/download?link=kept" length="1" type="application/x-bittorrent"/>
      <torznab:attr name="seeders" value="3"/>
    </item>
    <item>
      <title>[G] Dropped S01 [BD 1080p]</title>
      <guid>https://nyaa.si/view/43</guid>
      <comments>https://nyaa.si/view/43</comments>
      <size>1</size>
      <enclosure url="http://elsewhere.example/evil.torrent" length="1" type="application/x-bittorrent"/>
      <torznab:attr name="seeders" value="3"/>
    </item>
  </channel>
</rss>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		// A healthy Prowlarr hands out download links on the queried
		// endpoint's own origin; the second item deliberately does not.
		_, _ = io.WriteString(w, strings.ReplaceAll(feed, "ORIGIN", "http://"+r.Host))
	}))
	defer srv.Close()

	log, rec := capture.New()
	ix := New(&Config{Feed: servedEmpty(), Keys: envKey("k"), Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "pk"})},
		log, srv.Client())

	w := httptest.NewRecorder()
	ix.answer(w, httptest.NewRequest(http.MethodGet, "/nyaa?t=tvsearch&q=Kept&apikey=k", nil))
	if w.Code != http.StatusOK {
		t.Errorf("search status = %d, want 200", w.Code)
	}

	for _, want := range []struct {
		key   capture.AttrName
		value string
	}{
		{"scope", "nyaa"},
		{"t", "tvsearch"},
		{"answered", "true"},
		{"feed", "false"},
		{"upstream_fetched", "2"},
		{"upstream", "1"},
		{"curated", "0"},
		{"identity_conflicts", "0"},
		{"returned", "0"},
	} {
		if !rec.HasAttr("indexer request", want.key, want.value) {
			got, _ := rec.AttrValue("indexer request", want.key)
			t.Errorf("request summary %s = %q, want %q", want.key, got, want.value)
		}
	}
}

// TestServeCompleteFeedReportsNoDeliveryFault pins the absence side of the two
// reports that qualify what the arr actually received. The request INFO line
// reports what was rendered, so a partial write and a byte-budget truncation
// each need their own line or the log claims a delivery it did not make - and
// the inverse costs just as much: a complete feed delivered to a client that is
// still there must claim neither, or the operator learns to discount both.
func TestServeCompleteFeedReportsNoDeliveryFault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	writeSnapshotFile(t, path, &snapshot{
		Owners:    owns(),
		Published: map[string]bool{},
		NyaaFeed: []journalItem{
			{Title: "Show - S01 (1080p) [G]", GUID: "https://nyaa.si/view/42", Key: "nyaa:42", FirstSeen: time.Now().UTC().Add(-time.Hour)},
		},
	})
	log, rec := capture.New()
	ix := warmedIndexer(&Config{Feed: storeAt(t, path).feed, Keys: envKey("k"), Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}, log, nil)

	w := httptest.NewRecorder()
	ix.answer(w, httptest.NewRequest(http.MethodGet, "/nyaa?t=search&apikey=k", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("feed request status = %d, want %d", w.Code, http.StatusOK)
	}
	if !strings.Contains(w.Body.String(), "Show - S01 (1080p) [G]") {
		t.Fatalf("feed body did not carry the journaled item: %q", w.Body.String())
	}
	for _, msg := range []string{
		"indexer feed truncated by the render byte budget",
		"indexer feed write failed; client received a partial feed",
		"indexer feed write deadline expired mid-body; the arr received a partial feed",
	} {
		if n := rec.Count(msg); n != 0 {
			t.Errorf("a complete feed response logged %q %d times, want 0:\n%s", msg, n, strings.Join(rec.Messages(), "\n"))
		}
	}
}

// TestServeLogsRSSPollAsFeed pins the request line's feed attribute: an arr's
// RSS poll logs its scope with feed=true, and a search logs feed=false, so a
// count of searches never includes RSS polls.
func TestServeLogsRSSPollAsFeed(t *testing.T) {
	tests := map[string]struct{ query, wantFeed string }{
		"rss poll": {query: "cat=5070", wantFeed: "true"},
		"search":   {query: "t=tvsearch&q=Frieren&season=1", wantFeed: "false"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			log, rec := capture.New()
			ix := freshNyaaIndexer(t, &Config{}, log)
			if _, code := serveRaw(ix, "/nyaa", tc.query); code != http.StatusOK {
				t.Fatalf("GET /nyaa?%s = %d, want 200", tc.query, code)
			}
			if !rec.HasAttr("indexer request", "scope", "nyaa") {
				got, _ := rec.AttrValue("indexer request", "scope")
				t.Errorf("request log scope = %q, want nyaa", got)
			}
			if !rec.HasAttr("indexer request", "feed", tc.wantFeed) {
				got, _ := rec.AttrValue("indexer request", "feed")
				t.Errorf("request log feed = %q, want %s", got, tc.wantFeed)
			}
		})
	}
}

// TestFeedServesAnItemUntilItsJournalAge pins the RSS feed's read-time gate:
// an item is served until feedJournalMaxAge after it was first journaled,
// whether or not the pass that deletes it has run.
func TestFeedServesAnItemUntilItsJournalAge(t *testing.T) {
	now := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
	ix := New(&Config{Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}, nil, nil)
	ix.now = func() time.Time { return now }
	item := func(guid string, firstSeen time.Time) journalItem {
		it := realItem(guid, catAnime)
		it.FirstSeen = firstSeen
		return it
	}
	seedJournal(t, ix, upstreamNyaa,
		item("https://nyaa.si/view/1", now.Add(-time.Hour)),
		item("https://nyaa.si/view/2", now.Add(-feedJournalMaxAge)),
		item("https://nyaa.si/view/3", now.Add(-feedJournalMaxAge-time.Second)),
	)
	items, _, _ := ix.query(t.Context(), url.Values{"t": {"search"}}, "nyaa", ix.liveConfig())
	var got []string
	for _, it := range items {
		got = append(got, it.GUID)
	}
	if want := []string{"https://nyaa.si/view/1", "https://nyaa.si/view/2"}; !slices.Equal(got, want) {
		t.Errorf("RSS serves %q, want %q", got, want)
	}
}
