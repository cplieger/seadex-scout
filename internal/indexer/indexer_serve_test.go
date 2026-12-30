package indexer

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestServeRejectsUnscopedRequest pins the no-combined-feed contract at the
// HTTP layer: a request that names no tracker by path or host (after passing
// the API-key gate) is 404 with a hint at the per-tracker paths, and no feed
// body is served.
func TestServeRejectsUnscopedRequest(t *testing.T) {
	ix := New(&Config{APIKey: "k"}, nil, nil)
	rec := httptest.NewRecorder()
	ix.serve(rec, httptest.NewRequest(http.MethodGet, "/?t=caps&apikey=k", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("unscoped request status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	if body := rec.Body.String(); !strings.Contains(body, "/nyaa or /ab") {
		t.Errorf("404 body = %q, want the per-tracker hint", body)
	}
	if strings.Contains(rec.Body.String(), "<caps>") {
		t.Errorf("unscoped request served a caps document: %q", rec.Body.String())
	}
}

// TestServeMarksResponsesNonCacheable pins the sensitive-data cache contract:
// an authenticated /ab RSS response (whose download links embed ab_passkey)
// carries Cache-Control/Pragma headers forbidding any cache from retaining the
// credential-bearing body beyond the request.
func TestServeMarksResponsesNonCacheable(t *testing.T) {
	ix := New(&Config{APIKey: "k", ABPasskey: "pk"}, nil, nil)
	rec := httptest.NewRecorder()
	ix.serve(rec, httptest.NewRequest(http.MethodGet, "/ab?apikey=k", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("authenticated /ab RSS status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got, want := rec.Header().Get("Cache-Control"), "private, no-store, max-age=0"; got != want {
		t.Errorf("Cache-Control = %q, want %q", got, want)
	}
	if got := rec.Header().Get("Pragma"); got != "no-cache" {
		t.Errorf("Pragma = %q, want no-cache", got)
	}
}

// TestRunRefusesEmptyAPIKey pins the fail-closed network boundary: run with no
// configured API key returns a configuration error before binding a listener,
// so an unauthenticated Torznab feed (whose AnimeBytes RSS links embed
// ab_passkey) can never be served by any construction path. The cancelled
// context guarantees the test cannot hang even if the guard regressed: a bound
// server would fail with a listen/shutdown error that does not name
// feed_api_key.
func TestRunRefusesEmptyAPIKey(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := New(&Config{ABPasskey: "pk"}, nil, nil).run(ctx)
	if err == nil {
		t.Fatal("Run with empty APIKey returned nil, want a configuration error")
	}
	if !strings.Contains(err.Error(), "feed_api_key") {
		t.Errorf("Run error = %v, want it to name feed_api_key", err)
	}
}

// TestRunRefusesUnresolvedAPIKeyPlaceholder pins the other half of that
// boundary: a feed_api_key left as a literal ${VAR} reference (the variable
// unset or outside the expansion allowlist) is a GUESSABLE credential - the
// placeholder spelling ships in the public config.example - on the only gate
// protecting the /ab RSS body, whose download links embed ab_passkey. run must
// refuse to bind on it exactly as it does on an empty key, and the error must
// name only the field, never the value.
func TestRunRefusesUnresolvedAPIKeyPlaceholder(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := New(&Config{APIKey: "${SEADEX_SCOUT_FEED_API_KEY}", ABPasskey: "pk"}, nil, nil).run(ctx)
	if err == nil {
		t.Fatal("Run with an unresolved ${VAR} APIKey returned nil, want a configuration error")
	}
	if !strings.Contains(err.Error(), "feed_api_key") {
		t.Errorf("Run error = %v, want it to name feed_api_key", err)
	}
	if strings.Contains(err.Error(), "SEADEX_SCOUT_FEED_API_KEY") {
		t.Errorf("Run error echoes the configured value: %v", err)
	}
}

// TestServeFailsClosedWithUnresolvedAPIKey pins the handler's twin guard: a
// placeholder key must answer 503 (auth not configured) rather than
// authenticate a caller who guessed the placeholder.
func TestServeFailsClosedWithUnresolvedAPIKey(t *testing.T) {
	ix := New(&Config{APIKey: "${FEED_KEY}"}, nil, nil)
	rec := httptest.NewRecorder()
	ix.serve(rec, httptest.NewRequest(http.MethodGet, "/nyaa?t=caps&apikey=${FEED_KEY}", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("serve with a placeholder feed_api_key = %d, want 503", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "<caps>") {
		t.Error("serve authenticated a caller who guessed the ${VAR} placeholder")
	}
}

// TestTorznabErrorResponder pins the panic-recovery wire shape: the responder
// httpserver's Recoverer calls must render the status plus a Torznab <error>
// document (code 900, XML-escaped message) on the XML content type - not
// httpserver's default JSON envelope - so a recovered panic still reads as a
// Torznab error to the arrs.
func TestTorznabErrorResponder(t *testing.T) {
	rec := httptest.NewRecorder()
	torznabErrorResponder(rec, nil, http.StatusInternalServerError, "", `boom & <panic> "quoted"`)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/xml; charset=utf-8" {
		t.Errorf("content type = %q, want application/xml; charset=utf-8", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `<error code="900"`) {
		t.Errorf("body = %q, want a Torznab <error> with the unknown-error code 900", body)
	}
	if !strings.Contains(body, "boom &amp; &lt;panic&gt;") {
		t.Errorf("body = %q, want the XML-escaped panic message", body)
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
	ix := New(&Config{ABTorznabURL: srv.URL, ProwlarrAPIKey: "k"}, log, srv.Client())

	items, stats, fault := ix.query(t.Context(), url.Values{"t": {"tvsearch"}, "q": {"Frieren"}}, "ab")
	if len(items) != 0 {
		t.Errorf("got %d items from a failed upstream, want 0", len(items))
	}
	if !stats.answered || stats.feed || stats.upstream != 0 || stats.curated != 0 {
		t.Errorf("stats = %+v, want answered search with 0 upstream/curated", stats)
	}
	if fault == nil {
		t.Errorf("fault = nil, want a torznabFault (a total upstream failure must render a Torznab <error>, not an empty feed)")
	} else if want := "upstream query failed: " + failureMalformed; fault.summary != want {
		t.Errorf("fault.summary = %q, want %q (the rejection line names the class)", fault.summary, want)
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

	ix := New(&Config{APIKey: "k", NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "pk"},
		nil, srv.Client())
	rec := httptest.NewRecorder()
	ix.serve(rec, httptest.NewRequest(http.MethodGet, "/nyaa?t=tvsearch&q=Frieren&apikey=k", nil))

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

// TestServeStartupSnapshotFailureRendersTorznabError pins the startup false-empty gate:
// a daemon starting over a malformed feed snapshot (before any snapshot has ever loaded)
// holds a zero-value in-memory snapshot that is a local fault, not a fresh install - so a
// search must NOT contact Prowlarr (it would filter every result against nil curation
// maps) and both request kinds must answer a Torznab <error> (code 900) rather than an
// empty 200 feed the arr would record as a clean no-match. The WARN is bounded to one per
// onset, and a subsequently written valid snapshot restores normal serving.
func TestServeStartupSnapshotFailureRendersTorznabError(t *testing.T) {
	upstreamCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls++
		_, _ = io.WriteString(w, `<rss><channel></channel></rss>`)
	}))
	defer srv.Close()

	path := filepath.Join(t.TempDir(), "feed.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write malformed snapshot: %v", err)
	}
	log, logRec := capture.New()
	ix := warmedIndexer(&Config{APIKey: "k", SnapshotPath: path, NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "pk"},
		log, srv.Client())

	rec := httptest.NewRecorder()
	ix.serve(rec, httptest.NewRequest(http.MethodGet, "/nyaa?t=tvsearch&q=Frieren&apikey=k", nil))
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
	ix.serve(rec, httptest.NewRequest(http.MethodGet, "/nyaa?apikey=k", nil))
	if body := rec.Body.String(); !strings.Contains(body, `<error code="900"`) {
		t.Errorf("RSS body = %q, want a Torznab <error code=\"900\"> instead of a false-empty feed", body)
	}

	const warnMsg = "indexer feed snapshot unavailable; answering Torznab requests with an error until a snapshot loads"
	if got := logRec.CountExact(warnMsg); got != 1 {
		t.Errorf("snapshot-unavailable WARN count = %d, want 1 (bounded per onset); log output:\n%s",
			got, strings.Join(logRec.Messages(), "\n"))
	}

	// A cycle writes a valid snapshot: the state clears and requests serve
	// the feed normally again. The in-place rewrite lands on the memoized
	// malformed file's inode within the filesystem's mtime granularity, so
	// bump the mtime or matchesFailedFile would skip the reread (production
	// writes are atomic renames, which install a new inode instead).
	writeSnapshotFile(t, path, &snapshot{Owners: owns(), Published: map[string]bool{}})
	bumpMtime(t, path)
	tick(ix)
	rec = httptest.NewRecorder()
	ix.serve(rec, httptest.NewRequest(http.MethodGet, "/nyaa?apikey=k", nil))
	if body := rec.Body.String(); !strings.Contains(body, "<rss") || strings.Contains(body, "<error") {
		t.Errorf("body after a valid snapshot = %q, want a normal RSS feed", body)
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
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	info := func(int) EntryInfo {
		return EntryInfo{Title: "Some Anime", TvdbID: 79525}
	}
	if err := newTestWriter(path, "", false).Rebuild(t.Context(), entries, FeedInfo{Entry: info}, FullPass); err != nil {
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
		APIKey: "k", SnapshotPath: path, NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "pk",
	}, nil, srv.Client())

	const wantAttr = `<torznab:attr name="tvdbid" value="79525"/>`
	for name, target := range map[string]string{
		"proxied search":        "/nyaa?t=tvsearch&q=Some+Anime&apikey=k",
		"synthesized RSS check": "/nyaa?apikey=k",
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			ix.serve(rec, httptest.NewRequest(http.MethodGet, target, nil))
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
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	info := func(int) EntryInfo {
		return EntryInfo{Title: "Lelouch of the Resurrection", Kind: KindMovie, TvdbID: 79525, TwinEpisodes: []int{4}, SeriesTitle: "Code Geass", SeasonKnown: true}
	}
	if err := newTestWriter(path, "", false).Rebuild(t.Context(), entries, FeedInfo{Entry: info}, FullPass); err != nil {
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
		APIKey: "k", SnapshotPath: path, NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "pk",
	}, nil, srv.Client())

	const wantAttr = `<torznab:attr name="tvdbid" value="79525"/>`
	tests := map[string]struct {
		target        string
		wantOrigTitle string
		wantOrigCats  []int
	}{
		"synthesized RSS check": {
			target: "/nyaa?apikey=k", wantOrigTitle: "Lelouch of the Resurrection 1080p [PMR]", wantOrigCats: []int{catMovies},
		},
		"proxied search": {
			target: "/nyaa?t=search&q=Code+Geass&apikey=k", wantOrigTitle: "[Group] Some Anime S01 [1080p]", wantOrigCats: []int{catAnime},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			ix.serve(rec, httptest.NewRequest(http.MethodGet, tc.target, nil))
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
	ix := New(&Config{}, nil, nil)
	items, stats, _ := ix.query(t.Context(), url.Values{"t": {"search"}, "q": {"Frieren 01"}}, "nyaa")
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

// seedJournal installs items straight into one scope's served snapshot. It is the
// one place a test writes a scope's journal under the cache's lock, so a change to
// that locking touches one helper.
func seedJournal(t *testing.T, ix *Indexer, scope string, items ...journalItem) {
	t.Helper()
	ix.cache.mu.Lock()
	defer ix.cache.mu.Unlock()
	switch scope {
	case upstreamNyaa:
		ix.cache.snap.NyaaFeed = items
	case upstreamAB:
		ix.cache.snap.ABFeed = items
	default:
		t.Fatalf("seedJournal: unknown scope %q", scope)
	}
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
			ix := New(&Config{NyaaTorznabURL: "http://prowlarr/1/api"}, log, nil)
			seedNyaaFeed(t, ix, tc.feed)
			items, _, _ := ix.query(t.Context(), url.Values{"t": {"search"}, "limit": {strconv.Itoa(tc.feed)}}, "nyaa")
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
	ix := New(&Config{NyaaTorznabURL: "http://prowlarr/1/api"}, nil, nil)
	seedNyaaFeed(t, ix, defaultCapsLimit+50)

	items, stats, _ := ix.query(t.Context(), url.Values{"t": {"search"}}, "nyaa")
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

	explicit, _, _ := ix.query(t.Context(), url.Values{"t": {"search"}, "limit": {"7"}}, "nyaa")
	if len(explicit) != 7 {
		t.Errorf("explicit limit=7 returned %d items, want 7 (an explicit limit wins over the default)", len(explicit))
	}
}

// TestReloadKeepsFeedOnUnreadableSnapshot pins the read-failure leg of reload's
// resilience contract (the sibling of the malformed-JSON case): once a good
// feed is loaded, a snapshot that stats as a regular file but cannot be read
// (here one past the bounded-read limit - a root-safe injection, unlike a
// chmod, which a root test process reads anyway) is warned about and ignored,
// never blanking the live feed.
func TestReloadKeepsFeedOnUnreadableSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	if err := seedRebuild(path, nyaaTestEntries(1)); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	log, rec := capture.New()
	ix := warmedIndexer(&Config{SnapshotPath: path, NyaaTorznabURL: "http://prowlarr/1/api"}, log, nil)
	if got := ix.feedFor(upstreamNyaa, requesterAny); len(got) != 1 {
		t.Fatalf("initial feed = %d items, want 1", len(got))
	}

	// Overwrite the snapshot with a regular file past maxFeedBytes at a newer
	// mtime: os.Stat and the regular-file gate both pass, the bounded read
	// fails, and the served feed must survive.
	if err := os.WriteFile(path, make([]byte, maxFeedBytes+1), 0o600); err != nil {
		t.Fatalf("write oversized snapshot: %v", err)
	}
	bumpMtime(t, path)
	ix.cache.loader.refresh(t.Context())
	if got := ix.feedFor(upstreamNyaa, requesterAny); len(got) != 1 {
		t.Errorf("feed after unreadable snapshot = %d items, want 1 (a bad read must not blank a live feed)", len(got))
	}
	if !rec.Contains("indexer feed snapshot unreadable") {
		t.Errorf("unreadable snapshot not warned; log output:\n%s", strings.Join(rec.Messages(), "\n"))
	}
}

// TestReloadKeepsFeedOnNonRegularSnapshotPath pins openSnapshot's regular-file gate: a
// snapshot path replaced by anything that is not a regular file (here a directory - the
// root-safe stand-in for the FIFO, socket and device forms) is refused BEFORE the bounded
// read decodes it, warned about once, and leaves the live feed serving. The gate is what
// rejects a FIFO at the path (whose open returns immediately thanks to O_NONBLOCK - the
// arm TestReloadRefusesFifoSnapshotPathWithoutBlocking pins) instead of blocking past the
// warm-load timeout, which would leave the daemon binding neither the Torznab listener
// nor the compare loop.
func TestReloadKeepsFeedOnNonRegularSnapshotPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	if err := seedRebuild(path, nyaaTestEntries(1)); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	log, rec := capture.New()
	ix := warmedIndexer(&Config{SnapshotPath: path, NyaaTorznabURL: "http://prowlarr/1/api"}, log, nil)
	if got := ix.feedFor(upstreamNyaa, requesterAny); len(got) != 1 {
		t.Fatalf("initial feed = %d items, want 1", len(got))
	}

	if err := os.Remove(path); err != nil {
		t.Fatalf("remove snapshot: %v", err)
	}
	if err := os.Mkdir(path, 0o750); err != nil {
		t.Fatalf("mkdir over snapshot: %v", err)
	}
	bumpMtime(t, path)
	ix.cache.loader.refresh(t.Context())
	if got := ix.feedFor(upstreamNyaa, requesterAny); len(got) != 1 {
		t.Errorf("feed after non-regular snapshot path = %d items, want 1 (a refused path must not blank a live feed)", len(got))
	}
	if !rec.Contains("indexer feed snapshot path is not a regular file; refusing to load it") {
		t.Errorf("non-regular snapshot path not warned; log output:\n%s", strings.Join(rec.Messages(), "\n"))
	}
}

// TestReloadRefusesSymlinkedSnapshotPath pins openSnapshot's O_NOFOLLOW arm:
// the reader must refuse a symlink at the snapshot path (ELOOP, the "open
// failed" arm), matching the writer's ErrSymlinkTarget contract, so a link
// planted at /config/feed.json can never make the served feed come from an
// arbitrary file.
func TestReloadRefusesSymlinkedSnapshotPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "feed.json")
	if err := seedRebuild(path, nyaaTestEntries(1)); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	log, rec := capture.New()
	ix := warmedIndexer(&Config{SnapshotPath: path, NyaaTorznabURL: "http://prowlarr/1/api"}, log, nil)
	if got := ix.feedFor(upstreamNyaa, requesterAny); len(got) != 1 {
		t.Fatalf("initial feed = %d items, want 1", len(got))
	}

	// Replace the snapshot with a symlink to a DIFFERENT valid snapshot: the
	// bytes are loadable, so only the O_NOFOLLOW gate can refuse them.
	other := filepath.Join(dir, "other.json")
	if err := seedRebuild(other, nyaaTestEntries(3)); err != nil {
		t.Fatalf("Rebuild other: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove snapshot: %v", err)
	}
	if err := os.Symlink(other, path); err != nil {
		t.Fatalf("symlink snapshot: %v", err)
	}
	ix.cache.loader.refresh(t.Context())
	if got := ix.feedFor(upstreamNyaa, requesterAny); len(got) != 1 {
		t.Errorf("feed after symlinked snapshot path = %d items, want 1 (the link target must never be loaded)", len(got))
	}
	if !rec.Contains("indexer feed snapshot open failed; keeping current feed") {
		t.Errorf("symlinked snapshot path not warned; log output:\n%s", strings.Join(rec.Messages(), "\n"))
	}
}

// TestReloadRefusesFifoSnapshotPathWithoutBlocking pins openSnapshot's
// O_NONBLOCK arm: a FIFO left at the snapshot path must be rejected by the
// regular-file gate rather than blocking the open. A blocking open cannot be
// interrupted, so it would wedge the cache's loader permanently - the served feed
// would freeze on whatever was loaded and never reload again - which makes the
// test asserting this returns at all the regression guard.
func TestReloadRefusesFifoSnapshotPathWithoutBlocking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	if err := seedRebuild(path, nyaaTestEntries(1)); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	log, rec := capture.New()
	ix := warmedIndexer(&Config{SnapshotPath: path, NyaaTorznabURL: "http://prowlarr/1/api"}, log, nil)
	if got := ix.feedFor(upstreamNyaa, requesterAny); len(got) != 1 {
		t.Fatalf("initial feed = %d items, want 1", len(got))
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove snapshot: %v", err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("mkfifo unsupported here: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ix.cache.loader.refresh(t.Context())
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh blocked on a FIFO snapshot path; the open must not wait for a writer")
	}
	if got := ix.feedFor(upstreamNyaa, requesterAny); len(got) != 1 {
		t.Errorf("feed after FIFO snapshot path = %d items, want 1", len(got))
	}
	if !rec.Contains("indexer feed snapshot path is not a regular file; refusing to load it") {
		t.Errorf("FIFO snapshot path not warned; log output:\n%s", strings.Join(rec.Messages(), "\n"))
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
	ix := New(&Config{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "k"}, log, srv.Client())

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	items, stats, fault := ix.query(ctx, url.Values{"t": {"tvsearch"}, "q": {"Frieren"}}, "nyaa")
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

// TestQueryCallerCancellationInFlightIsNotWarnedAsUpstreamFault is the same
// contract for a cancel that lands while the request waits on the upstream, so the
// failure comes back through the transport: one request is sent and none follows,
// and the search is abandoned without a fault or the upstream WARN.
func TestQueryCallerCancellationInFlightIsNotWarnedAsUpstreamFault(t *testing.T) {
	var sends atomic.Int32
	arrived := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if sends.Add(1) == 1 {
			close(arrived)
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	log, rec := capture.New()
	ix := New(&Config{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "k"}, log, srv.Client())

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		select {
		case <-arrived:
			cancel()
		case <-ctx.Done():
		}
	}()
	items, stats, fault := ix.query(ctx, url.Values{"t": {"tvsearch"}, "q": {"Frieren"}}, "nyaa")
	if got := sends.Load(); got != 1 {
		t.Errorf("upstream requests = %d, want 1 (a cancelled caller is not retried)", got)
	}
	if len(items) != 0 || !stats.answered || stats.upstream != 0 {
		t.Errorf("items = %d, stats = %+v, want an answered search with no upstream items", len(items), stats)
	}
	if fault != nil {
		t.Errorf("fault = %+v on an in-flight caller cancellation, want nil", fault)
	}
	if rec.Contains("upstream query failed") || !rec.Contains("upstream query abandoned by the caller") {
		t.Errorf("an in-flight cancellation was not logged as abandoned by the caller; log output:\n%s", strings.Join(rec.Messages(), "\n"))
	}
}

// TestReloadWarnsOnStatFailure pins the open-error visibility leg of reload:
// an open failure other than fs.ErrNotExist (here ENOTDIR via a
// regular-file parent, root-safe in the same way as the bounded-read overflow
// TestReloadKeepsFeedOnUnreadableSnapshot uses for reads) must be warned
// about - a silent stat failure would invisibly freeze the served feed - while
// the current (empty) feed is kept.
func TestReloadWarnsOnStatFailure(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	log, rec := capture.New()
	ix := warmedIndexer(&Config{SnapshotPath: filepath.Join(blocker, "feed.json")}, log, nil)
	if !rec.Contains("indexer feed snapshot open failed") {
		t.Errorf("stat failure (ENOTDIR) not warned; log output:\n%s", strings.Join(rec.Messages(), "\n"))
	}
	if got := ix.feedFor(upstreamNyaa, requesterAny); len(got) != 0 {
		t.Errorf("feed = %d items, want 0 (current feed kept on stat failure)", len(got))
	}
}

// TestHandlerRoutesTorznabEndpoint pins the mux wiring run actually serves:
// the catch-all "/" route hands every path to serve, so a scoped Torznab path
// like /nyaa reaches serve (200 caps) and an unscoped path 404s at serve, not
// at the mux.
func TestHandlerRoutesTorznabEndpoint(t *testing.T) {
	h := New(&Config{APIKey: "k"}, nil, nil).handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nyaa?t=caps&apikey=k", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<caps>") {
		t.Errorf("handler /nyaa caps = %d %q, want 200 with a caps document", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/other?apikey=k", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("handler /other = %d, want 404 (no tracker scope)", rec.Code)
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
		h := New(&Config{APIKey: "k"}, log, nil).chain()
		const guesser, other = "192.0.2.10:40001", "192.0.2.20:40001"
		for i := range 10 {
			if i > 0 {
				time.Sleep(time.Minute)
			}
			if w := getCaps(h, guesser, "&apikey=wrong"); w.Code != http.StatusUnauthorized {
				t.Fatalf("wrong key %d status = %d, want %d", i+1, w.Code, http.StatusUnauthorized)
			}
		}
		wrong, right := getCaps(h, guesser, "&apikey=wrong"), getCaps(h, "192.0.2.10:40002", "&apikey=k")
		if wrong.Code != http.StatusTooManyRequests || right.Code != http.StatusTooManyRequests {
			t.Errorf("throttled address: wrong key status = %d, right key status = %d, want %d for both", wrong.Code, right.Code, http.StatusTooManyRequests)
		}
		if a, b := answerWithoutID(wrong), answerWithoutID(right); a != b {
			t.Errorf("throttled answers differ:\nwrong key: %s\nright key: %s", a, b)
		}
		if got := wrong.Header().Get("Retry-After"); got != "360" {
			t.Errorf("Retry-After = %q, want %q", got, "360")
		}
		if got := rec.CountExact("http"); got != 10 {
			t.Errorf("access lines = %d, want 10, none for a throttled request", got)
		}
		if got := rec.CountExact("indexer request rejected"); got != 10 {
			t.Errorf("rejection lines = %d, want 10, none for a throttled request", got)
		}
		if w := getCaps(h, other, "&apikey=k"); w.Code != http.StatusOK {
			t.Errorf("right key from another address status = %d, want %d", w.Code, http.StatusOK)
		}
		if w := getCaps(h, other, "&apikey=wrong"); w.Code != http.StatusUnauthorized {
			t.Errorf("wrong key from another address status = %d, want %d", w.Code, http.StatusUnauthorized)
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
		h := New(&Config{APIKey: "k"}, log, nil).chain()
		const proxy, other = "192.0.2.10:40001", "192.0.2.20:40001"
		for i := 1; i <= 10; i++ {
			if w := getCaps(h, proxy, ""); w.Code != http.StatusUnauthorized {
				t.Errorf("request %d without a key status = %d, want %d", i, w.Code, http.StatusUnauthorized)
			}
		}
		if w := getCaps(h, other, ""); w.Code != http.StatusTooManyRequests {
			t.Errorf("request 11 without a key, from another address, status = %d, want %d", w.Code, http.StatusTooManyRequests)
		}
		if got := rec.CountExact("http"); got != 10 {
			t.Errorf("access lines = %d, want 10, none for the throttled request", got)
		}
		if w := getCaps(h, proxy, "&apikey=k"); w.Code != http.StatusOK {
			t.Errorf("right key after requests without one status = %d, want %d", w.Code, http.StatusOK)
		}
		if w := getCaps(h, proxy, "&apikey=wrong"); w.Code != http.StatusUnauthorized {
			t.Errorf("wrong key after requests without one status = %d, want %d", w.Code, http.StatusUnauthorized)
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
			h := New(&Config{APIKey: "k"}, slog.New(slog.DiscardHandler), nil).chain()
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

// answerWithoutID is an answer's headers and body without its request id, which is
// a new random one each time.
func answerWithoutID(w *httptest.ResponseRecorder) string {
	id := w.Header().Get("X-Request-ID")
	return strings.ReplaceAll(fmt.Sprint(w.Header(), w.Body.String()), id, "")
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
	path := filepath.Join(t.TempDir(), "feed.json")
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
	return warmedIndexer(&Config{APIKey: "k", SnapshotPath: path, NyaaTorznabURL: "http://prowlarr/1/api"}, log, nil)
}

// TestServeGzipsTheFeedForAGzipClient pins content coding on the served chain
// (RFC 9110 sections 8.4 and 12.5.3): an arr offering gzip gets the RSS feed
// gzip-coded with Vary: Accept-Encoding, and one offering nothing gets it as
// identity; both decode to the same items.
func TestServeGzipsTheFeedForAGzipClient(t *testing.T) {
	const items = 20
	h := nyaaFeedIndexer(t, items, nil).chain()

	t.Run("gzip offered", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/nyaa?apikey=k", nil)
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
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/nyaa?apikey=k", nil))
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
		srv := httptest.NewServer(nyaaFeedIndexer(t, 1, nil).chain())
		t.Cleanup(srv.Close)
		client := &http.Client{Transport: &http.Transport{DisableCompression: true}, Timeout: 10 * time.Second}
		t.Cleanup(client.CloseIdleConnections)
		resp, err := client.Get(srv.URL + "/nyaa?apikey=k")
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
	h := nyaaFeedIndexer(t, 20, log).chain()

	w := deadlineFlushWriter{httptest.NewRecorder()}
	req := httptest.NewRequest(http.MethodGet, "/nyaa?apikey=k", nil)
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
	h := nyaaFeedIndexer(t, 20, log).chain()

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/nyaa?apikey=k", nil)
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

// TestLogParamBoundsAndCleansRequestValues pins the emit-boundary policy on
// request-controlled log values (URL path, Host, Torznab query params):
// control characters are flattened to spaces (a newline cannot spoof a log
// line) and output past 256 bytes is capped on a rune boundary with a "..."
// marker, so a caller holding the feed key cannot flood a Loki record with a
// near-megabyte query value; a value at exactly the cap is untouched.
func TestLogParamBoundsAndCleansRequestValues(t *testing.T) {
	if got, want := logParam("a\nb"), "a b"; got != want {
		t.Errorf("logParam(control char) = %q, want %q", got, want)
	}
	if got, want := logParam(strings.Repeat("x", 300)), strings.Repeat("x", 253)+"..."; got != want {
		t.Errorf("logParam(300 bytes) = %d bytes %q..., want 256 bytes, the truncation marker among them", len(got), got[:16])
	}
	if got := logParam(strings.Repeat("x", 256)); got != strings.Repeat("x", 256) {
		t.Errorf("logParam(exactly 256 bytes) = %d bytes, want the input unchanged", len(got))
	}
}

// TestLogParamCapsAtRuneBoundary pins the rune-boundary guarantee of the
// 256-byte cap: a multibyte rune straddling the cap is dropped whole (never
// split into invalid UTF-8), which a raw byte-slice cap would violate while
// the ASCII-only cases above still passed.
func TestLogParamCapsAtRuneBoundary(t *testing.T) {
	input := strings.Repeat("x", 252) + "éxxx"
	want := strings.Repeat("x", 252) + "..."
	if got := logParam(input); got != want {
		t.Errorf("logParam(multibyte boundary) = %q, want %q", got, want)
	}
}

// TestRunSurfacesBindFailureSynchronously pins run's documented bind
// contract: the listener is bound up front, so a port already in use fails
// run synchronously with an error naming the address (startIndexer logs it),
// never a silently dead feed goroutine.
func TestRunSurfacesBindFailureSynchronously(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupy port: %v", err)
	}
	defer ln.Close()
	orig := listenAddr
	listenAddr = ln.Addr().String()
	defer func() { listenAddr = orig }()
	err = New(&Config{APIKey: "k"}, nil, nil).run(t.Context())
	if err == nil {
		t.Fatal("Run on an occupied port returned nil, want a bind error")
	}
	if !strings.Contains(err.Error(), "indexer listen on") {
		t.Errorf("Run error = %v, want it wrapped as a listen failure naming the address", err)
	}
}

// TestRunServesAndShutsDownGracefully pins run's lifecycle: it binds, logs
// the listening line, blocks until the shared daemon context is cancelled,
// then shuts down gracefully returning nil and logging shutdown-complete -
// the contract startIndexer's goroutine and the daemon's shutdown wait rely
// on. The capture recorder is mutex-guarded, so polling it while run's
// goroutine logs is race-safe; each lifecycle phase carries its own deadline.
func TestRunServesAndShutsDownGracefully(t *testing.T) {
	orig := listenAddr
	listenAddr = "127.0.0.1:0"
	defer func() { listenAddr = orig }()
	log, rec := capture.New()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- New(&Config{APIKey: "k"}, log, nil).run(ctx) }()
	startupDeadline := time.After(10 * time.Second)
	for !rec.Contains("seadex-scout indexer listening") {
		select {
		case err := <-done:
			t.Fatalf("Run exited before serving: %v", err)
		case <-startupDeadline:
			t.Fatal("indexer never logged the listening line")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	shutdownDeadline := time.After(10 * time.Second)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v on graceful shutdown, want nil", err)
		}
	case <-shutdownDeadline:
		t.Fatal("Run did not return after context cancellation")
	}
	if !rec.Contains("indexer shutdown complete") {
		t.Errorf("shutdown-complete line not logged; log output:\n%s", strings.Join(rec.Messages(), "\n"))
	}
}

// TestServeQueryWarnsOnRenderTruncation pins serveQuery's render-budget
// degradation contract end to end: a feed whose rendered document blows
// maxRenderedFeedBytes still answers 200 with a truncated-but-parseable
// Torznab document, and the truncation WARN fires exactly once so the
// request log never falsely reports the full result count while the arr
// silently received a partial feed.
func TestServeQueryWarnsOnRenderTruncation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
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
	ix := warmedIndexer(&Config{APIKey: "k", SnapshotPath: path, NyaaTorznabURL: "http://prowlarr/1/api"}, log, nil)

	rr := httptest.NewRecorder()
	ix.serve(rr, httptest.NewRequest(http.MethodGet, "/nyaa?apikey=k&limit=1000", nil))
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

// TestServeNeverLogsTheFeedAPIKey pins the log-hygiene contract server.go states in
// three places (logParam's doc, and chain's notes on the access logger and on serve's own
// domain line): feed_api_key arrives as a QUERY parameter, so a line that logged the
// query string - or a future domain attr carrying it - would persist the operator's feed
// secret into Loki, durable and readable by anyone with log access. Every request kind
// that logs is exercised (authorized caps, authorized RSS, unscoped 404, bad-key 401)
// through the SERVED chain, and the wrong-key value embeds the real key. The property
// rests on httpserver.Logging recording r.URL.Path only, and httpserver is bumped.
func TestServeNeverLogsTheFeedAPIKey(t *testing.T) {
	const feedKey = "feed-key-not-a-secret"
	log, rec := capture.New()
	h := New(&Config{APIKey: feedKey}, log, nil).chain()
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

// TestServeAppliesLogParamToRequestControlledValues pins that the
// emit-boundary policy is APPLIED at serve's rejection lines, not merely
// implemented: TestLogParamBoundsAndCleansRequestValues exercises logParam in
// isolation, so dropping either call site would leave every unit test green
// while an unauthenticated caller pushed an unbounded path (NewServer permits
// up to 1 MiB of request head) or a control-character-laced Host into a Loki
// record.
func TestServeAppliesLogParamToRequestControlledValues(t *testing.T) {
	log, rec := capture.New()
	ix := New(&Config{APIKey: "k"}, log, nil)
	long := "/nyaa" + strings.Repeat("y", 4096)
	ix.serve(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, long+"?t=caps&apikey=wrong", nil))
	got, ok := rec.AttrValue("indexer request rejected", "path")
	if !ok {
		t.Fatalf("bad-key rejection logged no path attr; records: %v", rec.Messages())
	}
	if len(got) != 256 {
		t.Errorf("logged path = %d bytes, want 256, the truncation marker among them", len(got))
	}

	hostLog, hostRec := capture.New()
	hostIx := New(&Config{APIKey: "k"}, hostLog, nil)
	req := httptest.NewRequest(http.MethodGet, "/nope?t=caps&apikey=k", nil)
	req.Host = "host\nwith.control"
	hostIx.serve(httptest.NewRecorder(), req)
	host, ok := hostRec.AttrValue("indexer request rejected", "host")
	if !ok {
		t.Fatalf("unscoped rejection logged no host attr; records: %v", hostRec.Messages())
	}
	if strings.ContainsAny(host, "\n\r") {
		t.Errorf("logged host = %q, want control characters flattened", host)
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
	ix := New(&Config{APIKey: "k", NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "pk"},
		log, srv.Client())

	w := httptest.NewRecorder()
	ix.serve(w, httptest.NewRequest(http.MethodGet, "/nyaa?t=tvsearch&q=Kept&apikey=k", nil))
	if w.Code != http.StatusOK {
		t.Errorf("search status = %d, want 200", w.Code)
	}

	for _, want := range []struct{ key, value string }{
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
		if !rec.HasAttr("indexer request", capture.AttrName(want.key), want.value) {
			got, _ := rec.AttrValue("indexer request", capture.AttrName(want.key))
			t.Errorf("request summary %s = %q, want %q", want.key, got, want.value)
		}
	}
}

// TestRunWarnsOnUnexpandedABPasskeyWithoutLoggingIt pins both halves of run's
// ab_passkey startup diagnostic. An unexpanded ${VAR} passkey cannot build a
// grabbable AnimeBytes link, so a CONFIGURED AB tracker says so once at
// startup - field-name-only, because the rejected value is a credential
// (CWE-532), which is why the WARN carries no attributes at all. And the gate
// stays scoped to an ENABLED tracker: with ab_torznab_url blank (the README's
// off switch) nothing is served for /ab, so warning there would be exactly the
// parked-credential noise config's INFO policy exists to avoid.
func TestRunWarnsOnUnexpandedABPasskeyWithoutLoggingIt(t *testing.T) {
	orig := listenAddr
	listenAddr = "127.0.0.1:0"
	t.Cleanup(func() { listenAddr = orig })
	const ref = "${SEADEX_SCOUT_AB_PASSKEY}"
	const warnMsg = "indexer.ab_passkey still holds an unexpanded environment-variable reference"
	// A cancelled context guarantees the test cannot serve: the guards run
	// before the bind, and the ephemeral listenAddr keeps a bind that does
	// happen off any real deployment's port.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	log, rec := capture.New()
	_ = New(&Config{
		APIKey:       "k",
		ABTorznabURL: "http://prowlarr:9696/2/api",
		ABPasskey:    ref,
	}, log, nil).run(ctx)

	if !rec.Contains(warnMsg) {
		t.Fatalf("configured AB tracker with an unexpanded passkey did not warn: %v", rec.Messages())
	}
	for _, r := range rec.Records() {
		if strings.Contains(r.Message, ref) {
			t.Errorf("the unexpanded passkey reference reached a log message: %q", r.Message)
		}
		if strings.Contains(r.Message, warnMsg) && r.NumAttrs() != 0 {
			t.Errorf("the passkey WARN carries %d attributes, want none (field-name-only: the value is a credential)", r.NumAttrs())
		}
	}

	offLog, offRec := capture.New()
	_ = New(&Config{APIKey: "k", ABPasskey: ref}, offLog, nil).run(ctx)
	if offRec.Contains(warnMsg) {
		t.Errorf("warned about a parked passkey for a tracker with no ab_torznab_url: %v", offRec.Messages())
	}
}

// TestServeCompleteFeedReportsNoDeliveryFault pins the absence side of the two
// reports that qualify what the arr actually received. The request INFO line
// reports what was rendered, so a partial write and a byte-budget truncation
// each need their own line or the log claims a delivery it did not make - and
// the inverse costs just as much: a complete feed delivered to a client that is
// still there must claim neither, or the operator learns to discount both.
func TestServeCompleteFeedReportsNoDeliveryFault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.json")
	writeSnapshotFile(t, path, &snapshot{
		Owners:    owns(),
		Published: map[string]bool{},
		NyaaFeed: []journalItem{
			{Title: "Show - S01 (1080p) [G]", GUID: "https://nyaa.si/view/42", Key: "nyaa:42", FirstSeen: time.Now().UTC().Add(-time.Hour)},
		},
	})
	log, rec := capture.New()
	ix := warmedIndexer(&Config{SnapshotPath: path, APIKey: "k", NyaaTorznabURL: "http://prowlarr/1/api"}, log, nil)

	w := httptest.NewRecorder()
	ix.serve(w, httptest.NewRequest(http.MethodGet, "/nyaa?apikey=k", nil))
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

// TestServeLogsRSSPollAsFeed pins the request-log shape the dashboard's feed
// charts split on: an arr's RSS poll logs its scope with feed=true, and a
// search logs feed=false, so a chart of searches never counts RSS polls.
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

// TestSeasonSearchMergesBothQueries pins how the two queries' results merge:
// a pack only the query without the season finds is served; that query's
// failure costs only its own results, after one attempt, and is warned once; a
// result both return under one guid is served once; results under distinct guids are both served, the season query's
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
			want: []string{searchPackSynth}, guids: []string{searchPackURL}, fetched: "1",
		},
		"the season query finds nothing and the other fails": {
			season: emptyFeed, want: []string{}, guids: []string{}, warned: 1, fetched: "0",
		},
		"the query without the season fails": {
			season: packUnder(searchSeasonPick, searchPackURL),
			want:   []string{searchPackSynth}, guids: []string{searchPackURL}, warned: 1, fetched: "1",
		},
		"one guid, two titles": {
			season: packUnder(searchSeasonPick, searchPackURL), broad: packUnder(searchPackTitle, searchPackURL),
			want: []string{searchPackSynth}, guids: []string{searchPackURL}, fetched: "2",
		},
		"distinct guids": {
			season: packUnder(searchSeasonPick, searchPackURL), broad: packUnder(searchPackTitle, aliasGUID),
			want: []string{searchPackSynth, searchPackSynth}, guids: []string{searchPackURL, aliasGUID}, fetched: "2",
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

// roundTripFunc is an in-memory transport: every upstream request is answered
// in the sending goroutine with no socket, which testing/synctest needs.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func answer(r *http.Request, h http.HandlerFunc) *http.Response {
	rec := httptest.NewRecorder()
	h(rec, r)
	resp := rec.Result()
	resp.Request = r
	return resp
}

func stalled(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// searchPackFeed writes the snapshot of the search pack's curation.
func searchPackFeed(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	if err := newTestWriter(path, "", false).Rebuild(t.Context(), searchPackEntries(3080), FeedInfo{Entry: searchPackInfo}, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	return path
}

// memIndexer serves the snapshot at path and sends its Nyaa queries to rt.
func memIndexer(path string, log *slog.Logger, rt roundTripFunc) *Indexer {
	cfg := Config{APIKey: "k", SnapshotPath: path, ProwlarrAPIKey: "pk", NyaaTorznabURL: "http://prowlarr.test/1/api"}
	return warmedIndexer(&cfg, log, &http.Client{Transport: rt})
}

// slowHeaders is a response writer whose first Header call takes delay, which
// puts time between the handler's entry and its first upstream query.
type slowHeaders struct {
	*httptest.ResponseRecorder
	delay time.Duration
	slept bool
}

func (w *slowHeaders) Header() http.Header {
	if !w.slept {
		w.slept = true
		time.Sleep(w.delay)
	}
	return w.ResponseRecorder.Header()
}

// TestSearchReplyBudget: the reply budget runs from the handler's entry. The
// query without the season gets only the budget the season query left it, and a
// stalled one is cut when the budget ends, so the season query's result still
// reaches the arr. A stalled season query is cut there too, retries included,
// and the search answers the upstream fault.
func TestSearchReplyBudget(t *testing.T) {
	path := searchPackFeed(t)
	const seasonTook, beforeQuery = 20 * time.Second, 3 * time.Second
	t.Run("the second query gets the time left", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var left time.Duration
			var broadCalls atomic.Int64
			log, rec := capture.New()
			ix := memIndexer(path, log, func(r *http.Request) (*http.Response, error) {
				if r.URL.Query().Has("season") {
					time.Sleep(seasonTook)
					return answer(r, packUnder(searchSeasonPick, searchPackURL)), nil
				}
				broadCalls.Add(1)
				deadline, _ := r.Context().Deadline()
				left = time.Until(deadline)
				return stalled(r)
			})
			began := time.Now()
			w := &slowHeaders{ResponseRecorder: httptest.NewRecorder(), delay: beforeQuery}
			ix.serve(w, httptest.NewRequest(http.MethodGet, searchSeason, nil))
			if took := time.Since(began); took != searchReplyBudget {
				t.Errorf("season search replied after %v, want at the %v budget from the handler's entry", took, searchReplyBudget)
			}
			if want := searchReplyBudget - beforeQuery - seasonTook; broadCalls.Load() != 1 || left != want {
				t.Errorf("query without the season sent %d times with %v left, want once with %v", broadCalls.Load(), left, want)
			}
			body := w.Body.String()
			items, err := parseTorznab([]byte(body))
			if err != nil || len(items) != 1 || items[0].Title != searchPackSynth {
				t.Errorf("season search = %d items (%v), want the season query's result and no error\n%s", len(items), err, body)
			}
			if reason, _ := rec.AttrValueExact(broadFailedMsg, "reason"); rec.CountExact(broadFailedMsg) != 1 || reason != "reply budget" {
				t.Errorf("warned %d times (reason %q) that the query without the season failed, want once for the reply budget", rec.CountExact(broadFailedMsg), reason)
			}
		})
	})
	t.Run("a stalled season query is cut", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var seasonCalls, broadCalls atomic.Int64
			log, rec := capture.New()
			ix := memIndexer(path, log, func(r *http.Request) (*http.Response, error) {
				if r.URL.Query().Has("season") {
					seasonCalls.Add(1)
				} else {
					broadCalls.Add(1)
				}
				return stalled(r)
			})
			began := time.Now()
			body, _ := serveRaw(ix, "/nyaa", "t=tvsearch&q=Michiko+and+Hatchin&season=1&cat=5070")
			if took := time.Since(began); took != searchReplyBudget || !strings.Contains(body, "<error") {
				t.Errorf("stalled season search answered after %v with %s, want a Torznab error at the %v budget", took, body, searchReplyBudget)
			}
			if seasonCalls.Load() != 2 || broadCalls.Load() != 0 {
				t.Errorf("sent %d season and %d other queries, want the timed-out attempt retried once and no other query", seasonCalls.Load(), broadCalls.Load())
			}
			if reason, _ := rec.AttrValueExact("upstream query failed", "reason"); rec.CountExact("upstream query failed") != 1 || reason != "reply budget" {
				t.Errorf("warned %d times (reason %q) that the season query failed, want once for the reply budget", rec.CountExact("upstream query failed"), reason)
			}
		})
	})
}

// TestWriteTimeoutCoversTheReplyBudget: net/http arms writeTimeout when the
// headers are read, so a reply sent at the end of the budget keeps its minute
// for rendering and writing.
func TestWriteTimeoutCoversTheReplyBudget(t *testing.T) {
	srv := New(&Config{APIKey: "k"}, nil, nil).httpServer()
	if srv.WriteTimeout-searchReplyBudget < time.Minute {
		t.Errorf("the server's WriteTimeout %v leaves under a minute after the %v reply budget", srv.WriteTimeout, searchReplyBudget)
	}
}

// TestQueryWarningsCarryNoUpstreamText: a failed query, with or without the
// season, is logged at every level by a fixed failure class, never by anything
// the upstream sent, which can echo the search or a credential: here the
// configured Prowlarr key is numeric and the error document repeats it as its
// code and its description.
func TestQueryWarningsCarryNoUpstreamText(t *testing.T) {
	const key = "201"
	refusal := func(code string) roundTripFunc {
		return func(r *http.Request) (*http.Response, error) {
			return answer(r, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/xml")
				_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><error code="%s" description="%s Michiko and Hatchin"/>`, code, key)
			}), nil
		}
	}
	refused := refusal(key)
	tests := map[string]struct {
		rt          roundTripFunc
		msg, reason string
		rejected    bool
	}{
		"the season query": {rt: refused, msg: "upstream query failed", reason: failureRequest, rejected: true},
		"the season query's credentials": {
			rt: refusal("100"),
			msg: "upstream rejected the credentials; searches will keep failing until an operator fixes it, " +
				"and an arr counts these failures toward disabling this indexer (RSS included) - " +
				"check indexer.prowlarr_api_key and the per-tracker Torznab URL",
			reason:   failureCredentials,
			rejected: true,
		},
		"the query without the season": {
			rt: func(r *http.Request) (*http.Response, error) {
				if r.URL.Query().Has("season") {
					return answer(r, packUnder(searchSeasonPick, searchPackURL)), nil
				}
				return refused(r)
			},
			msg: broadFailedMsg, reason: failureRequest,
		},
	}
	path := searchPackFeed(t)
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				log, rec := capture.New()
				cfg := Config{APIKey: "k", SnapshotPath: path, ProwlarrAPIKey: key, NyaaTorznabURL: "http://prowlarr.test/1/api"}
				ix := warmedIndexer(&cfg, log, &http.Client{Transport: tt.rt})
				serveRaw(ix, "/nyaa", "t=tvsearch&q=Michiko+and+Hatchin&season=1&cat=5070")
				if reason, _ := rec.AttrValueExact(capture.Message(tt.msg), "reason"); rec.CountExact(tt.msg) != 1 || reason != tt.reason {
					t.Errorf("%q logged %d times with reason %q, want once with %q", tt.msg, rec.CountExact(tt.msg), reason, tt.reason)
				}
				const rejectedMsg = "indexer request rejected"
				if reason, _ := rec.AttrValueExact(rejectedMsg, "reason"); tt.rejected && reason != "upstream query failed: "+tt.reason {
					t.Errorf("%q logged with reason %q, want the failure's class %q", rejectedMsg, reason, tt.reason)
				}
				for _, r := range rec.Records() {
					if strings.Contains(r.Message, key) || strings.Contains(r.Message, "Hatchin") {
						t.Errorf("the message %q carries the upstream's text", r.Message)
					}
					r.Attrs(func(a slog.Attr) bool {
						// The request's own query and the configured snapshot path are
						// no upstream text.
						if a.Key == "q" || a.Key == "path" {
							return true
						}
						if v := a.Value.String(); strings.Contains(v, key) || strings.Contains(v, "Hatchin") {
							t.Errorf("%q logged the upstream's text in %s=%q", r.Message, a.Key, v)
						}
						return true
					})
				}
			})
		})
	}
}

// TestSlowSeasonQuerySkipsTheSecondQuery: the season query's time runs from its
// first attempt, retries included, so a season query whose answer took longer
// than one attempt may is followed by no query without the season, though the
// reply budget has time left.
func TestSlowSeasonQuerySkipsTheSecondQuery(t *testing.T) {
	path := searchPackFeed(t)
	synctest.Test(t, func(t *testing.T) {
		var seasonCalls, broadCalls atomic.Int64
		log, rec := capture.New()
		ix := memIndexer(path, log, func(r *http.Request) (*http.Response, error) {
			if !r.URL.Query().Has("season") {
				broadCalls.Add(1)
				return answer(r, packUnder(searchPackTitle, searchPackURL)), nil
			}
			if seasonCalls.Add(1) == 1 {
				time.Sleep(upstreamAttemptTimeout - time.Second)
				return answer(r, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }), nil
			}
			time.Sleep(2 * time.Second)
			return answer(r, packUnder(searchSeasonPick, searchPackURL)), nil
		})
		body, _ := serveRaw(ix, "/nyaa", "t=tvsearch&q=Michiko+and+Hatchin&season=1&cat=5070")
		items, err := parseTorznab([]byte(body))
		if err != nil || len(items) != 1 || items[0].Title != searchPackSynth {
			t.Errorf("season search = %d items (%v), want the season query's result\n%s", len(items), err, body)
		}
		if seasonCalls.Load() != 2 || broadCalls.Load() != 0 {
			t.Errorf("sent %d season and %d other queries, want the season query retried once and no other query", seasonCalls.Load(), broadCalls.Load())
		}
		if reason, _ := rec.AttrValueExact("indexer.second_query.skipped", "reason"); reason != "slow season query" {
			t.Errorf("the query without the season was skipped for %q, want the slow season query", reason)
		}
	})
}

// TestBroadQueryCallerGone: a caller that goes away during the query without
// the season ends it with no warning, since no upstream failed.
func TestBroadQueryCallerGone(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	log, rec := capture.New()
	ix := memIndexer(searchPackFeed(t), log, func(r *http.Request) (*http.Response, error) {
		cancel()
		return stalled(r)
	})
	broad := broadParams(mustQuery(t, "t=tvsearch&q=Michiko+and+Hatchin&season=1"))
	if got := ix.broadResults(ctx, upstreamForScope(ix.upstreams, upstreamNyaa), broad, time.Now()); got != nil {
		t.Errorf("broadResults after the caller left = %d items, want none", len(got))
	}
	if n := rec.CountExact(broadFailedMsg); n != 0 {
		t.Errorf("warned %d times after the caller left, want 0", n)
	}
}

// TestSeasonSearchChecksBothPagesOnce: the download-URL origin check sees a
// season search's two pages as one observation, so a dropped result on one
// page and a clean other page warn once, counting both, with no recovery line
// in between.
func TestSeasonSearchChecksBothPagesOnce(t *testing.T) {
	const recovered = "upstream download URLs back on the Prowlarr endpoint origin"
	const dropped = "upstream items dropped: download URL not on the Prowlarr endpoint origin"
	offOrigin := func(w http.ResponseWriter, _ *http.Request) {
		writePackPage(w, packResult{searchSeasonPick, searchPackURL + "?alias=1", "http://elsewhere.test/download/1100100.torrent"})
	}
	var broadCalls atomic.Int64
	log, rec := capture.New()
	ix := loggedTwinIndexer(t, searchPackEntries(3080), searchPackInfo, seasonLegUpstream(offOrigin, packUnder(searchPackTitle, searchPackURL), &broadCalls), Config{NyaaTorznabURL: "set"}, log)
	if got, _ := serveTitles(t, ix, searchSeason); !slices.Equal(got, []string{searchPackSynth}) {
		t.Errorf("season search = %q, want only the on-origin result %q", got, searchPackSynth)
	}
	kept, _ := rec.AttrValueExact(dropped, "kept")
	if rec.CountExact(dropped) != 1 || kept != "1" || rec.CountExact(recovered) != 0 {
		t.Errorf("origin check logged %d drop warnings (kept %q) and %d recoveries, want one warning keeping 1 and no recovery",
			rec.CountExact(dropped), kept, rec.CountExact(recovered))
	}
}

// TestSecondQueryKeepsThePagingDecision: Sonarr asks for the next page when a
// page holds as many results as its limit, and the query without the season
// is sent for the first page only. So its results never fill a page the season
// query left short; a page the season query filled is served whole.
func TestSecondQueryKeepsThePagingDecision(t *testing.T) {
	result := func(n int) packResult {
		return packResult{fmt.Sprintf("%s v%d", searchSeasonPick, n), fmt.Sprintf("%s?alias=%d", searchPackURL, n), ""}
	}
	// With no title of its own each result keeps the tracker's, which tells them apart.
	untitled := func(int) EntryInfo { return EntryInfo{TvdbID: 83475, Kind: KindSeries} }
	page := func(results ...packResult) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			for i := range results {
				results[i].download = "http://" + r.Host + "/download/1100100.torrent"
			}
			writePackPage(w, results...)
		}
	}
	titles := func(results ...packResult) []string {
		out := make([]string, 0, len(results))
		for _, r := range results {
			out = append(out, r.title)
		}
		return out
	}
	tests := map[string]struct {
		limit         string
		season, broad []packResult
		want          []string
	}{
		"a short season page stays short, its curated count untrimmed": {
			limit: "2", season: []packResult{result(1)}, broad: []packResult{result(2), result(3)},
			want: titles(result(1)),
		},
		"a full season page is served whole": {
			limit: "2", season: []packResult{result(1), result(2)}, broad: []packResult{result(3)},
			want: titles(result(1), result(2), result(3)),
		},
		"room under the limit": {
			limit: "10", season: []packResult{result(1)}, broad: []packResult{result(2), result(3)},
			want: titles(result(1), result(2), result(3)),
		},
		"a page of one keeps one of the other query's results": {
			limit: "1", broad: []packResult{result(2), result(3)},
			want: titles(result(2)),
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var broadCalls atomic.Int64
			log, rec := capture.New()
			ix := loggedTwinIndexer(t, searchPackEntries(3080), untitled, seasonLegUpstream(page(tt.season...), page(tt.broad...), &broadCalls), Config{NyaaTorznabURL: "set"}, log)
			got, _ := serveTitles(t, ix, searchSeason+"&limit="+tt.limit)
			if !slices.Equal(got, tt.want) {
				t.Errorf("season search with limit %s = %q, want %q", tt.limit, got, tt.want)
			}
			if curated, _ := rec.AttrValueExact("indexer request", "curated"); curated != strconv.Itoa(len(tt.season)+len(tt.broad)) {
				t.Errorf("request line curated = %q, want every curated result before paging, %d", curated, len(tt.season)+len(tt.broad))
			}
		})
	}
}
