package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/slogx"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/gates"
	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// TestValidateInvocation covers the gate that runs before the health fast
// path: one known subcommand at most (a `poll typo` must never run a real poll
// or report healthy), and the error names the valid invocations. main maps a
// non-nil error to exit 2.
func TestValidateInvocation(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr bool
	}{
		{"no arguments", nil, false},
		{"one subcommand", []string{"poll"}, false},
		{"daemon", []string{"daemon"}, false},
		{"health", []string{"health"}, false},
		{"an unknown subcommand", []string{"indexer"}, true},
		{"report is an unknown subcommand", []string{"report"}, true},
		{"poll a full check", []string{"poll", "--full"}, false},
		{"poll a re-evaluate", []string{"poll", "--reevaluate"}, false},
		{"the retired library refresh", []string{"poll", "--library"}, true},
		{"trailing argument", []string{"poll", "typo"}, true},
		{"two poll flags", []string{"poll", "--full", "--reevaluate"}, true},
		{"a poll flag on another subcommand", []string{"daemon", "--full"}, true},
		{"trailing argument after health", []string{"health", "typo"}, true},
		{"store restore a backup", []string{"store", "restore", "/config/backups/b.db"}, false},
		{"store reset", []string{"store", "reset"}, false},
		{"store alone", []string{"store"}, true},
		{"store restore without a backup", []string{"store", "restore"}, true},
		{"store restore two backups", []string{"store", "restore", "a.db", "b.db"}, true},
		{"store reset with an argument", []string{"store", "reset", "now"}, true},
		{"an unknown store command", []string{"store", "compact"}, true},
		{"admin temporary-password", []string{"admin", "temporary-password"}, false},
		{"admin temporary-password keeping keys", []string{"admin", "temporary-password", "--keep-keys"}, false},
		{"the removed admin reset-password", []string{"admin", "reset-password"}, true},
		{"the removed admin reset-password keeping keys", []string{"admin", "reset-password", "--keep-keys"}, true},
		{"the removed admin enable-password-login", []string{"admin", "enable-password-login"}, true},
		{"the removed admin key create", []string{"admin", "key", "create", "--label", "x", "--scope", "read"}, true},
		{"admin setup-token", []string{"admin", "setup-token"}, false},
		{"admin alone", []string{"admin"}, true},
		{"admin temporary-password naming a user", []string{"admin", "temporary-password", "owner"}, true},
		{"the retired admin sessions revoke-all", []string{"admin", "sessions", "revoke-all"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateInvocation(tt.args)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateInvocation(%v) = %v, wantErr %v", tt.args, err, tt.wantErr)
			}
		})
	}
}

// TestRunHealthProbeNotApplicable: any invocation other than exactly `health`
// reports false, so main continues with normal startup.
func TestRunHealthProbeNotApplicable(t *testing.T) {
	for _, args := range [][]string{nil, {"poll"}, {"report"}, {"daemon"}, {"health", "typo"}} {
		if _, ok := runHealthProbe(args); ok {
			t.Errorf("runHealthProbe(%v) handled it, want not the health subcommand", args)
		}
	}
}

// TestHealthProbe: the health subcommand exits 0 only when /healthz on
// OPS_LISTEN_ADDR's address answers 2xx. Serial: it sets the environment.
func TestHealthProbe(t *testing.T) {
	answering := func(code int) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/healthz" {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(code)
		}))
		t.Cleanup(srv.Close)
		return srv.Listener.Addr().String()
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	unbound := ln.Addr().String()
	_ = ln.Close()
	cases := []struct {
		name, addr string
		want       int
	}{
		{"nothing listens", unbound, 1},
		{"healthz answers 200", answering(http.StatusOK), 0},
		{"healthz answers 503", answering(http.StatusServiceUnavailable), 1},
		{"an address with no port", "localhost", 1},
		{"the daemon's parse cuts edge spaces", " " + answering(http.StatusOK) + "\n", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(server.OpsListenVar, tc.addr)
			code, ok := runHealthProbe([]string{"health"})
			if !ok || code != tc.want {
				t.Errorf("runHealthProbe(health) on %s = %d, %t; want %d, true", tc.addr, code, ok, tc.want)
			}
		})
	}
}

// TestHealthzFollowsReadyAndClose: the composed daemon's /healthz answers 503
// from the bind until the owner's first set after Ready, and again after Close.
func TestHealthzFollowsReadyAndClose(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	const starting = "seadex-scout is starting or stopping"
	if code, body := getHealthz(t, p.c.server); code != http.StatusServiceUnavailable || !strings.Contains(body, starting) {
		t.Errorf("/healthz before Ready = %d %s, want 503 naming %q", code, body, starting)
	}
	ownHealth(t.Context(), p.deps.marks)
	p.deps.marks.Ready()
	if code, body := waitHealthz(t, p.c.server, http.StatusOK); code != http.StatusOK || body != `{"status":"ok"}` {
		t.Errorf("/healthz after Ready = %d %s, want 200 {\"status\":\"ok\"}", code, body)
	}
	p.deps.marks.Close()
	if code, body := getHealthz(t, p.c.server); code != http.StatusServiceUnavailable || !strings.Contains(body, starting) {
		t.Errorf("/healthz after Close = %d %s, want 503 naming %q", code, body, starting)
	}
}

// The owner ownHealth runs sets the status healthy once Ready, and
// cancelling its context fails it with the starting-or-stopping sentence for
// good, a later Ready included.
func TestOwnHealthDrainsOnCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		marks := healthmark.New()
		ownHealth(ctx, marks)
		marks.Ready()
		time.Sleep(10 * time.Second)
		if got := failingHealth(marks); len(got) != 0 {
			t.Fatalf("failing health checks before cancel = %v, want none", got)
		}
		cancel()
		synctest.Wait()
		if got := failingHealth(marks); !slices.Equal(got, []string{"seadex-scout is starting or stopping"}) {
			t.Errorf("failing health checks after cancel = %v, want the status's sentence", got)
		}
		marks.Ready()
		time.Sleep(10 * time.Second)
		if got := failingHealth(marks); len(got) == 0 {
			t.Error("Ready after cancel made the status healthy; the drain is for good")
		}
	})
}

// TestArrClientHelpersReturnNilInterface pins the typed-nil guard: passing a
// nil *sonarr.Client/*radarr.Client straight into the interface field would
// produce a NON-nil interface holding a nil pointer, and the walker would then
// call through it and panic. The helpers exist to return a true nil interface.
func TestArrClientHelpersReturnNilInterface(t *testing.T) {
	if got := sonarrClient(nil, nil); got != nil {
		t.Errorf("sonarrClient(nil) = %v, want nil interface", got)
	}
	if got := radarrClient(nil, nil); got != nil {
		t.Errorf("radarrClient(nil) = %v, want nil interface", got)
	}
}

// flakyArr serves routes plus path, which answers 503 with the detection's
// X-Application-Version (and Retry-After when set) to its first fails requests
// and 200 [] after; the counter is path's request count.
func flakyArr(t *testing.T, routes map[string]arrRoute, path string, fails int32, retryAfter string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var sends atomic.Int32
	version := routes["/api"].version
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == path {
			w.Header().Set("X-Application-Version", version)
			if sends.Add(1) <= fails {
				if retryAfter != "" {
					w.Header().Set("Retry-After", retryAfter)
				}
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, "[]")
			return
		}
		rt, ok := routes[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Application-Version", rt.version)
		w.WriteHeader(rt.code)
		_, _ = io.WriteString(w, rt.body)
	}))
	t.Cleanup(srv.Close)
	return srv, &sends
}

