package indexer

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// on is Upstreams whose configuration stays c, reporting to calls if any.
func on(c UpstreamConfig, calls ...*ScopeCalls) Upstreams {
	return Upstreams{Live: func() *UpstreamConfig { return &c }, Redact: plainRedact, Calls: cmp.Or(calls...)}
}

// plainRedact replaces extra alone and cuts to 200 bytes.
func plainRedact(s string, extra ...string) string {
	out, _ := textsafe.SanitizeSingleLineCapped(s, 200, "...", extra...)
	return out
}

// newUpstream is one upstream as wiring.upstream builds it, with no gate.
func newUpstream(client *http.Client, log *slog.Logger, now func() time.Time, name, feed, apiKey string, calls *ScopeCalls) *upstream {
	return &upstream{
		http: client, log: cmp.Or(log, slog.Default()), now: now, name: name, feed: feed, apiKey: apiKey, calls: calls,
		class: callgate.Background, warns: &scopeWarns{}, redact: plainRedact,
	}
}

// liveOf is ups' configuration, made a fixed one the test may change in
// place; every scope is off when ups has none.
func liveOf(ups *Upstreams) *UpstreamConfig {
	var c UpstreamConfig
	if ups.Live != nil {
		c = *ups.Live()
	}
	*ups = Upstreams{Live: func() *UpstreamConfig { return &c }, Redact: plainRedact, Calls: ups.Calls}
	return &c
}

// answer serves r as admit hands it on.
func (ix *Indexer) answer(w http.ResponseWriter, r *http.Request) {
	ix.admit(http.HandlerFunc(ix.serve)).ServeHTTP(w, r)
}

// liveConfig is the configuration ix's next request runs on.
func (ix *Indexer) liveConfig() *UpstreamConfig { return ix.wire.ups.Live() }

// liveUpstreams are the upstreams ix's next request queries.
func (ix *Indexer) liveUpstreams() []*upstream { return ix.wire.upstreams(ix.liveConfig()) }

// liveConfig is the configuration w's next pass runs on.
func (w *FeedWriter) liveConfig() *UpstreamConfig { return w.wire.ups.Live() }

// liveUpstreams are the upstreams w's next harvest queries.
func (w *FeedWriter) liveUpstreams() []*upstream { return w.wire.upstreams(w.liveConfig()) }

// countedKeys counts its verifications and refuses every key but "k".
type countedKeys struct {
	n atomic.Int32
}

func (c *countedKeys) Verify(_ context.Context, presented string) (uint64, error) {
	c.n.Add(1)
	if presented != "k" {
		return 0, feedkeys.ErrRefused
	}
	return envKeyID, nil
}

func serveHandler(h http.Handler, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
	return w
}

// TestNotSetUpAnswersBeforeTheKey: while no scope is on, the feed answers
// API Disabled naming the Torznab URL to set, with no restart and no key
// read; once one is on, the same request is served.
func TestNotSetUpAnswersBeforeTheKey(t *testing.T) {
	keys := &countedKeys{}
	var cfg atomic.Pointer[UpstreamConfig]
	cfg.Store(&UpstreamConfig{})
	h := New(&Config{Keys: keys, Feed: servedEmpty(), Live: cfg.Load}, nil, nil).Handler()
	w := serveHandler(h, "/nyaa/api?t=caps&apikey=k")
	if body := w.Body.String(); w.Code != http.StatusOK || !strings.Contains(body, `code="910"`) ||
		!strings.Contains(body, "API Disabled: "+notSetUp) || strings.Contains(body, "restart") {
		t.Errorf("a request with no scope on = %d %q, want 200 API Disabled naming the Torznab URL and no restart", w.Code, body)
	}
	if n := keys.n.Load(); n != 0 {
		t.Errorf("the API Disabled answer read the key %d times, want none", n)
	}
	cfg.Store(&UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})
	if w := serveHandler(h, "/nyaa/api?t=caps&apikey=k"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<caps") {
		t.Errorf("caps with the Nyaa scope on = %d %q, want the capabilities", w.Code, w.Body)
	}
}

