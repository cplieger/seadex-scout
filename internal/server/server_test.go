package server

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/storewire/backupapi"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// wantCSP is the API policy, which every answer that is not a page carries.
const wantCSP = "default-src 'none'; base-uri 'none'; object-src 'none'; frame-ancestors 'none'"

// checkPolicy fails t unless h carries want as its one Content-Security-Policy.
func checkPolicy(t *testing.T, what string, h http.Header, want string) {
	t.Helper()
	if got := h.Values("Content-Security-Policy"); len(got) != 1 || got[0] != want {
		t.Errorf("%s: Content-Security-Policy = %q, want exactly %q", what, got, want)
	}
}

// treeHeader names the fixture handler that answered.
const treeHeader = "X-Fixture-Tree"

func treeHandler(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(treeHeader, name)
		_, _ = io.WriteString(w, name)
	})
}

// nyaaOn turns the Nyaa scope on for an indexer a test serves.
var nyaaOn = indexer.Upstreams{Live: func() *indexer.UpstreamConfig {
	return &indexer.UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"}
}}

// testServer is a server over the real table with fixture Torznab and
// metrics handlers, logging into the returned buffer.
func testServer(t *testing.T, cfg *Config) (*Server, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewTextHandler(&buf, nil))
	}
	if cfg.Torznab == nil {
		cfg.Torznab = treeHandler("torznab")
	}
	if cfg.Deps.Metrics == nil {
		cfg.Deps.Metrics = treeHandler("metrics")
	}
	if cfg.Keys == nil {
		cfg.Keys = sealed.NewEphemeral()
	}
	if cfg.People == nil {
		cfg.People = newCredentials(t, storetest.Open(t)).people
	}
	withSettings(t, cfg)
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s, &buf
}

// withSettings gives cfg settings of no store unless it has its own.
func withSettings(t testing.TB, cfg *Config) {
	t.Helper()
	if cfg.Sections == nil {
		cfg.Sections, cfg.Deps.Settings = settings.New(sealed.NewEphemeral()), &readsFixture{}
		cfg.File = func() (*sqlitestore.DB, error) { return nil, sqlitestore.ErrClosed }
	}
	if cfg.Backups == nil {
		cfg.Backups = backupsOf(t, storetest.Open(t), cfg.Sections)
	}
}