// TestNewArrSetSendsOnce: each arr client is built with one attempt, its
// gate being the retry policy, so a 503 with no Retry-After costs one request.
func TestNewArrSetSendsOnce(t *testing.T) {
	tests := []struct {
		routes func() map[string]arrRoute
		read   func(ctx context.Context, a *arrSet) error
		conn   func(url string) *settings.Connections
		name   string
		path   string
	}{
		{
			name: "sonarr", routes: sonarr4Routes, path: "/api/v3/series",
			conn: func(url string) *settings.Connections {
				return &settings.Connections{Sonarr: settings.Arr{Enabled: true, URL: url}}
			},
			read: func(ctx context.Context, a *arrSet) error {
				return a.sonarrBind.Call(ctx, callgate.Background, func(ctx context.Context) error {
					_, err := a.sonarr.Series(ctx)
					return err
				})
			},
		},
		{
			name: "radarr", routes: radarrRoutes, path: "/api/v3/movie",
			conn: func(url string) *settings.Connections {
				return &settings.Connections{Radarr: settings.Arr{Enabled: true, URL: url}}
			},
			read: func(ctx context.Context, a *arrSet) error {
				return a.radarrBind.Call(ctx, callgate.Background, func(ctx context.Context) error {
					_, err := a.radarr.Movies(ctx)
					return err
				})
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv, sends := flakyArr(t, tc.routes(), tc.path, 1<<20, "")
			a := newTestArrSet(t, tc.conn(srv.URL), &harnessKeys)
			if err := tc.read(t.Context(), &a); err == nil {
				t.Error("read = nil, want the 503")
			}
			if n := sends.Load(); n != 1 {
				t.Errorf("%s sends = %d, want 1", tc.path, n)
			}
		})
	}
}

// TestConfigureLoggerAppliesLevel pins the configured level onto the default
// logger. Serial: mutates slog.Default.
func TestConfigureLoggerAppliesLevel(t *testing.T) {
	capture.SwapDefault(t, slog.Default())

	configureLogger(io.Discard, slog.LevelWarn, slogx.JSON)
	ctx := t.Context()
	if slog.Default().Enabled(ctx, slog.LevelDebug) {
		t.Error("Debug enabled at level=warn, want disabled")
	}
	if !slog.Default().Enabled(ctx, slog.LevelWarn) {
		t.Error("Warn disabled at level=warn, want enabled")
	}

	configureLogger(io.Discard, slog.LevelDebug, slogx.Text)
	if !slog.Default().Enabled(ctx, slog.LevelDebug) {
		t.Error("Debug disabled at level=debug, want enabled")
	}
}

// TestInstallLoggerInitialLevel pins installLogger's documented contract: the
// pre-config default handler emits at Info (so first-boot and config-parse
// warnings are visible on the container log stream) and not at Debug, until
// configureLogger applies the configured level. Serial: mutates slog.Default.
func TestInstallLoggerInitialLevel(t *testing.T) {
	capture.SwapDefault(t, slog.Default())

	installLogger()
	ctx := t.Context()
	if slog.Default().Enabled(ctx, slog.LevelDebug) {
		t.Error("Debug enabled before config is read, want the documented Info floor")
	}
	if !slog.Default().Enabled(ctx, slog.LevelInfo) {
		t.Error("Info disabled before config is read, want enabled (config-parse warnings must emit)")
	}
}

// TestFeedWriter pins the nil-when-unconfigured contract through the real
// composition-root gate: the compare cycle does feed work iff at least one
// Prowlarr Torznab URL is set in the Indexer part, so buildIndexer builds the
// served feed, and the returned cleanup is a callable no-op when it is not.
func TestFeedWriter(t *testing.T) {
	tests := []struct {
		name    string
		nyaaURL string
		abURL   string
		wantNil bool
	}{
		{name: "both empty skips feed work", wantNil: true},
		{name: "Nyaa URL enables feed work", nyaaURL: "http://prowlarr:9696/22/api"},
		{name: "AnimeBytes URL enables feed work", abURL: "http://prowlarr:9696/2/api"},
		{name: "both URLs enable feed work", nyaaURL: "http://prowlarr:9696/22/api", abURL: "http://prowlarr:9696/2/api"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ix := &settings.Indexer{NyaaTorznabURL: tt.nyaaURL, ABTorznabURL: tt.abURL}
			bi := indexerOnStore(t, ix, &testSecrets{})
			t.Cleanup(bi.cleanup)
			up := upstreamConfig(ix, (&testSecrets{}).held(), outbound{})
			fw, cleanup := feedWriter(&up, nil, slog.Default(), openedStore{}, bi.feed, time.Now)
			t.Cleanup(cleanup)
			if gotNil := fw == nil; gotNil != tt.wantNil {
				t.Errorf("feedWriter(nyaa=%q, ab=%q) nil = %v, want %v", tt.nyaaURL, tt.abURL, gotNil, tt.wantNil)
			}
		})
	}
}

// TestUpstreamConfig pins the settings-and-secrets mapping onto the indexer's
// upstreams, shared by the feed writer and the feed server, so a swapped or
// dropped field in the wiring cannot route Nyaa searches at the AB endpoint or
// hand the wrong credential to an upstream.
func TestUpstreamConfig(t *testing.T) {
	ix := &settings.Indexer{NyaaTorznabURL: "http://prowlarr:9696/22/api", ABTorznabURL: "http://prowlarr:9696/2/api"}
	keys := &testSecrets{prowlarrKey: "pk-3x", abPasskey: "ab-4y", feedKey: "fk-5z"}
	got := upstreamConfig(ix, keys.held(), outbound{})
	if got.NyaaTorznabURL != ix.NyaaTorznabURL {
		t.Errorf("NyaaTorznabURL = %q, want %q", got.NyaaTorznabURL, ix.NyaaTorznabURL)
	}
	if got.ABTorznabURL != ix.ABTorznabURL {
		t.Errorf("ABTorznabURL = %q, want %q", got.ABTorznabURL, ix.ABTorznabURL)
	}
	if got.ProwlarrAPIKey != keys.prowlarrKey {
		t.Errorf("ProwlarrAPIKey = %q, want %q", got.ProwlarrAPIKey, keys.prowlarrKey)
	}
	if got.ABPasskey != keys.abPasskey {
		t.Errorf("ABPasskey = %q, want %q", got.ABPasskey, keys.abPasskey)
	}
}