// TestTheFeedSaysThatItsDataIsGone: the settings of the feed went with the data, so "not set up"
// would send somebody to a page that has lost them. So did each feed key, and where somebody has
// saved the address of Prowlarr before the choice, a word on the key would send them there.
func TestTheFeedSaysThatItsDataIsGone(t *testing.T) {
	for name, tc := range map[string]struct {
		cfg   UpstreamConfig
		after string
	}{
		"nothing set up": {UpstreamConfig{}, "not set up"},
		"Prowlarr saved": {UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"}, "<caps"},
	} {
		t.Run(name, func(t *testing.T) {
			var lost atomic.Bool
			lost.Store(true)
			keys := &countedKeys{}
			h := New(&Config{Keys: keys, Feed: servedEmpty(), Upstreams: on(tc.cfg), Lost: lost.Load}, nil, nil).Handler()
			if body := serveHandler(h, "/nyaa/api?t=caps&apikey=k").Body.String(); !strings.Contains(body, `code="910"`) || !strings.Contains(body, "data is gone") || keys.n.Load() != 0 {
				t.Errorf("while the data is gone the feed answers %q and has looked at %d keys, want 910 that says so, and none", body, keys.n.Load())
			}
			lost.Store(false)
			if body := serveHandler(h, "/nyaa/api?t=caps&apikey=k").Body.String(); !strings.Contains(body, tc.after) {
				t.Errorf("after the choice the feed answers %q, want %q", body, tc.after)
			}
		})
	}
}

// TestOneKeyVerificationPerRequest: the failed-key limiter and the
// authorization read one verification of the presented key.
func TestOneKeyVerificationPerRequest(t *testing.T) {
	for _, key := range []string{"k", "wrong"} {
		keys := &countedKeys{}
		h := New(&Config{Keys: keys, Feed: servedEmpty(), Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}, nil, nil).Handler()
		serveHandler(h, "/nyaa/api?t=caps&apikey="+key)
		if n := keys.n.Load(); n != 1 {
			t.Errorf("a request with key %q verified it %d times, want once", key, n)
		}
	}
}

// TestARequestRunsOnItsAdmission: a configuration replaced while a request
// runs changes nothing that request does.
func TestARequestRunsOnItsAdmission(t *testing.T) {
	var cfg atomic.Pointer[UpstreamConfig]
	cfg.Store(&UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})
	ix := New(&Config{Keys: envKey("k"), Feed: servedEmpty(), Live: cfg.Load}, nil, nil)
	h := ix.admit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg.Store(&UpstreamConfig{})
		ix.serve(w, r)
	}))
	if body := serveHandler(h, "/nyaa/api?t=search&cat=5070&apikey=k").Body.String(); !strings.Contains(body, bootstrapGUID) {
		t.Errorf("the RSS read after a replace = %s, want the admitted Nyaa scope's feed", body)
	}
}