// backupsOf are the calls over the backups of st.
func backupsOf(t testing.TB, st *store.Store, s *settings.Sections) *backupapi.Calls {
	t.Helper()
	calls, err := wirespec.Backups(&wirespec.BackupsBehind{Files: st.Files(), Section: s.Backups, Who: Who, Restart: func() {}, Place: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return calls
}

func serve(h http.Handler, method, host, target string, hdr http.Header) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	if host != "" {
		r.Host = host
	}
	maps.Copy(r.Header, hdr)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestProductPortSplitsIntoTwoTrees(t *testing.T) {
	s, _ := testServer(t, &Config{})
	h := secure(t, s, "nyaa.example.com", "ab.example.com")
	for _, tc := range []struct{ host, target, want string }{
		{"192.0.2.10:29300", "/nyaa/api?t=caps", "torznab"},
		{"192.0.2.10:29300", "/ab", "torznab"},
		{"nyaa.example.com", "/api", "torznab"},
		{"ab.example.com", "/", "torznab"},
		{"192.0.2.10:29300", "/healthz", "ui"},
		{"192.0.2.10:29300", "/metrics", "ui"},
		{"192.0.2.10:29300", "/", "ui"},
		{"192.0.2.10:29300", "/library", "ui"},
		{"192.0.2.10:29300", "/api/library", "ui"},
	} {
		t.Run(tc.host+strings.ReplaceAll(tc.target, "/", "_"), func(t *testing.T) {
			w := serve(h, http.MethodGet, tc.host, tc.target, nil)
			got := "ui"
			switch {
			case w.Header().Get(treeHeader) == "torznab":
				got = "torznab"
			case w.Header().Get(treeHeader) == "metrics", strings.HasPrefix(w.Body.String(), `{"status":`):
				got = "ops"
			}
			if got != tc.want {
				t.Errorf("%s %s landed on the %s tree (%d %q), want %s", tc.host, tc.target, got, w.Code, w.Body.String(), tc.want)
			}
		})
	}
}

// keySetNonePresented is a feed with a key set that no request presents.
type keySetNonePresented struct{}

func (keySetNonePresented) Verify(context.Context, string) (uint64, error) {
	return 0, feedkeys.ErrRefused
}

func TestTorznabIgnoresASessionCookie(t *testing.T) {
	ix := indexer.New(&indexer.Config{Keys: keySetNonePresented{}, Upstreams: nyaaOn}, slog.New(slog.DiscardHandler), nil)
	s, _ := testServer(t, &Config{Torznab: ix.Handler()})
	w := serve(secure(t, s), http.MethodGet, "192.0.2.10:29300", "/nyaa/api?t=caps",
		http.Header{"Cookie": {"__Host-seadex_scout_session=a-valid-looking-session"}})
	if body := w.Body.String(); w.Code != http.StatusOK || body != torznabError(100, "Incorrect user credentials") {
		t.Errorf("Torznab with a session cookie and no apikey = %d %q, want exactly the bad-key answer", w.Code, body)
	}
	if w.Header().Get("Set-Cookie") != "" {
		t.Errorf("a Torznab answer set a cookie: %q", w.Header().Get("Set-Cookie"))
	}
}

// torznabError is the whole Torznab error document with code and
// description, as the indexer writes a refusal.
func torznabError(code int, description string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` + "\n" + fmt.Sprintf(`<error code="%d" description="%s"/>`, code, description)
}

// TestTorznabHostCheck: the Torznab tree checks the Host as the UI tree
// does, admitting an IP literal, localhost and a listed name, a nyaa. or
// ab. one included, and refuses any other with 200 and Newznab's code 900
// naming the IP address and where a name is added, logged once, so a
// page on another site cannot reach the feed through a DNS name it controls.
func TestTorznabHostCheck(t *testing.T) {
	s, _ := testServer(t, &Config{})
	h := secure(t, s, "nyaa.lan", "ab.example.com")
	var buf bytes.Buffer
	before := slog.Default() // where httpserver's names log
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	for _, tc := range []struct{ host, target string }{
		{"192.0.2.10:29300", "/nyaa?t=caps"},
		{"[2001:db8::1]:29302", "/ab?t=caps"},
		{"localhost:29302", "/nyaa?t=caps"},
		{"nyaa.lan", "/nyaa?t=caps"},
		{"nyaa.lan:29302", "/api?t=caps"},
		{"ab.example.com", "/api?t=caps"},
	} {
		if w := serve(h, http.MethodGet, tc.host, tc.target, nil); w.Header().Get(treeHeader) != "torznab" {
			t.Errorf("%s %s = %d %q, want the feed", tc.host, tc.target, w.Code, w.Body)
		}
	}
	for _, tc := range []struct{ host, target string }{
		{"rebind.example", "/nyaa?t=caps"},
		{"seadex-scout:29302", "/ab?t=caps&apikey=k"},
		{"nyaa.example.com", "/api?t=caps"},
	} {
		w := serve(h, http.MethodGet, tc.host, tc.target, nil)
		body := w.Body.String()
		if w.Code != http.StatusOK || body != torznabError(900, feedRefusal(wire.CodeHostNotAllowed)) || w.Header().Get(treeHeader) != "" {
			t.Errorf("%s %s = %d %q, want 200 with the feed's host refusal", tc.host, tc.target, w.Code, body)
		}
	}
	if !strings.Contains(feedRefusal(wire.CodeHostNotAllowed), "IP address") || !strings.Contains(feedRefusal(wire.CodeHostNotAllowed), "Settings, Security") {
		t.Errorf("the feed's refusal %q, want the IP address and where a name is added", feedRefusal(wire.CodeHostNotAllowed))
	}
	if n := strings.Count(buf.String(), "httpserver.host.refused"); n != 3 {
		t.Errorf("%d host refusal lines for 3 refusals:\n%s", n, &buf)
	}
}

// bustedKeys is a feed whose keys cannot be read.
type bustedKeys struct{}

func (bustedKeys) Verify(context.Context, string) (uint64, error) {
	return 0, errors.New("the feed keys table cannot be read")
}

// keyK verifies the key "k" alone.
type keyK struct{}

func (keyK) Verify(_ context.Context, presented string) (uint64, error) {
	if presented != "k" {
		return 0, feedkeys.ErrRefused
	}
	return 1, nil
}

// TestTorznabTreeHeaders: every answer of the Torznab tree, the host
// refusal, API Disabled, a fixture's and the feed's own answer to a valid
// key, the feed's refusals (the bad-key answer, the limiter's 429, the
// unreadable keys' 503) and its answer to a recovered panic, carries
// Referrer-Policy: no-referrer, Cache-Control: private, no-store and the
// API policy alone.
func TestTorznabTreeHeaders(t *testing.T) {
	plain, _ := testServer(t, &Config{})
	unset, _ := testServer(t, &Config{Torznab: indexer.New(&indexer.Config{Keys: keyK{}}, slog.New(slog.DiscardHandler), nil).Handler()})
	badKeys, _ := testServer(t, &Config{Torznab: indexer.New(&indexer.Config{Keys: keySetNonePresented{}, Upstreams: nyaaOn}, slog.New(slog.DiscardHandler), nil).Handler()})
	busted, _ := testServer(t, &Config{Torznab: indexer.New(&indexer.Config{Keys: bustedKeys{}, Upstreams: nyaaOn}, slog.New(slog.DiscardHandler), nil).Handler()})
	feed, _ := testServer(t, &Config{Torznab: indexer.New(&indexer.Config{Keys: keyK{}, Upstreams: nyaaOn}, slog.New(slog.DiscardHandler), nil).Handler()})
	// The feed reads its clock first on every request, so a clock that
	// panics is a panic before any answer.
	panics, _ := testServer(t, &Config{Torznab: indexer.New(&indexer.Config{Keys: keyK{}, Upstreams: nyaaOn, Now: func() time.Time { panic("the clock failed") }},
		slog.New(slog.DiscardHandler), nil).Handler()})
	limited := func() *httptest.ResponseRecorder {
		var w *httptest.ResponseRecorder
		for range 20 {
			if w = serve(secure(t, badKeys), http.MethodGet, "192.0.2.10:29300", "/nyaa?t=caps&apikey=wrong", nil); w.Code == http.StatusTooManyRequests {
				break
			}
		}
		return w
	}
	for _, tc := range []struct {
		name string
		w    *httptest.ResponseRecorder
		code int
	}{
		{"the host refusal", serve(secure(t, plain), http.MethodGet, "rebind.example", "/nyaa?t=caps", nil), http.StatusOK},
		{"API Disabled", serve(secure(t, unset), http.MethodGet, "192.0.2.10:29300", "/nyaa?t=caps", nil), http.StatusOK},
		{"a fixture's answer", serve(secure(t, plain), http.MethodGet, "192.0.2.10:29300", "/nyaa?t=caps", nil), http.StatusOK},
		{"the feed's answer", serve(secure(t, feed), http.MethodGet, "192.0.2.10:29300", "/nyaa?t=caps&apikey=k", nil), http.StatusOK},
		{"a recovered panic's answer", serve(secure(t, panics), http.MethodGet, "192.0.2.10:29300", "/nyaa?t=caps&apikey=k", nil), http.StatusOK},
		{"the bad-key answer", serve(secure(t, badKeys), http.MethodGet, "192.0.2.10:29300", "/ab?t=caps&apikey=wrong", nil), http.StatusOK},
		{"the unreadable keys' answer", serve(secure(t, busted), http.MethodGet, "192.0.2.10:29300", "/nyaa?t=caps&apikey=k", nil), http.StatusServiceUnavailable},
		{"the limiter's answer", limited(), http.StatusTooManyRequests},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.w.Code != tc.code {
				t.Fatalf("status %d %q, want %d", tc.w.Code, tc.w.Body, tc.code)
			}
			h := tc.w.Header()
			checkPolicy(t, tc.name, h, wantCSP)
			for k, want := range map[string]string{"Referrer-Policy": "no-referrer", "Cache-Control": "private, no-store", "X-Content-Type-Options": "nosniff"} {
				if got := h.Values(k); len(got) != 1 || got[0] != want {
					t.Errorf("%s = %q, want exactly %q", k, got, want)
				}
			}
			if h.Get("Pragma") != "" {
				t.Errorf("Pragma = %q, want none", h.Get("Pragma"))
			}
		})
	}
	if w := serve(secure(t, panics), http.MethodGet, "192.0.2.10:29300", "/nyaa?t=caps&apikey=k", nil); !strings.Contains(w.Body.String(), `code="900"`) {
		t.Errorf("the panicking feed answered %q, want the recovered panic's code 900", w.Body)
	}
}

// TestTorznabRefusesANonCanonicalPath: a feed path with a doubled slash or
// a dot segment gets the Torznab refusal at 200, never the mux's cleaning
// redirect, whose Location would repeat the query and so the key; a
// canonical path still reaches the feed.
func TestTorznabRefusesANonCanonicalPath(t *testing.T) {
	s, _ := testServer(t, &Config{Torznab: indexer.New(&indexer.Config{Keys: keyK{}, Upstreams: nyaaOn}, slog.New(slog.DiscardHandler), nil).Handler()})
	for _, path := range []string{"//nyaa?t=caps&apikey=k", "/nyaa//api?t=caps&apikey=k", "/nyaa/./api?t=caps&apikey=k", "/ab/../nyaa?t=caps&apikey=k"} {
		w := serve(secure(t, s), http.MethodGet, "192.0.2.10:29300", path, nil)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `code="900"`) || w.Header().Get("Location") != "" {
			t.Errorf("GET %s = %d Location %q %q, want 200 and the code 900 refusal", path, w.Code, w.Header().Get("Location"), w.Body)
		}
	}
	if w := serve(secure(t, s), http.MethodGet, "192.0.2.10:29300", "/nyaa?t=caps&apikey=k", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<caps>") {
		t.Errorf("GET /nyaa?t=caps = %d %q, want the caps answer", w.Code, w.Body)
	}
}

func TestUIHostCheck(t *testing.T) {
	s, _ := testServer(t, &Config{})
	h := secure(t, s, "nas.lan", "seadex.example.com")
	for _, host := range []string{"192.0.2.10:29300", "[2001:db8::1]:29302", "localhost:29302", "nas.lan", "NAS.lan:29302", "seadex.example.com"} {
		t.Run("admits "+host, func(t *testing.T) {
			w := serve(h, http.MethodGet, host, "/api/openapi.json", nil)
			if w.Code != http.StatusOK {
				t.Errorf("Host %s = %d %q, want 200", host, w.Code, w.Body.String())
			}
		})
	}
	t.Run("nothing listed", func(t *testing.T) {
		bare, _ := testServer(t, &Config{})
		for _, host := range []string{"192.0.2.10:29300", "[2001:db8::1]:29302", "localhost:29302"} {
			if w := serve(secure(t, bare), http.MethodGet, host, "/api/openapi.json", nil); w.Code != http.StatusOK {
				t.Errorf("Host %s with nothing listed = %d %q, want 200", host, w.Code, w.Body.String())
			}
		}
		if w := serve(secure(t, bare), http.MethodGet, "seadex-scout:29302", "/api/openapi.json", nil); w.Code != http.StatusForbidden {
			t.Errorf("Host seadex-scout:29302 with nothing listed = %d, want 403", w.Code)
		}
	})
	t.Run("refuses rebind.example", func(t *testing.T) {
		w := serve(h, http.MethodGet, "rebind.example", "/api/openapi.json", nil)
		env := decodeEnvelope(t, w.Body)
		if w.Code != http.StatusForbidden || env.Code != wire.CodeHostNotAllowed {
			t.Errorf("Host rebind.example = %d %s, want 403 host_not_allowed", w.Code, env.Code)
		}
		if !strings.Contains(env.Remediation, "Settings, Security") {
			t.Errorf("remediation %q does not say where a name is added", env.Remediation)
		}
	})
	t.Run("refuses the HTML routes too", func(t *testing.T) {
		if w := serve(h, http.MethodGet, "rebind.example", "/library", nil); w.Code != http.StatusForbidden {
			t.Errorf("GET /library from rebind.example = %d, want 403", w.Code)
		}
	})
	t.Run("the Torznab feed refuses in its own error", func(t *testing.T) {
		w := serve(h, http.MethodGet, "rebind.example", "/nyaa/api?t=caps", nil)
		if w.Code != http.StatusOK || w.Body.String() != torznabError(900, feedRefusal(wire.CodeHostNotAllowed)) {
			t.Errorf("GET /nyaa/api from rebind.example = %d %q, want 200 with the feed's host refusal", w.Code, w.Body)
		}
	})
	for _, target := range []string{"/healthz", "/metrics"} {
		t.Run("refuses "+strings.TrimPrefix(target, "/")+" too", func(t *testing.T) {
			if w := serve(h, http.MethodGet, "rebind.example", target, nil); w.Code != http.StatusForbidden {
				t.Errorf("GET %s from rebind.example = %d, want 403", target, w.Code)
			}
		})
	}
}

func TestNonCanonicalPathRefused(t *testing.T) {
	s, _ := testServer(t, &Config{})
	for _, target := range []string{"//api/library", "/api/%2e%2e/health", "//library"} {
		t.Run(target, func(t *testing.T) {
			w := serve(secure(t, s), http.MethodGet, "192.0.2.10:29300", target, nil)
			if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
				t.Fatalf("GET %s = %d Location %q, want 400 and no redirect", target, w.Code, w.Header().Get("Location"))
			}
			if env := decodeEnvelope(t, w.Body); string(env.Code) != "non_canonical_path" {
				t.Errorf("GET %s answered %s, want non_canonical_path", target, env.Code)
			}
		})
	}
}

func TestUIChainHeaders(t *testing.T) {
	plain, _ := testServer(t, &Config{})
	t.Run("api answer", func(t *testing.T) {
		w := serve(secure(t, plain), http.MethodGet, "192.0.2.10:29300", "/api/openapi.json", nil)
		for k, want := range map[string]string{
			"Content-Security-Policy": wantCSP,
			"Referrer-Policy":         "no-referrer",
			"X-Content-Type-Options":  "nosniff",
			"Cache-Control":           "no-store",
		} {
			if got := w.Header().Get(k); got != want {
				t.Errorf("%s = %q, want %q", k, got, want)
			}
		}
		if w.Header().Get("X-Request-Id") == "" {
			t.Error("no X-Request-Id")
		}
		if got := w.Header().Get("Strict-Transport-Security"); !strings.HasPrefix(got, "max-age=31536000") {
			t.Errorf("Strict-Transport-Security = %q, want a year on the HTTPS port", got)
		}
	})
	t.Run("an error answer carries the request id it names", func(t *testing.T) {
		w := serve(secure(t, plain), http.MethodGet, "192.0.2.10:29300", "/api/no-such-route", nil)
		env := decodeEnvelope(t, w.Body)
		if env.RequestID == "" || env.RequestID != w.Header().Get("X-Request-Id") {
			t.Errorf("request_id %q, header %q", env.RequestID, w.Header().Get("X-Request-Id"))
		}
	})
	t.Run("a shell and an asset keep SPA's page policy", func(t *testing.T) {
		policy, err := httpserver.SPAPolicy(nil)
		if err != nil {
			t.Fatal(err)
		}
		ui, _ := testServer(t, &Config{UI: fixtureSPA(t)})
		for _, target := range []string{"/library", "/" + fixtureAsset} {
			w := serve(secure(t, ui), http.MethodGet, "192.0.2.10:29300", target, nil)
			if w.Code != http.StatusOK {
				t.Fatalf("GET %s = %d %q, want 200", target, w.Code, w.Body)
			}
			checkPolicy(t, "GET "+target, w.Header(), policy)
		}
	})
}

// fixtureAsset is fixtureSPA's one script.
const fixtureAsset = "assets/app-FIXTURE.js"

// fixtureSPA is go/httpserver's SPA over a one-page bundle: index.html for
// /library and fixtureAsset.
func fixtureSPA(t *testing.T) http.Handler {
	t.Helper()
	files := fstest.MapFS{
		"index.html": {Data: []byte(`<!doctype html><html lang="en"><head><title>fixture</title><script type="module" src="/` + fixtureAsset + `"></script></head><body></body></html>`)},
		fixtureAsset: {Data: []byte("export {};\n")},
	}
	b := httpserver.Bundle{Files: map[string]string{}, Entries: []httpserver.BundleEntry{{Name: "app", Kind: httpserver.BundleModule, Path: fixtureAsset}}}
	for name, f := range files {
		sum := sha256.Sum256(f.Data)
		b.Files[name] = hex.EncodeToString(sum[:])
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	files[httpserver.BundlePath] = &fstest.MapFile{Data: raw}
	h, err := httpserver.SPA(httpserver.SPAConfig{
		Assets: files, Errors: Responder(), Logger: slog.New(slog.DiscardHandler), APIPrefix: "/api",
		Pages: []httpserver.Page{{Name: "library", Pattern: "/library"}},
	})
	if err != nil {
		t.Fatalf("SPA: %v", err)
	}
	return h
}

// TestAPIPolicy: every app-tree answer that is not a page, the chain's own
// refusals and the hold state's included, carries the API policy alone.
func TestAPIPolicy(t *testing.T) {
	s, _ := testServer(t, &Config{})
	held, _ := testServer(t, &Config{Hold: "damaged"})
	for _, tc := range []struct {
		h                          http.Handler
		name, method, host, target string
	}{
		{name: "the API document", h: secure(t, s), method: http.MethodGet, target: wirespec.Prefix + "/openapi.json"},
		{name: "a 404 under the API prefix", h: secure(t, s), method: http.MethodGet, target: wirespec.Prefix + "/no-such-route"},
		{name: "a 404 under /api/", h: secure(t, s), method: http.MethodGet, target: "/api/no-such-route"},
		{name: "a host-check refusal", h: secure(t, s), method: http.MethodGet, host: "rebind.example", target: wirespec.Prefix + "/openapi.json"},
		{name: "a password sign-in", h: secure(t, s), method: http.MethodPost, target: wirespec.Prefix + "/auth/login/password"},
		{name: "the hold state's 503", h: secure(t, held), method: http.MethodGet, target: "/library"},
		{name: "the hold state's 503 on the feed", h: secure(t, held), method: http.MethodGet, target: "/nyaa?t=caps"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := serve(tc.h, tc.method, cmp.Or(tc.host, "192.0.2.10:29300"), tc.target, nil)
			checkPolicy(t, fmt.Sprintf("%s %s = %d", tc.method, tc.target, w.Code), w.Header(), wantCSP)
		})
	}
}

// TestPeopleUnreadable: while the file of the people cannot be read every call
// answers so, and the feed, the pages and the ops listener go on.
func TestPeopleUnreadable(t *testing.T) {
	cfg := &Config{Log: slog.New(slog.DiscardHandler), Torznab: treeHandler("torznab"), UI: treeHandler("page")}
	if cfg.Keys == nil {
		cfg.Keys = sealed.NewEphemeral()
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"/api/library", "/api/auth/state", "/api/openapi.json", "/.well-known/change-password"} {
		w := serve(secure(t, s), http.MethodGet, "192.0.2.10:29300", target, nil)
		if env := decodeEnvelope(t, w.Body); w.Code != http.StatusServiceUnavailable || env.Code != wire.CodeAccountsUnavailable {
			t.Errorf("GET %s = %d %s, want 503 accounts_unavailable", target, w.Code, env.Code)
		}
	}
	if w := serve(plainPort(t, s), http.MethodGet, "192.0.2.10:29302", "/nyaa?t=caps&apikey=k", nil); w.Header().Get(treeHeader) != "torznab" {
		t.Errorf("the feed on the plain port = %d %q, want its answer", w.Code, w.Body)
	}
	if w := serve(secure(t, s), http.MethodGet, "192.0.2.10:29300", "/", nil); w.Header().Get(treeHeader) != "page" {
		t.Errorf("GET / = %d, want the page", w.Code)
	}
	if w := serve(s.healthz, http.MethodGet, "192.0.2.10:29301", "/healthz", nil); w.Code != http.StatusOK {
		t.Errorf("GET /healthz on the ops listener = %d", w.Code)
	}
}

// TestPlainPort: a direct caller from the home network reaches the feed's two
// paths with the feed's own key alone, and nothing else but the way to HTTPS.
// gatewayPeer is a caller with the address of this machine's default gateway,
// which is what a container sees of whoever comes through a published port.
func gatewayPeer(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("/proc/net/route")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(b)) {
		f := strings.Fields(line)
		if len(f) < 3 || f[1] != "00000000" || f[2] == "00000000" {
			continue
		}
		raw, err := hex.DecodeString(f[2])
		if err != nil || len(raw) != 4 {
			t.Fatalf("the default route %q", line)
		}
		slices.Reverse(raw)
		return net.JoinHostPort(net.IP(raw).String(), "40000")
	}
	t.Skip("this machine has no default route")
	return ""
}

func TestPlainPort(t *testing.T) {
	s, _ := testServer(t, &Config{})
	const lan, abroad = "192.168.1.20:40000", "198.51.100.7:40000"
	ask := func(method, peer, host, target string, hdr http.Header) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, nil)
		r.RemoteAddr, r.Host = peer, host
		maps.Copy(r.Header, hdr)
		w := httptest.NewRecorder()
		plainPort(t, s, "seadex-scout", "nyaa.lan").ServeHTTP(w, r)
		return w
	}
	t.Run("the feed", func(t *testing.T) {
		for _, host := range []string{"192.168.1.5:29302", "seadex-scout:29302"} {
			for _, target := range []string{"/nyaa/api?t=caps&apikey=k", "/ab?t=caps&apikey=k"} {
				w := ask(http.MethodGet, lan, host, target, nil)
				if w.Header().Get(treeHeader) != "torznab" || w.Header().Get("Cache-Control") != "private, no-store" {
					t.Errorf("%s%s = %d %q %q, want the feed, private and not stored", host, target, w.Code, w.Body, w.Header().Get("Cache-Control"))
				}
			}
		}
	})
	t.Run("what the gate refuses of the feed is Torznab's own error, and no page and no redirect", func(t *testing.T) {
		for name, w := range map[string]*httptest.ResponseRecorder{
			"a caller from outside":        ask(http.MethodGet, abroad, "192.168.1.5:29302", "/nyaa?t=caps&apikey=k", nil),
			"an API key of the app beside": ask(http.MethodGet, lan, "192.168.1.5:29302", "/nyaa?t=caps", http.Header{"Authorization": {"Bearer made-up"}}),
			"an unknown name":              ask(http.MethodGet, lan, "rebind.example", "/nyaa?t=caps&apikey=k", nil),
			"a path written another way":   ask(http.MethodGet, lan, "192.168.1.5:29302", "/nyaa//api?t=caps&apikey=k", nil),
		} {
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `<error code="900"`) || w.Header().Get("Location") != "" || w.Header().Get(treeHeader) != "" {
				t.Errorf("%s = %d %q to %q, want 200 with the feed's error", name, w.Code, w.Body, w.Header().Get("Location"))
			}
		}
	})
	t.Run("a caller behind the container's gateway can be anybody", func(t *testing.T) {
		w := ask(http.MethodGet, gatewayPeer(t), "192.168.1.5:29302", "/nyaa?t=caps&apikey=k", nil)
		if !strings.Contains(w.Body.String(), `<error code="900"`) || !strings.Contains(w.Body.String(), "on the same server") {
			t.Errorf("the feed = %d %q, want it refused with the way for a program on the same server", w.Code, w.Body)
		}
	})
	t.Run("everything else leads to HTTPS", func(t *testing.T) {
		for _, target := range []string{"/", "/library", "/api/library", "/NYAA?t=caps"} {
			if w := ask(http.MethodGet, lan, "192.168.1.5:29302", target, nil); w.Code != http.StatusPermanentRedirect || w.Header().Get("Location") != "https://192.168.1.5:29300"+target {
				t.Errorf("GET %s = %d to %q, want 308 to the HTTPS port", target, w.Code, w.Header().Get("Location"))
			}
		}
		if w := ask(http.MethodGet, lan, "nyaa.lan", "/api?t=caps", nil); w.Header().Get(treeHeader) != "" {
			t.Errorf("the feed named by its host = %d %q, want no feed on the plain port", w.Code, w.Body)
		}
	})
	t.Run("a key or a write over plain HTTP is refused", func(t *testing.T) {
		for name, w := range map[string]*httptest.ResponseRecorder{
			"a key":   ask(http.MethodGet, lan, "192.168.1.5:29302", "/api/library", http.Header{"Authorization": {"Bearer made-up"}}),
			"a write": ask(http.MethodPost, lan, "192.168.1.5:29302", "/api/passes", nil),
		} {
			if env := decodeEnvelope(t, w.Body); w.Code != http.StatusForbidden || env.Code != wire.CodeAuthHTTPSRequired {
				t.Errorf("%s = %d %s, want 403 auth_https_required", name, w.Code, env.Code)
			}
		}
	})
}

func TestGate401PointsAtTheContract(t *testing.T) {
	s, _ := testServer(t, &Config{})
	r := httptest.NewRequest(http.MethodGet, "https://192.0.2.10:29300"+wirespec.Prefix+"/library", nil)
	w := httptest.NewRecorder()
	secure(t, s).ServeHTTP(w, r)
	if env := decodeEnvelope(t, w.Body); w.Code != http.StatusUnauthorized || env.Code != access.CodeAuthRequired {
		t.Fatalf("= %d %s, want 401 auth_required", w.Code, env.Code)
	}
	if got := w.Header().Values("Link"); !slices.Equal(got, []string{descriptionLinks}) {
		t.Errorf("Link = %q, want only %q", got, descriptionLinks)
	}
	if got := w.Header().Get("WWW-Authenticate"); !strings.HasPrefix(got, "Bearer realm=") {
		t.Errorf("WWW-Authenticate = %q, want a Bearer challenge", got)
	}
}

// TestUnsafeRoutesRefuse: a write meets the host check, then, carrying the
// session cookie, the same-origin check, then the wire version it names;
// a key's write carries no cookie, so only its wire version is checked.
func TestUnsafeRoutesRefuse(t *testing.T) {
	f := newReadsFixture(t)
	session := f.as
	key, _ := f.creds.bearer(t, time.Time{}, allOfThe...)
	for _, tc := range []struct {
		hdr  http.Header
		as   caller
		name string
		host string
		code errcode.Code
	}{
		{name: "another host", as: session, host: "rebind.example", code: wire.CodeHostNotAllowed},
		{name: "a cross-site page", as: session, hdr: http.Header{"Sec-Fetch-Site": {"cross-site"}}, code: codeCrossOriginRefused},
		{name: "another origin", as: session, hdr: http.Header{"Origin": {"https://evil.example"}}, code: codeCrossOriginRefused},
		{name: "its own origin", as: session, hdr: http.Header{"Origin": {"https://192.0.2.10:29300"}}},
		{name: "a session on another wire version", as: session, hdr: http.Header{"Wire-Version": {"2.0"}}, code: httpwire.CodeWireMismatch},
		{name: "a session on this wire version", as: session, hdr: http.Header{"Wire-Version": {wireVersion}}},
		{name: "a session naming no wire version", as: session},
		{name: "a key on another wire version", as: key, hdr: http.Header{"Wire-Version": {"2.0"}}, code: httpwire.CodeWireMismatch},
		{name: "a key from a cross-site page", as: key, hdr: http.Header{"Sec-Fetch-Site": {"cross-site"}}},
		{name: "a key naming no wire version", as: key},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.as = tc.as
			r := httptest.NewRequest(http.MethodPost, wirespec.Prefix+"/store/verify", nil)
			r.Host = cmp.Or(tc.host, "192.0.2.10:29300")
			maps.Copy(r.Header, tc.hdr)
			w := f.serve(t, r)
			if tc.code == "" {
				if w.Code != http.StatusOK {
					t.Errorf("status %d %q, want 200", w.Code, w.Body.String())
				}
				return
			}
			env := decodeEnvelope(t, w.Body)
			want, _ := wirespec.Catalog.Lookup(tc.code)
			if w.Code != want.Status || env.Code != tc.code {
				t.Errorf("= %d %s, want %d %s", w.Code, env.Code, want.Status, tc.code)
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("the refusal's Cache-Control = %q", w.Header().Get("Cache-Control"))
			}
		})
	}
}

// TestAccessLogNamesTheClient: the line has the caller a trusted proxy names,
// and the peer itself where no trusted one does; it names the route by its
// pattern, never what the caller typed.
func TestAccessLogNamesTheClient(t *testing.T) {
	s, buf := testServer(t, &Config{})
	behind := overHTTPSAlone(asked(t, s, "a proxy", &httpserver.PortSettings{TrustedProxies: []string{"172.18.0.2"}}).https)
	for _, tc := range []struct{ name, remote, xff, want string }{
		{name: "a direct LAN peer", remote: "192.168.1.50:40000", want: "192.168.1.50"},
		{name: "a proxy that hands on a LAN client", remote: "172.18.0.2:40000", xff: "192.168.1.50", want: "192.168.1.50"},
		{name: "an unlisted peer sending X-Forwarded-For", remote: "192.168.1.60:40000", xff: "10.9.9.9", want: "192.168.1.60"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf.Reset()
			r := httptest.NewRequest(http.MethodGet, "/api/entries/424242", nil)
			r.Host, r.RemoteAddr = "192.0.2.10:29300", tc.remote
			if tc.xff != "" {
				r.Header.Set("X-Forwarded-For", tc.xff)
				r.Header.Set("X-Forwarded-Proto", "https")
			}
			behind.ServeHTTP(httptest.NewRecorder(), r)
			if l := buf.String(); !strings.Contains(l, "client_ip="+tc.want) || strings.Contains(l, "424242") || !strings.Contains(l, "/api/entries/{al_id}") {
				t.Errorf("the line, want client_ip=%s and the route's pattern alone:\n%s", tc.want, l)
			}
		})
	}
}

// TestAccessLogSaysWhichArr: the log has the values of a route that somebody looks for, and of no
// other part, nor an address that no route has, since either can be a key that was pasted there.
func TestAccessLogSaysWhichArr(t *testing.T) {
	s, buf := testServer(t, &Config{})
	for asked, want := range map[string]string{
		"/api/status/components/arr:sonarr":      "path=/api/status/components/arr:sonarr ",
		"/api/status/components/store":           "path=/api/status/components/store ",
		"/api/status/components/made-up-key":     "path=/api/status/components/{component} ",
		"/api/status/components/arr:made-up-key": "path=/api/status/components/{component} ",
		"/api/made-up-key":                       "path=\"(no route)\" ",
	} {
		buf.Reset()
		serve(secure(t, s), http.MethodGet, "192.0.2.10:29300", asked, nil)
		if l := buf.String(); !strings.Contains(l, want) || strings.Contains(l, "made-up-key") {
			t.Errorf("GET %s is logged as %s, want %s", asked, l, want)
		}
	}
}

// TestRecovererAnswersTheEnvelope pins chain step 3: a handler's panic is a
// logged 500 in the app's envelope, not net/http's dropped connection.
func TestRecovererAnswersTheEnvelope(t *testing.T) {
	s, buf := testServer(t, &Config{UI: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'")
		panic("boom")
	})})
	w := serve(secure(t, s), http.MethodGet, "192.0.2.10:29300", "/library", nil)
	env := decodeEnvelope(t, w.Body)
	if w.Code != http.StatusInternalServerError || env.Code != wire.CodeInternal {
		t.Errorf("a panic answered %d %s, want 500 internal_error", w.Code, env.Code)
	}
	checkPolicy(t, "the recovered 500", w.Header(), wantCSP)
	if l := buf.String(); !strings.Contains(l, "level=ERROR") || !strings.Contains(l, "httpserver.handler.panicked") || strings.Contains(l, "boom") {
		t.Errorf("the panic was not logged at ERROR by its type alone:\n%s", l)
	}
}

// TestMetricsUnset is the server before a metrics handler is wired:
// /metrics answers 404 on the ops listener and the table still binds.
func TestMetricsUnset(t *testing.T) {
	cfg := &Config{Log: slog.New(slog.DiscardHandler)}
	if cfg.Keys == nil {
		cfg.Keys = sealed.NewEphemeral()
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New with no metrics handler: %v", err)
	}
	if w := serve(s.metrics, http.MethodGet, "192.0.2.10:29301", "/metrics", nil); w.Code != http.StatusNotFound {
		t.Errorf("GET /metrics = %d, want 404", w.Code)
	}
}