// TestNewArrSet pins which arrs a configuration walks: an arr is walked only
// while it is enabled with a URL and its API key is set; an enabled arr with
// no key is logged by its variable's name and left off, never failing boot.
// Serial (capture swaps slog.Default).
func TestNewArrSet(t *testing.T) {
	both := &settings.Connections{
		Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr:8989"},
		Radarr: settings.Arr{Enabled: true, URL: "http://radarr:7878"},
	}
	for name, tc := range map[string]struct {
		conn    *settings.Connections
		keys    testSecrets
		want    []string
		wantLog string
	}{
		"nothing enabled walks nothing":  {conn: &settings.Connections{}, keys: harnessKeys},
		"a URL alone is not enabled":     {conn: &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:8989"}}, keys: harnessKeys},
		"both enabled with keys":         {conn: both, keys: harnessKeys, want: []string{"sonarr", "radarr"}},
		"an enabled arr with no API key": {conn: both, keys: testSecrets{radarrKey: "test-key"}, want: []string{"radarr"}, wantLog: "sonarr.api_key"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := capture.Default(t)
			a := newTestArrSet(t, tc.conn, &tc.keys)
			if got := a.walker.EnabledArrs(); !slices.Equal(got, tc.want) {
				t.Errorf("walked arrs = %v, want %v", got, tc.want)
			}
			if tc.wantLog != "" && !rec.HasAttr("sonarr is enabled but its API key is not set; sonarr is not walked", "secret", tc.wantLog) {
				t.Errorf("no ERROR names %s: %v", tc.wantLog, rec.Records())
			}
		})
	}
}

// TestSetupLogging pins LOG_LEVEL and LOG_FORMAT: a set level applies, an
// unrecognized value falls back to info and is warned of by its variable's
// name, never its value, since the value may be a misplaced secret. Serial
// (swaps slog.Default and sets the environment).
func TestSetupLogging(t *testing.T) {
	ctx := t.Context()
	t.Run("a set level applies", func(t *testing.T) {
		capture.SwapDefault(t, slog.Default())
		t.Setenv("LOG_LEVEL", "warn")
		t.Setenv("LOG_FORMAT", "text")
		setupLogging(io.Discard)
		if slog.Default().Enabled(ctx, slog.LevelInfo) || !slog.Default().Enabled(ctx, slog.LevelWarn) {
			t.Error("LOG_LEVEL=warn did not set the warn level")
		}
	})
	t.Run("unrecognized values fall back and name only the variable", func(t *testing.T) {
		capture.SwapDefault(t, slog.Default())
		t.Setenv("LOG_LEVEL", "leaked-secret-1")
		t.Setenv("LOG_FORMAT", "leaked-secret-2")
		var out bytes.Buffer
		setupLogging(&out)
		if slog.Default().Enabled(ctx, slog.LevelDebug) || !slog.Default().Enabled(ctx, slog.LevelInfo) {
			t.Error("an unrecognized LOG_LEVEL did not fall back to info")
		}
		var lines []map[string]any
		for line := range bytes.Lines(out.Bytes()) {
			var rec map[string]any
			if err := json.Unmarshal(line, &rec); err != nil {
				t.Fatalf("a line is not JSON, so LOG_FORMAT did not fall back to json: %q", line)
			}
			lines = append(lines, rec)
		}
		var named []any
		for _, rec := range lines {
			named = append(named, rec["variable"])
		}
		if !slices.Equal(named, []any{"LOG_LEVEL", "LOG_FORMAT"}) {
			t.Errorf("warnings name %v, want LOG_LEVEL then LOG_FORMAT", named)
		}
		if strings.Contains(out.String(), "leaked-secret") {
			t.Errorf("a warning echoes the variable's value: %s", out.String())
		}
	})
}

// TestArrClientHelpersPassThrough pins the other half of the typed-nil guard:
// a real client must pass through as a non-nil interface, otherwise the walker
// would treat an enabled arr as disabled.
func TestArrClientHelpersPassThrough(t *testing.T) {
	s, err := sonarr.New("http://sonarr:8989", masked.NewSecret("k1"))
	if err != nil {
		t.Fatalf("sonarr.New: %v", err)
	}
	defer s.Close()
	if got := sonarrClient(s, nil); got == nil {
		t.Error("sonarrClient(non-nil) = nil, want the client as a non-nil interface")
	}
	r, err := radarr.New("http://radarr:7878", masked.NewSecret("k2"))
	if err != nil {
		t.Fatalf("radarr.New: %v", err)
	}
	defer r.Close()
	if got := radarrClient(r, nil); got == nil {
		t.Error("radarrClient(non-nil) = nil, want the client as a non-nil interface")
	}
}