// TestAnABLinkTakesTheRequestsPasskey: the AnimeBytes feed links each item
// with the passkey of the configuration its request captured, and serves
// nothing with no usable passkey.
func TestAnABLinkTakesTheRequestsPasskey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	seedEmptyFeed(t, path)
	entries := []seadex.Entry{{AniListID: 154587, Torrents: []seadex.Torrent{{
		Tracker: "AB", URL: "/torrents.php?id=86576&torrentid=70", InfoHash: "<redacted>", IsBest: true, ReleaseGroup: "PMR",
		Files: []seadex.File{{Length: 1, Name: "Frieren - S01E01 (BD Remux 1080p) [PMR].mkv"}},
	}}}}
	if err := newTestWriter(t, path, "passkey-one", true).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	ix := New(&Config{Keys: envKey("k"), Feed: storeAt(t, path).feed, Upstreams: on(UpstreamConfig{})}, nil, nil)
	for _, tc := range []struct{ passkey, want string }{
		{"passkey-one", "/torrent/70/download/passkey-one"},
		{"passkey-two", "/torrent/70/download/passkey-two"},
		{"", ""},
	} {
		got := ix.feedFor(upstreamAB, requesterAny, &UpstreamConfig{ABTorznabURL: "http://prowlarr/2/api", ABPasskey: tc.passkey})
		switch {
		case tc.want == "" && len(got) != 0:
			t.Errorf("the AnimeBytes feed with no passkey = %+v, want none", got)
		case tc.want != "" && (len(got) != 1 || !strings.HasSuffix(got[0].DownloadURL, tc.want)):
			t.Errorf("the AnimeBytes feed under %q = %+v, want one item linked %s", tc.passkey, got, tc.want)
		}
	}
	if snap := ix.current(); len(snap.snap.ABFeed) != 1 || snap.snap.ABFeed[0].DownloadURL != "" {
		t.Errorf("the served snapshot's AnimeBytes items = %+v, want one with no link", snap.snap.ABFeed)
	}
}

// TestUpstreamTextGoesThroughRedact: every upstream-written text a search
// logs or stores goes through Redact with the upstream's own credentials as
// extra: the error document's fields, and the stored row once more, so a
// held secret Prowlarr quotes is replaced there.
func TestUpstreamTextGoesThroughRedact(t *testing.T) {
	const held, key = "held-passkey-value", "prowlarr-key-value"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><error code="900" description="failed for `+held+` and `+key+`"/>`)
	}))
	t.Cleanup(srv.Close)
	var extras []string
	redact := func(s string, extra ...string) string {
		extras = extra
		return "<" + strings.ReplaceAll(strings.ReplaceAll(s, held, "[held]"), key, "[key]") + ">"
	}
	calls := NewScopeCalls()
	u := newWiring(srv.Client(), nil, time.Now, &Upstreams{Calls: calls, Redact: redact}, callgate.Background).
		upstream(&UpstreamConfig{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: key}, upstreamNyaa)
	_, _, err := u.search(t.Context(), url.Values{"t": {"search"}})
	if err == nil || strings.Contains(err.Error(), held) || strings.Contains(err.Error(), key) {
		t.Errorf("search's error = %v, want one with neither value", err)
	}
	if got := calls.Snapshot()[upstreamNyaa].LastError; !strings.HasPrefix(got, "<upstream torznab error code=<900>") || strings.Contains(got, held) || strings.Contains(got, key) {
		t.Errorf("the stored last error = %q, want the error through Redact, with neither value", got)
	}
	if !strings.Contains(strings.Join(extras, " "), key) {
		t.Errorf("Redact's extra = %q, want the upstream's key among them", extras)
	}
}

// TestARetiredBindingsRefusalIsNoUpstreamAnswer: a call its gate refuses
// because a save released the binding it was captured with records nothing
// of the upstream.
func TestARetiredBindingsRefusalIsNoUpstreamAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a released binding's call reached the upstream")
	}))
	t.Cleanup(srv.Close)
	g := scopeGate(t, srv.URL, 0, "k")
	g.Binding.Release()
	calls := NewScopeCalls()
	u := newWiring(srv.Client(), nil, time.Now, &Upstreams{Calls: calls, Redact: plainRedact}, callgate.Background).
		upstream(&UpstreamConfig{NyaaTorznabURL: srv.URL + "/1/api", Gates: map[string]ScopeGate{upstreamNyaa: g}}, upstreamNyaa)
	if _, _, err := u.search(t.Context(), url.Values{"t": {"search"}}); !errors.Is(err, callgate.ErrReleased) {
		t.Fatalf("search on a released binding = %v, want binding_released", err)
	}
	if facts := calls.Snapshot(); len(facts) != 0 {
		t.Errorf("the recorder holds %+v, want nothing", facts)
	}
}