// TestBuildScout pins the composition wiring hermetically: with no arr
// configured the scout builds over a store opened by openStore without any
// network I/O (reportArrs is a no-op on nil clients) and cleanup is callable,
// and an enabled arr whose API key is not set is left off rather than failing
// the build.
func TestBuildScout(t *testing.T) {
	d := storeDeps(t, t.TempDir(), nil)
	db, err := openStore(t.Context(), &d.schema, d.dir, d.open)
	if err != nil {
		t.Fatalf("openStore = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	gs, err := newGates(&d, db.db, &fetchParts{}, nil, func() {})
	if err != nil {
		t.Fatalf("newGates = %v", err)
	}
	t.Run("no arr builds hermetically", func(t *testing.T) {
		b := buildScout(t.Context(), &d, (&testSecrets{}).held(), db, nil, &fetchParts{}, outbound{}, gs, &aniListBudget{})
		if b.scout == nil {
			t.Fatal("scout = nil, want a wired scout")
		}
		b.cleanup()
	})
	t.Run("an enabled arr with no API key is left off", func(t *testing.T) {
		parts := &fetchParts{connections: settings.Connections{Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr:8989"}}}
		b := buildScout(t.Context(), &d, (&testSecrets{}).held(), db, nil, parts, outbound{}, gs, &aniListBudget{})
		defer b.cleanup()
		if got := b.fetch.arrs.walker.EnabledArrs(); len(got) != 0 {
			t.Errorf("walked arrs = %v, want none while SONARR_API_KEY is unset", got)
		}
	})
}

// arrRoute is one canned answer of a fake arr: the status, the
// X-Application-Version header when version is set, and the body.
type arrRoute struct {
	version string
	body    string
	code    int
}

// newFakeArr serves routes by request path; any other path answers 404 with no
// version header.
func newFakeArr(t *testing.T, routes map[string]arrRoute) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rt, ok := routes[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if rt.version != "" {
			w.Header().Set("X-Application-Version", rt.version)
		}
		w.WriteHeader(rt.code)
		_, _ = io.WriteString(w, rt.body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The detection answers below follow recorded live GET /api and system/status
// answers of Sonarr 4.0.20.3014, Sonarr 5.0.0.2635 and Radarr 6.4.4.10685; a
// status body keeps appName and version.
func sonarr4Routes() map[string]arrRoute {
	const v = "4.0.20.3014"
	return map[string]arrRoute{
		"/api":                  {code: 200, version: v, body: `{"current":"v3","deprecated":[]}`},
		"/api/v3/system/status": {code: 200, version: v, body: `{"appName":"Sonarr","version":"` + v + `"}`},
	}
}

func sonarr5Routes() map[string]arrRoute {
	const v = "5.0.0.2635"
	return map[string]arrRoute{
		"/api":                  {code: 200, version: v, body: `{"current":"v5","deprecated":["v3"]}`},
		"/api/v5/system/status": {code: 200, version: v, body: `{"appName":"Sonarr","version":"` + v + `"}`},
	}
}

func radarrRoutes() map[string]arrRoute {
	const v = "6.4.4.10685"
	return map[string]arrRoute{
		"/api":                  {code: 200, version: v, body: `{"current":"v3","deprecated":[]}`},
		"/api/v3/system/status": {code: 200, version: v, body: `{"appName":"Radarr","version":"` + v + `"}`},
	}
}

// newTestArrSet is newArrSet over conn and keys on gates whose destinations
// are conn's.
func newTestArrSet(t *testing.T, conn *settings.Connections, keys *testSecrets) arrSet {
	t.Helper()
	a := newArrSet(t.Context(), conn, arrTags{}, keys.arrKeys(), testGates(t, conn), time.Now)
	t.Cleanup(a.close)
	return a
}

// testGates are the upstream gates over a fresh store, their destinations
// conn's.
func testGates(t *testing.T, conn *settings.Connections) *gates.Gates {
	t.Helper()
	return testPartGates(t, &fetchParts{connections: *conn})
}

// testPartGates are the upstream gates over a fresh store, their
// destinations the URLs parts holds.
func testPartGates(t *testing.T, parts *fetchParts) *gates.Gates {
	t.Helper()
	d := storeDeps(t, t.TempDir(), nil)
	db, err := openStore(t.Context(), &d.schema, d.dir, d.open)
	if err != nil {
		t.Fatalf("openStore = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	gs, err := newGates(&d, db.db, parts, nil, func() {})
	if err != nil {
		t.Fatalf("newGates = %v", err)
	}
	return gs
}

// boundArrs is an arr set of sc and rc, either nil, each key bound on its
// gate; the clients send around the gates' Wrap.
func boundArrs(t *testing.T, sc *sonarr.Client, rc *radarr.Client) *arrSet {
	t.Helper()
	gs := testGates(t, &settings.Connections{})
	key := masked.NewSecret("test-key")
	return &arrSet{sonarr: sc, radarr: rc, sonarrBind: gs.Gate(gates.Sonarr).Bind(t.Context(), key), radarrBind: gs.Gate(gates.Radarr).Bind(t.Context(), key)}
}

func newTestSonarr(t *testing.T, url string) *sonarr.Client {
	t.Helper()
	c, err := sonarr.New(url, masked.NewSecret("test-key"), sonarr.WithMaxAttempts(1))
	if err != nil {
		t.Fatalf("sonarr.New: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

func newTestRadarr(t *testing.T, url string) *radarr.Client {
	t.Helper()
	c, err := radarr.New(url, masked.NewSecret("test-key"), radarr.WithMaxAttempts(1))
	if err != nil {
		t.Fatalf("radarr.New: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

// reachableAttrKeys returns the sorted attribute keys of every record whose
// message is msg.
func reachableAttrKeys(rec *capture.Recorder, msg string) []string {
	var keys []string
	for _, r := range rec.Records() {
		if r.Message != msg {
			continue
		}
		r.Attrs(func(a slog.Attr) bool {
			keys = append(keys, a.Key)
			return true
		})
	}
	slices.Sort(keys)
	return keys
}

// TestReportArrsLogsAPIAndFeatures pins the startup line: each
// reachable arr logs "<arr> reachable" with its version, API generation and
// deprecation, and Sonarr also its four features, valued per engine as
// arrapi documents them, and no other attribute. Serial (swaps slog.Default).
func TestReportArrsLogsAPIAndFeatures(t *testing.T) {
	tests := []struct {
		routes func() map[string]arrRoute
		want   map[string]string
		name   string
	}{
		{
			name:   "Sonarr v4 (API v3)",
			routes: sonarr4Routes,
			want: map[string]string{
				"version": "4.0.20.3014", "api": "v3", "deprecated": "false",
				"series_orders": "false", "season_titles": "false", "translations": "false",
				"anime_ids": "false",
			},
		},
		{
			name:   "Sonarr v5 (API v5)",
			routes: sonarr5Routes,
			want: map[string]string{
				"version": "5.0.0.2635", "api": "v5", "deprecated": "false",
				"series_orders": "true", "season_titles": "true", "translations": "true",
				"anime_ids": "true",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := capture.Default(t)
			reportArrs(t.Context(), boundArrs(t, newTestSonarr(t, newFakeArr(t, tc.routes()).URL), nil))

			if n := rec.CountExact("sonarr reachable"); n != 1 {
				t.Fatalf("sonarr reachable lines = %d, want 1; messages = %q", n, rec.Messages())
			}
			for key, want := range tc.want {
				if got, _ := rec.AttrValueExact("sonarr reachable", capture.AttrName(key)); got != want {
					t.Errorf("sonarr reachable %s = %q, want %q", key, got, want)
				}
			}
			if v, _ := rec.Attr("sonarr reachable", "api"); v.Kind() != slog.KindString {
				t.Errorf("api attr kind = %v, want a string", v.Kind())
			}
			if got, want := reachableAttrKeys(rec, "sonarr reachable"), slices.Sorted(maps.Keys(tc.want)); !slices.Equal(got, want) {
				t.Errorf("sonarr reachable attr keys = %q, want %q", got, want)
			}
		})
	}
	t.Run("Radarr (API v3)", func(t *testing.T) {
		rec := capture.Default(t)
		reportArrs(t.Context(), boundArrs(t, nil, newTestRadarr(t, newFakeArr(t, radarrRoutes()).URL)))

		if n := rec.CountExact("radarr reachable"); n != 1 {
			t.Fatalf("radarr reachable lines = %d, want 1; messages = %q", n, rec.Messages())
		}
		for key, want := range map[capture.AttrName]string{"version": "6.4.4.10685", "api": "v3", "deprecated": "false"} {
			if got, _ := rec.AttrValueExact("radarr reachable", key); got != want {
				t.Errorf("radarr reachable %s = %q, want %q", key, got, want)
			}
		}
	})
}

// TestSonarrReachableAttrsNamesEachFeature pins each feature attribute to its
// own sonarr.Features flag: both engines report SeriesOrders with SeasonTitles
// and Translations with AnimeIDs (arrapi's Features), so only a one-hot Features
// value tells a swapped pair apart.
func TestSonarrReachableAttrsNamesEachFeature(t *testing.T) {
	flags := map[string]sonarr.Features{
		"series_orders": {SeriesOrders: true},
		"season_titles": {SeasonTitles: true},
		"translations":  {Translations: true},
		"anime_ids":     {AnimeIDs: true},
	}
	for set, features := range flags {
		t.Run(set, func(t *testing.T) {
			attrs := sonarrReachableAttrs(&sonarr.Info{Features: features})
			got := map[string]any{}
			for i := 0; i+1 < len(attrs); i += 2 {
				got[attrs[i].(string)] = attrs[i+1]
			}
			for key := range flags {
				if want := key == set; got[key] != want {
					t.Errorf("%s = %v, want %v", key, got[key], want)
				}
			}
		})
	}
}

// TestReportArrsUnsupportedAPIIsOneWarn pins the unsupported arm:
// a server arrapi refuses with an *arrapi.UnsupportedAPIError, whatever the
// reason, logs one WARN "<arr> API unsupported" carrying class and the
// reason's code and no error text, and no reachable or ping-failed line. The
// start-up probe is an attempt, so WARN at most: the arr's problem,
// opened by the first full check's walk, is the ERROR. Each fake reproduces
// the detection arm arrapi's internal/detect tests drive for that reason; the
// test first confirms the fake yields it. Serial (swaps slog.Default).
func TestReportArrsUnsupportedAPIIsOneWarn(t *testing.T) {
	html := `<!doctype html><html><body>Sonarr</body></html>`
	tests := []struct {
		routes map[string]arrRoute
		name   string
		arr    string
		code   string
		reason arrapi.UnsupportedReason
	}{
		{
			name: "Sonarr 5 with /api/v5 blocked", arr: "sonarr", code: "v5_unreachable", reason: arrapi.ReasonV5Unreachable,
			routes: map[string]arrRoute{
				"/api":                  sonarr5Routes()["/api"],
				"/api/v5/system/status": {code: 404, body: "blocked"},
			},
		},
		{
			// Never Sonarr 5 over /api/v3: /api and /api/v5 hidden, only the v3 status answers.
			name: "Sonarr 5 reachable only over /api/v3", arr: "sonarr", code: "v5_unreachable", reason: arrapi.ReasonV5Unreachable,
			routes: map[string]arrRoute{
				"/api/v3/system/status": {code: 200, version: "5.0.0.2635", body: `{"appName":"Sonarr","version":"5.0.0.2635"}`},
			},
		},
		{
			name: "Sonarr 3", arr: "sonarr", code: "unsupported_version", reason: arrapi.ReasonUnsupportedVersion,
			routes: map[string]arrRoute{
				"/api":                  {code: 200, version: "3.0.10.1567", body: `{"current":"v3","deprecated":[]}`},
				"/api/v3/system/status": {code: 200, version: "3.0.10.1567", body: `{"appName":"Sonarr","version":"3.0.10.1567"}`},
			},
		},
		{
			name: "a Sonarr announcing only API v6", arr: "sonarr", code: "unknown_generation", reason: arrapi.ReasonUnknownGeneration,
			routes: map[string]arrRoute{
				"/api":                  {code: 200, version: "6.0.0.1", body: `{"current":"v6","deprecated":[]}`},
				"/api/v6/system/status": {code: 200, version: "6.0.0.1", body: `{"appName":"Sonarr","version":"6.0.0.1"}`},
			},
		},
		{name: "Radarr behind the Sonarr URL", arr: "sonarr", code: "wrong_app", reason: arrapi.ReasonWrongApp, routes: radarrRoutes()},
		{name: "Sonarr behind the Radarr URL", arr: "radarr", code: "wrong_app", reason: arrapi.ReasonWrongApp, routes: sonarr4Routes()},
		{
			name: "a web page at every status path", arr: "sonarr", code: "not_api", reason: arrapi.ReasonNotAPI,
			routes: map[string]arrRoute{
				"/api":                  {code: 200, body: html},
				"/api/v5/system/status": {code: 200, body: html},
				"/api/v3/system/status": {code: 200, body: html},
			},
		},
		{
			name: "a proxy stripping X-Application-Version", arr: "sonarr", code: "no_version_header", reason: arrapi.ReasonNoVersionHeader,
			routes: map[string]arrRoute{
				"/api":                  {code: 200, body: `{"current":"v3","deprecated":[]}`},
				"/api/v3/system/status": {code: 200, body: `{"appName":"Sonarr","version":"4.0.20.3014"}`},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			url := newFakeArr(t, tc.routes).URL
			var sc *sonarr.Client
			var rc *radarr.Client
			var err error
			if tc.arr == "sonarr" {
				sc = newTestSonarr(t, url)
				_, err = sc.Info(t.Context())
			} else {
				rc = newTestRadarr(t, url)
				_, err = rc.Info(t.Context())
			}
			unsupported, ok := errors.AsType[*arrapi.UnsupportedAPIError](err)
			if !ok || unsupported.Reason != tc.reason {
				t.Fatalf("fake's Info error = %v, want an *arrapi.UnsupportedAPIError with reason %d", err, tc.reason)
			}

			rec := capture.Default(t)
			reportArrs(t.Context(), boundArrs(t, sc, rc))

			msg := tc.arr + " API unsupported"
			if n := rec.CountLevel(slog.LevelWarn, msg); n != 1 {
				t.Fatalf("%q WARN lines = %d, want 1; messages = %q", msg, n, rec.Messages())
			}
			if n := rec.CountLevel(slog.LevelError, ""); n != 0 {
				t.Errorf("ERROR lines = %d, want 0; messages = %q", n, rec.Messages())
			}
			if got, _ := rec.AttrValueExact(capture.Message(msg), "class"); got != "arr_unsupported" {
				t.Errorf("class attr = %q, want arr_unsupported", got)
			}
			if got, _ := rec.AttrValueExact(capture.Message(msg), "reason"); got != tc.code {
				t.Errorf("reason attr = %q, want %q", got, tc.code)
			}
			if got, ok := rec.AttrValueExact(capture.Message(msg), "error"); ok {
				t.Errorf("error attr = %q, want none: the error's text can quote the server", got)
			}
			if rec.Contains(tc.arr+" reachable") || rec.Contains(tc.arr+" ping failed at startup") {
				t.Errorf("messages = %q, want no reachable or ping-failed line beside the unsupported line", rec.Messages())
			}
		})
	}
}

// TestReportArrsUnreachableArrWarns pins the transient arm: an arr that answers
// 500 everywhere logs the WARN ping-failed line, never the unsupported-API
// line, and startup goes on. Serial (swaps slog.Default).
func TestReportArrsUnreachableArrWarns(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	t.Cleanup(down.Close)
	rec := capture.Default(t)

	reportArrs(t.Context(), boundArrs(t, newTestSonarr(t, down.URL), newTestRadarr(t, down.URL)))

	for _, arr := range []string{"sonarr", "radarr"} {
		if n := rec.CountLevel(slog.LevelWarn, arr+" ping failed at startup"); n != 1 {
			t.Errorf("%s ping-failed WARN lines = %d, want 1; messages = %q", arr, n, rec.Messages())
		}
		if rec.Contains(arr + " API unsupported") {
			t.Errorf("%s logged the unsupported-API line for a 500", arr)
		}
	}
}

// TestLogArrStartupFailureClassifies pins logArrStartupFailure's levels: a
// cancelled startup check is a routine shutdown (DEBUG), an unsupported API
// found anywhere in the chain is the WARN unsupported line, and any other
// failure is the WARN ping-failed line. Each line carries the failure's class
// attributes and no arr text or URL. Serial (swaps slog.Default).
func TestLogArrStartupFailureClassifies(t *testing.T) {
	const sentinel = "pk-9f2c41"
	tests := []struct {
		err   error
		attrs map[string]string
		name  string
		msg   string
		level slog.Level
	}{
		{
			name: "cancelled by shutdown", err: fmt.Errorf("ping: %w", context.Canceled),
			level: slog.LevelDebug, msg: "sonarr startup ping cancelled by shutdown",
		},
		{
			name: "a wrapped unsupported API", err: fmt.Errorf("info: %w", &arrapi.UnsupportedAPIError{Reason: arrapi.ReasonWrongApp, App: "Radarr", Want: "Sonarr"}),
			level: slog.LevelWarn, msg: "sonarr API unsupported",
			attrs: map[string]string{"class": "arr_unsupported", "reason": "wrong_app"},
		},
		{
			name: "a server error", err: &arrapi.StatusError{Path: "/api", Code: 503},
			level: slog.LevelWarn, msg: "sonarr ping failed at startup",
			attrs: map[string]string{"class": "arr_status", "status": "503"},
		},
		{
			name: "a server error quoting a tracker url",
			err: &arrapi.StatusError{
				Path: "/api", Code: 500,
				Message: "indexer " + sentinel + " failed",
				Body:    "see https://tracker.example/rss/" + sentinel + "/feed",
			},
			level: slog.LevelWarn, msg: "sonarr ping failed at startup",
			attrs: map[string]string{"class": "arr_status", "status": "500"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := capture.Default(t)

			logArrStartupFailure("sonarr", tc.err)

			records := rec.Records()
			if len(records) != 1 {
				t.Fatalf("captured %d records, want 1 (%v)", len(records), rec.Messages())
			}
			if records[0].Level != tc.level || records[0].Message != tc.msg {
				t.Errorf("record = %v %q, want %v %q", records[0].Level, records[0].Message, tc.level, tc.msg)
			}
			got := map[string]string{}
			records[0].Attrs(func(a slog.Attr) bool {
				got[a.Key] = a.Value.String()
				return true
			})
			if !maps.Equal(got, tc.attrs) {
				t.Errorf("attributes = %v, want %v", got, tc.attrs)
			}
			for _, v := range got {
				if strings.Contains(v, sentinel) || strings.Contains(v, "://") {
					t.Errorf("attribute value %q carries arr text or a URL", v)
				}
			}
		})
	}
}

// TestBuildIndexer pins the Torznab feed server wiring hermetically: a
// configured feed builds a non-nil server (New is pure assembly, so nothing is
// loaded yet) and cleanup is callable; an unconfigured one builds nothing,
// which is what makes the compare cycle's in-process handover nil.
func TestBuildIndexer(t *testing.T) {
	bi := indexerOnStore(t, &settings.Indexer{NyaaTorznabURL: "http://prowlarr:9696/22/api"}, &testSecrets{feedKey: "feed-key"})
	if bi.indexer == nil || bi.facts == nil {
		t.Fatalf("indexer %v, facts %v; want a wired Torznab feed server and its facts", bi.indexer, bi.facts)
	}
	bi.cleanup()

	unconfigured := indexerOnStore(t, &settings.Indexer{}, &testSecrets{})
	if unconfigured.indexer != nil || unconfigured.facts != nil {
		t.Error("an unconfigured feed built a server or facts, want none (the Torznab tree answers 503)")
	}
	unconfigured.cleanup()
}

// indexerOnStore is buildIndexer for ix over a fresh store, closed at the
// test's end.
func indexerOnStore(t *testing.T, ix *settings.Indexer, keys *testSecrets) builtIndexer {
	t.Helper()
	ss := newStoreSchema(time.Now)
	db, err := openStore(t.Context(), &ss, t.TempDir(), store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return buildIndexer(ix, keys.held(), &db, &ss, outbound{}, nil, time.Now, nil)
}

// TestDispatchOutcome pins the level and message of the daemon's start error
// line: a routine shutdown is a WARN, anything else an ERROR.
func TestDispatchOutcome(t *testing.T) {
	for name, tc := range map[string]struct {
		err       error
		wantLevel slog.Level
		wantMsg   string
	}{
		"shutdown": {
			err:       fmt.Errorf("cycle: %w", context.Canceled),
			wantLevel: slog.LevelWarn,
			wantMsg:   "seadex-scout interrupted by shutdown",
		},
		"operation timeout is a genuine fault": {
			err:       fmt.Errorf("walk: %w", context.DeadlineExceeded),
			wantLevel: slog.LevelError,
			wantMsg:   "seadex-scout failed",
		},
		"plain fault": {
			err:       errors.New("sonarr unreachable"),
			wantLevel: slog.LevelError,
			wantMsg:   "seadex-scout failed",
		},
	} {
		t.Run(name, func(t *testing.T) {
			level, msg := dispatchOutcome(tc.err)
			if level != tc.wantLevel {
				t.Errorf("level = %v, want %v", level, tc.wantLevel)
			}
			if msg != tc.wantMsg {
				t.Errorf("msg = %q, want %q", msg, tc.wantMsg)
			}
		})
	}
}

// mainHelperArgsEnv re-executes this binary as the app's main with these
// arguments.
const mainHelperArgsEnv = "SEADEX_SCOUT_TEST_MAIN_ARGS"

// childGORACE is the GORACE entry for a re-exec'd test binary: a race-built
// child that exits 0 sleeps atexit_sleep_ms (1 s by default) first, so it is
// zeroed after the parent's own options
// (https://go.dev/doc/articles/race_detector#Options).
func childGORACE() string {
	return "GORACE=" + strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0")
}

func TestMain(m *testing.M) {
	if args, ok := os.LookupEnv(mainHelperArgsEnv); ok {
		os.Args = append([]string{"seadex-scout"}, strings.Fields(args)...)
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fileState is what an invocation that opens nothing must leave unchanged
// under /config.
type fileState struct {
	modTime time.Time
	size    int64
	mode    fs.FileMode
}

// startPollDaemon serves a real executor over a new store on sock until the
// test ends.
func startPollDaemon(t *testing.T, sock string, run passes.RunFunc) {
	t.Helper()
	ss := newStoreSchema(time.Now)
	db, err := openStore(t.Context(), &ss, t.TempDir(), store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ex := passes.NewExecutor(run, db.db, ss.runs)
	ln, err := passes.ListenTrigger(sock)
	if err != nil {
		t.Fatalf("ListenTrigger(%q) = %v", sock, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- ex.Serve(ctx, ln) }()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ex.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		ex.Close()
		<-done
		if err := <-served; err != nil {
			t.Errorf("Serve = %v, want nil after the context ended", err)
		}
	})
}

// TestPollExitCode pins the client's verdict on the pass the daemon ran:
// the process-model cases over the real binary are tests/functional's.
func TestPollExitCode(t *testing.T) {
	for name, tc := range map[string]struct {
		outcome  passes.Outcome
		wantExit int
	}{
		"a pass that finishes exits 0": {passes.Outcome{OK: true}, 0},
		"a failed pass exits 1":        {passes.Outcome{Reason: "library ingest failed"}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			rec := capture.Default(t)
			sock := filepath.Join(t.TempDir(), "run", "trigger.sock")
			startPollDaemon(t, sock, func(context.Context, passes.Request) passes.Outcome { return tc.outcome })

			if code := runPollClient(t.Context(), nil, sock); code != tc.wantExit {
				t.Errorf("exit = %d, want %d", code, tc.wantExit)
			}
			if tc.outcome.Reason != "" && !rec.AttrContains("", "reason", tc.outcome.Reason) {
				t.Errorf("no line names the failed pass's reason %q: %v", tc.outcome.Reason, rec.Records())
			}
		})
	}
}

func TestPollLosesTheDaemon(t *testing.T) {
	rec := capture.Default(t)
	sock := filepath.Join(t.TempDir(), "trigger.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		if _, err := bufio.NewReader(conn).ReadString('\n'); err != nil {
			return
		}
		_, _ = conn.Write([]byte(`{"event":"queued"}` + "\n" + `{"event":"started"}` + "\n"))
	}()

	if code := runPollClient(t.Context(), nil, sock); code != 1 {
		t.Errorf("exit = %d, want 1", code)
	}
	if n := rec.CountLevel(slog.LevelError, "lost the connection to the seadex-scout daemon"); n != 1 {
		t.Errorf("ERROR lines naming the lost daemon = %d, want 1: %v", n, rec.Messages())
	}
}

// TestReportIsAnUnknownSubcommand: `report` meets the refusal every unknown
// word meets, exit 2 naming the valid invocations, before anything under
// /config opens.
func TestReportIsAnUnknownSubcommand(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"report", "reprot"} {
		t.Run(word, func(t *testing.T) {
			before := configState(t)
			cmd := exec.CommandContext(t.Context(), self)
			cmd.Env = append(os.Environ(), mainHelperArgsEnv+"="+word, childGORACE())
			out, err := cmd.CombinedOutput()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
				t.Fatalf("seadex-scout %s: %v, want exit 2; output:\n%s", word, err, out)
			}
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			if len(lines) != 1 {
				t.Fatalf("output is %d lines, want 1:\n%s", len(lines), out)
			}
			line := invalidInvocationLine(t, lines[0])
			if strings.Contains(lines[0], word) {
				t.Errorf("the line names the typed word %q: %s", word, lines[0])
			}
			if line.ErrorKind == "" {
				t.Errorf("the line has no error_kind: %s", lines[0])
			}
			if after := configState(t); !maps.Equal(before, after) {
				t.Errorf("%s changed /config: before %v, after %v", word, before, after)
			}
		})
	}
}

// TestAdminResetPasswordIsUnknown: `admin reset-password` exits 2 as an
// invalid invocation naming the valid invocations, before any socket call.
func TestAdminResetPasswordIsUnknown(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), self)
	cmd.Env = append(os.Environ(), mainHelperArgsEnv+"=admin reset-password --keep-keys", childGORACE())
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("seadex-scout admin reset-password: %v, want exit 2; output:\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 1 {
		t.Fatalf("output is %d lines, want 1:\n%s", len(lines), out)
	}
	invalidInvocationLine(t, lines[0])
}

// invalidInvocationLine decodes line, failing t unless it is the ERROR
// invalid-invocation line naming the valid invocations.
func invalidInvocationLine(t *testing.T, line string) (rec struct {
	Level, Msg, Valid string
	ErrorKind         string `json:"error_kind"`
},
) {
	t.Helper()
	if err := json.Unmarshal([]byte(line), &rec); err != nil {
		t.Fatalf("the line is not JSON: %v: %s", err, line)
	}
	if rec.Level != "ERROR" || rec.Msg != "invalid invocation" {
		t.Errorf("line = %s %q, want ERROR %q", rec.Level, rec.Msg, "invalid invocation")
	}
	if rec.Valid != validArgsHint {
		t.Errorf("valid = %q, want %q", rec.Valid, validArgsHint)
	}
	return rec
}

// configState is the state of each path the daemon opens under /config and
// of the run directory holding its sockets, absent paths left out, so a file
// created, changed or removed there shows. /config itself is left out: on a
// host with a live /config volume another process's write would change it.
func configState(t *testing.T) map[string]fileState {
	t.Helper()
	out := map[string]fileState{}
	for _, path := range []string{
		store.LiveDir(defaultDataDir), defaultBackupDir,
		filepath.Dir(defaultAdminSocketPath), defaultAdminSocketPath, defaultTriggerSocketPath, defaultSetupTokenPath,
	} {
		fi, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		out[path] = fileState{modTime: fi.ModTime(), size: fi.Size(), mode: fi.Mode()}
	}
	return out
}

// getHealthz is s's ops answer to GET /healthz: the status and the trimmed
// body.
func getHealthz(t *testing.T, s *server.Server) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	s.OpsHandler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://192.0.2.10:8119/healthz", nil))
	return w.Code, strings.TrimSpace(w.Body.String())
}

// waitHealthz polls s's /healthz until it answers want, the owner having
// set the verdict, failing after 10 seconds; it returns the last answer.
func waitHealthz(t *testing.T, s *server.Server, want int) (int, string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		code, body := getHealthz(t, s)
		if code == want || time.Now().After(deadline) {
			return code, body
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// failingHealth lists the sentences of marks's failing /healthz checks.
func failingHealth(marks *healthmark.Status) []string {
	var out []string
	for _, c := range marks.Checks() {
		if !c.Signal.Healthy() {
			out = append(out, c.Reason)
		}
	}
	return out
}

// filledStore leaves a store in dir that a backup was taken of between two
// changes: the backup holds the override of entry 1 and the feed key Before,
// the store the override of entry 2 and both keys. It returns the backup.
func filledStore(t *testing.T, dir string) (backup string) {
	t.Helper()
	st, err := store.Open(t.Context(), dir, store.Options{Build: "test", BackupDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	change := func(entry int, key string) {
		storetest.Write(t, st, func(tx *store.Tx) error {
			_, gone := tx.Exec("delete from overrides")
			_, saved := tx.Exec("insert into overrides (al_id, record, version, saved_at) values (?, '{}', 1, 1)", entry)
			_, made := tx.Exec("insert into feed_keys (name, prefix, suffix, hash, created_at) values (?, 'p', 's', ?, 1)", key, key)
			return errors.Join(gone, saved, made)
		})
	}
	change(1, "Before")
	if backup, err = st.Backup(t.Context(), time.Date(2026, 11, 6, 3, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	change(2, "After")
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return backup
}

// wantStore fails t unless the store in dir opens and holds the override of
// entry, 0 for none, and the feed keys named.
func wantStore(t *testing.T, dir string, entry int, keys ...string) {
	t.Helper()
	st, err := store.Open(t.Context(), dir, store.Options{Build: "test"})
	if err != nil {
		t.Fatalf("the store does not open: %v", err)
	}
	defer func() { _ = st.Close() }()
	storetest.Read(t, st, func(r *store.ReadTx) error {
		id, err := store.Value[int](r, "select al_id from overrides")
		if err != nil {
			return err
		}
		names, err := store.All(r, store.Column[string], "select name from feed_keys order by id")
		if id != entry || !slices.Equal(names, keys) {
			t.Errorf("the store holds the override of %d and the feed keys %q, want %d and %q", id, names, entry, keys)
		}
		return err
	})
}

// treeOf is every file below dir with its content.
func treeOf(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		out[path] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// storeCommand runs a store command on the store in dir and fails t unless
// it exits code with one line at that exit's level whose message holds msg,
// beside the store library's own warnings; it returns the line's attribute
// key.
func storeCommand(t *testing.T, dir string, code int, msg string, key capture.AttrName, args ...string) string {
	t.Helper()
	rec := capture.Default(t)
	if got := runStoreCommand(args, dir); got != code {
		t.Fatalf("store %q exits %d, want %d: %v", args, got, code, rec.Messages())
	}
	level := slog.LevelInfo
	if code != 0 {
		level = slog.LevelError
	}
	if n := rec.CountLevel(slog.LevelInfo, "") + rec.CountLevel(slog.LevelError, ""); n != 1 || rec.CountLevel(level, msg) != 1 {
		t.Errorf("store %q writes %v, want one line at %v holding %q", args, rec.Messages(), level, msg)
	}
	v, _ := rec.AttrValue(capture.Message(msg), key)
	return v
}

// damage puts text in the place of the store's file in dir.
func damage(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(liveFile(dir), []byte("not a store"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStoreReset(t *testing.T) {
	// Each case leaves a store in dir and answers the check that it stands
	// whole in the folder it was moved to.
	sameBytes := func(make func(t *testing.T, dir string) string) func(t *testing.T, dir string) func(*testing.T, string) {
		return func(t *testing.T, dir string) func(*testing.T, string) {
			old, err := os.ReadFile(make(t, dir))
			if err != nil {
				t.Fatal(err)
			}
			return func(t *testing.T, aside string) {
				t.Helper()
				if kept, err := os.ReadFile(filepath.Join(aside, "seadex-scout.db")); err != nil || !bytes.Equal(kept, old) {
					t.Errorf("the old file after the reset: %v, same bytes %t", err, bytes.Equal(kept, old))
				}
			}
		}
	}
	for name, leave := range map[string]func(t *testing.T, dir string) func(*testing.T, string){
		"a damaged store":       sameBytes(garbageStore),
		"another build's store": sameBytes(otherBuildStore),
		"a store in use before": func(t *testing.T, dir string) func(*testing.T, string) {
			filledStore(t, dir)
			return func(t *testing.T, aside string) {
				t.Helper()
				back := t.TempDir()
				if err := os.Rename(aside, store.LiveDir(back)); err != nil {
					t.Fatal(err)
				}
				wantStore(t, back, 2, "Before", "After")
			}
		},
	} {
		t.Run(name+" is moved aside and an empty one takes its place", func(t *testing.T) {
			dir := t.TempDir()
			check := leave(t, dir)
			aside := storeCommand(t, dir, 0, "store reset done; restart the container", "aside", "reset")
			if filepath.Dir(aside) != dir {
				t.Errorf("the old store stands at %q, want it in %s", aside, dir)
			}
			check(t, aside)
			wantStore(t, dir, 0)
		})
	}

	t.Run("no store yet: an empty one is made", func(t *testing.T) {
		dir := t.TempDir()
		if aside := storeCommand(t, dir, 0, "store reset done", "aside", "reset"); aside != "" {
			t.Errorf("aside = %q, want none", aside)
		}
		wantStore(t, dir, 0)
	})
}

func TestStoreRestore(t *testing.T) {
	t.Run("the backup's data comes back beside today's feed keys", func(t *testing.T) {
		dir := t.TempDir()
		backup := filledStore(t, dir)
		storeCommand(t, dir, 0, "store restore done; restart the container", "", "restore", backup)
		wantStore(t, dir, 1, "Before", "After")
	})

	t.Run("a store that cannot be read asks for the flag, which gives its keys up", func(t *testing.T) {
		dir := t.TempDir()
		backup := filledStore(t, dir)
		damage(t, dir)
		before := treeOf(t, dir)
		if msg := storeCommand(t, dir, 1, "the store of today cannot be read", "error", "restore", backup); msg == "" {
			t.Error("the refusal names no error")
		}
		if after := treeOf(t, dir); !maps.Equal(before, after) {
			t.Error("the refused restore changed the files")
		}
		storeCommand(t, dir, 0, "store restore done; restart the container", "", "restore", backup, "--without-today")
		wantStore(t, dir, 1, "Before")
	})

	t.Run("the flag beside a readable store keeps its keys all the same", func(t *testing.T) {
		dir := t.TempDir()
		backup := filledStore(t, dir)
		storeCommand(t, dir, 0, "store restore done", "", "restore", backup, "--without-today")
		wantStore(t, dir, 1, "Before", "After")
	})

	for name, bad := range map[string]func(t *testing.T) string{
		"a file that is no backup": func(t *testing.T) string { return garbageStore(t, t.TempDir()) },
		"another build's backup":   func(t *testing.T) string { return otherBuildStore(t, t.TempDir()) },
		"a backup that is not there": func(t *testing.T) string {
			return filepath.Join(t.TempDir(), "seadex-scout-20261106T030000.000Z.db")
		},
	} {
		t.Run(name+" is refused and nothing changes", func(t *testing.T) {
			dir := t.TempDir()
			filledStore(t, dir)
			if v := storeCommand(t, dir, 1, "the store command failed", "error", "restore", bad(t)); !strings.Contains(v, store.ErrBackupRefused.Error()) {
				t.Errorf("error = %q, want the refusal", v)
			}
			wantStore(t, dir, 2, "Before", "After")
		})
	}
}

func TestStoreCommandLeavesTheStoreAlone(t *testing.T) {
	t.Run("while the daemon runs", func(t *testing.T) {
		dir := t.TempDir()
		backup := filledStore(t, dir)
		daemon, err := store.Open(t.Context(), dir, store.Options{Build: "test"})
		if err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"reset"}, {"restore", backup}, {"restore", backup, "--without-today"}} {
			storeCommand(t, dir, 1, "stop the container first", "error", args...)
		}
		if err := daemon.Close(); err != nil {
			t.Fatal(err)
		}
		if aside, _ := filepath.Glob(filepath.Join(dir, "*.old")); len(aside) != 0 {
			t.Errorf("moved aside: %v, want nothing", aside)
		}
		wantStore(t, dir, 2, "Before", "After")
	})

	t.Run("on arguments it does not know", func(t *testing.T) {
		dir := t.TempDir()
		filledStore(t, dir)
		before := treeOf(t, dir)
		storeCommand(t, dir, 2, "invalid invocation", "error", "reset", "now")
		if after := treeOf(t, dir); !maps.Equal(before, after) {
			t.Error("the refused command changed the files")
		}
	})
}

func TestParseStoreArgs(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want storeArgs
		ok   bool
	}{
		{"restore a backup", []string{"restore", "/config/backups/b.db"}, storeArgs{cmd: "restore", backup: "/config/backups/b.db"}, true},
		{"restore without today's store", []string{"restore", "b.db", "--without-today"}, storeArgs{cmd: "restore", backup: "b.db", withoutToday: true}, true},
		{"reset", []string{"reset"}, storeArgs{cmd: "reset"}, true},
		{"the flag before the backup", []string{"restore", "--without-today", "b.db"}, storeArgs{}, false},
		{"restore with another flag", []string{"restore", "b.db", "--force"}, storeArgs{}, false},
		{"nothing", nil, storeArgs{}, false},
		{"restore without a backup", []string{"restore"}, storeArgs{}, false},
		{"reset with an argument", []string{"reset", "now"}, storeArgs{}, false},
		{"an unknown command", []string{"compact"}, storeArgs{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseStoreArgs(tt.args)
			if (err == nil) != tt.ok || got != tt.want {
				t.Errorf("parseStoreArgs(%q) = %+v, %v; want %+v, ok %t", tt.args, got, err, tt.want, tt.ok)
			}
		})
	}
}
