package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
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
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/ownersock"
	"github.com/cplieger/go/scheduler/v3/trigger"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/seadex-scout/internal/again"
	"github.com/cplieger/seadex-scout/internal/feedscope"
	"github.com/cplieger/seadex-scout/internal/gates"
	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/indexer"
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
	t.Parallel()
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
		{"an admin command, which the admin client judges", []string{"admin", "temporary-password", "anna@example.com"}, false},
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
	t.Parallel()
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
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	const starting = "seadex-scout is starting or stopping"
	if code, body := getHealthz(t, p.c.checks); code != http.StatusServiceUnavailable || !strings.Contains(body, starting) {
		t.Errorf("/healthz before Ready = %d %s, want 503 naming %q", code, body, starting)
	}
	ownHealth(t.Context(), p.deps.marks)
	p.deps.marks.Ready()
	if code, body := waitHealthz(t, p.c.checks, http.StatusOK); code != http.StatusOK || body != `{"status":"ok"}` {
		t.Errorf("/healthz after Ready = %d %s, want 200 {\"status\":\"ok\"}", code, body)
	}
	p.deps.marks.Close()
	if code, body := getHealthz(t, p.c.checks); code != http.StatusServiceUnavailable || !strings.Contains(body, starting) {
		t.Errorf("/healthz after Close = %d %s, want 503 naming %q", code, body, starting)
	}
}

// The owner ownHealth runs sets the status healthy once Ready, and
// cancelling its context fails it with the starting-or-stopping sentence for
// good, a later Ready included.
func TestOwnHealthDrainsOnCancel(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
				return &settings.Connections{Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(url)}}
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
				return &settings.Connections{Radarr: settings.ArrConnection{Enabled: true, URL: settings.Address(url)}}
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

// TestTheLiveIndexerConfiguration pins the settings-and-secrets mapping onto
// the live Indexer configuration the feed writer and the feed server capture,
// so a swapped or dropped field cannot route Nyaa searches at the AB endpoint
// or hand the wrong credential to an upstream, and each scope's gate carries
// the Prowlarr key's binding.
func TestTheLiveIndexerConfiguration(t *testing.T) {
	t.Parallel()
	d := storeDeps(t, t.TempDir(), nil)
	db, err := openStore(t.Context(), &d)
	if err != nil {
		t.Fatalf("openStore = %v", err)
	}
	t.Cleanup(func() { _ = db.db.Close() })
	parts := &fetchParts{indexer: settings.Indexer{NyaaTorznabURL: "http://prowlarr:9696/22/api", ABTorznabURL: "http://prowlarr:9696/2/api"}}
	gs, err := newGates(&d, db.db, parts, nil, func() {})
	if err != nil {
		t.Fatalf("newGates = %v", err)
	}
	keys := &testSecrets{prowlarrKey: "pk-3x", abPasskey: "ab-4y", feedKey: "fk-5z"}
	f := newFetchConfig(t.Context(), parts, keys.outbound(), time.Now, gs, newProwlarrClient(nil), nil)
	got := f.upstream()
	if got.NyaaTorznabURL != string(parts.indexer.NyaaTorznabURL) || got.ABTorznabURL != string(parts.indexer.ABTorznabURL) {
		t.Errorf("URLs = %q, %q, want %q, %q", got.NyaaTorznabURL, got.ABTorznabURL, parts.indexer.NyaaTorznabURL, parts.indexer.ABTorznabURL)
	}
	if got.ProwlarrAPIKey != keys.prowlarrKey || got.ABPasskey != keys.abPasskey {
		t.Errorf("keys = %q, %q, want %q, %q", got.ProwlarrAPIKey, got.ABPasskey, keys.prowlarrKey, keys.abPasskey)
	}
	for _, scope := range feedscope.Names() {
		if g := got.Gates[scope]; g.Gate != gs.Gate(gates.Prowlarr(scope)) || g.Binding == nil {
			t.Errorf("%s's gate = %+v, want its own gate with the key bound", scope, g)
		}
	}
}

// TestNewArrSet pins which arrs a configuration walks: each that is enabled. One
// with no API key is logged by its variable's name and gets no client, never
// failing boot; its walks fail (TestCheckWithoutKeysKeepsWhatIsKnown).
// Serial (capture swaps slog.Default).
func TestNewArrSet(t *testing.T) {
	both := &settings.Connections{
		Sonarr: settings.ArrConnection{Enabled: true, URL: "http://sonarr:8989"},
		Radarr: settings.ArrConnection{Enabled: true, URL: "http://radarr:7878"},
	}
	for name, tc := range map[string]struct {
		conn    *settings.Connections
		keys    testSecrets
		want    []string
		wantLog string
	}{
		"nothing enabled walks nothing":  {conn: &settings.Connections{}, keys: harnessKeys},
		"a URL alone is not enabled":     {conn: &settings.Connections{Sonarr: settings.ArrConnection{URL: "http://sonarr:8989"}}, keys: harnessKeys},
		"both enabled with keys":         {conn: both, keys: harnessKeys, want: []string{"sonarr", "radarr"}},
		"an enabled arr with no API key": {conn: both, keys: testSecrets{radarrKey: "test-key"}, want: []string{"sonarr", "radarr"}, wantLog: "sonarr.api_key"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := capture.Default(t)
			a := newTestArrSet(t, tc.conn, &tc.keys)
			if got := a.walker.EnabledArrs(); !slices.Equal(got, tc.want) {
				t.Errorf("walked arrs = %v, want %v", got, tc.want)
			}
			if tc.wantLog != "" && !rec.HasAttr("arr.key.missing", "secret", tc.wantLog) {
				t.Errorf("no ERROR names %s: %v", tc.wantLog, rec.Records())
			}
		})
	}
}

// TestSetupLogging pins LOG_FORMAT: an unrecognized value falls back to JSON and is
// warned of by the variable's name, never its value, since the value may be a misplaced
// secret. The log says info until the settings say another level. Serial (swaps
// slog.Default and sets the environment).
func TestSetupLogging(t *testing.T) {
	ctx := t.Context()
	capture.SwapDefault(t, slog.Default())
	t.Setenv("LOG_LEVEL", "debug")
	t.Setenv("LOG_FORMAT", "leaked-secret-2")
	t.Setenv("BUILD_VERSION", "v9.8.7")
	var out bytes.Buffer
	setupLogging(&out)
	if slog.Default().Enabled(ctx, slog.LevelDebug) || !slog.Default().Enabled(ctx, slog.LevelInfo) {
		t.Error("the log does not start at info")
	}
	var first, line map[string]any
	lines := json.NewDecoder(&out)
	if err := errors.Join(lines.Decode(&first), lines.Decode(&line)); err != nil || lines.More() {
		t.Fatalf("the log is not two JSON lines: %v", err)
	}
	if first["msg"] != "lifecycle.app.started" || first["version"] != "v9.8.7" {
		t.Errorf("the first line is %v, want lifecycle.app.started with the version", first)
	}
	if line["key"] != "LOG_FORMAT" || strings.Contains(fmt.Sprint(line), "leaked-secret") {
		t.Errorf("the warning %v, want it to name LOG_FORMAT and no value", line)
	}
}

// TestArrClientHelpersPassThrough pins the other half of the typed-nil guard:
// a real client must pass through as a non-nil interface, otherwise the walker
// would treat an enabled arr as disabled.
func TestArrClientHelpersPassThrough(t *testing.T) {
	t.Parallel()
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
// configured, or with one whose API key is not set, the scout builds over a store
// opened by openStore without any network I/O (reportArrs is a no-op on nil
// clients) and cleanup is callable.
func TestBuildScout(t *testing.T) {
	t.Parallel()
	d := storeDeps(t, t.TempDir(), nil)
	db, err := openStore(t.Context(), &d)
	if err != nil {
		t.Fatalf("openStore = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	gs, err := newGates(&d, db.db, &fetchParts{}, nil, func() {})
	if err != nil {
		t.Fatalf("newGates = %v", err)
	}
	build := func(t *testing.T, parts *fetchParts) built {
		t.Helper()
		client := newProwlarrClient(nil)
		fetch := newFetchConfig(t.Context(), parts, nil, time.Now, gs, client, nil)
		return buildScout(t.Context(), &d, db, &indexer.Feed{}, parts, gs, &aniListBudget{}, fetch, &indexer.Upstreams{Live: fetch.upstream}, client)
	}
	for name, parts := range map[string]*fetchParts{
		"no arr":                         {},
		"an enabled arr with no API key": {connections: settings.Connections{Sonarr: settings.ArrConnection{Enabled: true, URL: "http://sonarr:8989"}}},
	} {
		t.Run(name, func(t *testing.T) {
			b := build(t, parts)
			if b.scout == nil {
				t.Fatal("scout = nil, want a wired scout")
			}
			b.cleanup()
		})
	}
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
	a := newArrSet(t.Context(), conn, arrTags{}, keys.outbound(), testGates(t, conn), time.Now)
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
	db, err := openStore(t.Context(), &d)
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
// reachable arr logs arr.api.reachable with its name, version, API generation and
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
				"arr": "sonarr", "version": "4.0.20.3014", "api": "v3", "deprecated": "false",
				"series_orders": "false", "season_titles": "false", "translations": "false",
				"anime_ids": "false",
			},
		},
		{
			name:   "Sonarr v5 (API v5)",
			routes: sonarr5Routes,
			want: map[string]string{
				"arr": "sonarr", "version": "5.0.0.2635", "api": "v5", "deprecated": "false",
				"series_orders": "true", "season_titles": "true", "translations": "true",
				"anime_ids": "true",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := capture.Default(t)
			reportArrs(t.Context(), boundArrs(t, newTestSonarr(t, newFakeArr(t, tc.routes()).URL), nil))

			if n := rec.CountExact("arr.api.reachable"); n != 1 {
				t.Fatalf("arr.api.reachable lines = %d, want 1; messages = %q", n, rec.Messages())
			}
			for key, want := range tc.want {
				if got, _ := rec.AttrValueExact("arr.api.reachable", capture.AttrName(key)); got != want {
					t.Errorf("arr.api.reachable %s = %q, want %q", key, got, want)
				}
			}
			if v, _ := rec.Attr("arr.api.reachable", "api"); v.Kind() != slog.KindString {
				t.Errorf("api attr kind = %v, want a string", v.Kind())
			}
			if got, want := reachableAttrKeys(rec, "arr.api.reachable"), slices.Sorted(maps.Keys(tc.want)); !slices.Equal(got, want) {
				t.Errorf("arr.api.reachable attr keys = %q, want %q", got, want)
			}
		})
	}
	t.Run("Radarr (API v3)", func(t *testing.T) {
		rec := capture.Default(t)
		reportArrs(t.Context(), boundArrs(t, nil, newTestRadarr(t, newFakeArr(t, radarrRoutes()).URL)))

		if n := rec.CountExact("arr.api.reachable"); n != 1 {
			t.Fatalf("arr.api.reachable lines = %d, want 1; messages = %q", n, rec.Messages())
		}
		for key, want := range map[capture.AttrName]string{"arr": "radarr", "version": "6.4.4.10685", "api": "v3", "deprecated": "false"} {
			if got, _ := rec.AttrValueExact("arr.api.reachable", key); got != want {
				t.Errorf("arr.api.reachable %s = %q, want %q", key, got, want)
			}
		}
	})
}

// TestSonarrReachableAttrsNamesEachFeature pins each feature attribute to its
// own sonarr.Features flag: both engines report SeriesOrders with SeasonTitles
// and Translations with AnimeIDs (arrapi's Features), so only a one-hot Features
// value tells a swapped pair apart.
func TestSonarrReachableAttrsNamesEachFeature(t *testing.T) {
	t.Parallel()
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
// reason, logs one WARN arr.api.unsupported carrying the arr, class and the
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

			const msg = "arr.api.unsupported"
			if !rec.HasAttr(msg, "arr", tc.arr) {
				t.Errorf("no %q line names %s", msg, tc.arr)
			}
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
			if rec.Contains("arr.api.reachable") || rec.Contains("arr.api.check_failed") {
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

	if got, want := rec.AttrValuesExact("arr.api.check_failed", "arr"), []string{"sonarr", "radarr"}; !slices.Equal(got, want) || rec.CountLevel(slog.LevelWarn, "arr.api.check_failed") != len(want) {
		t.Errorf("ping-failed WARN lines name %q, want %q; messages = %q", got, want, rec.Messages())
	}
	if rec.Contains("arr.api.unsupported") {
		t.Errorf("the unsupported-API line was logged for a 500: %q", rec.Messages())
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
			level: slog.LevelDebug, msg: "arr.api.check_cancelled",
		},
		{
			name: "a wrapped unsupported API", err: fmt.Errorf("info: %w", &arrapi.UnsupportedAPIError{Reason: arrapi.ReasonWrongApp, App: "Radarr", Want: "Sonarr"}),
			level: slog.LevelWarn, msg: "arr.api.unsupported",
			attrs: map[string]string{"class": "arr_unsupported", "reason": "wrong_app"},
		},
		{
			name: "a server error", err: &arrapi.StatusError{Path: "/api", Code: 503},
			level: slog.LevelWarn, msg: "arr.api.check_failed",
			attrs: map[string]string{"class": "arr_status", "status": "503"},
		},
		{
			name: "a server error quoting a tracker url",
			err: &arrapi.StatusError{
				Path: "/api", Code: 500,
				Message: "indexer " + sentinel + " failed",
				Body:    "see https://tracker.example/rss/" + sentinel + "/feed",
			},
			level: slog.LevelWarn, msg: "arr.api.check_failed",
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
			if arr := got["arr"]; arr != "sonarr" {
				t.Errorf("the line names %q, want sonarr", arr)
			}
			delete(got, "arr")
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

// TestBuildIndexer pins the Torznab feed server wiring hermetically: the
// server and its request facts are built whatever the Indexer part holds (New
// is pure assembly, so nothing is loaded yet), and cleanup is callable.
func TestBuildIndexer(t *testing.T) {
	t.Parallel()
	bi := indexerOnStore(t)
	if bi.indexer == nil || bi.facts == nil {
		t.Fatalf("indexer %v, facts %v; want a wired Torznab feed server and its facts", bi.indexer, bi.facts)
	}
	bi.cleanup()
}

// indexerOnStore is buildIndexer with every scope off over a fresh store,
// closed at the test's end.
func indexerOnStore(t *testing.T) builtIndexer {
	t.Helper()
	d := storeDeps(t, t.TempDir(), nil)
	ss := d.schema
	db, err := openStore(t.Context(), &d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	off := &indexer.UpstreamConfig{}
	return buildIndexer(&db, &ss, &indexer.Upstreams{Live: func() *indexer.UpstreamConfig { return off }}, newProwlarrClient(nil), time.Now, nil)
}

// TestLogFailure pins the level and name of the daemon's start error
// line: a routine shutdown is a WARN, anything else an ERROR.
func TestLogFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		err       error
		wantLevel slog.Level
		wantMsg   string
	}{
		"shutdown": {
			err:       fmt.Errorf("cycle: %w", context.Canceled),
			wantLevel: slog.LevelWarn,
			wantMsg:   "app.start.cancelled",
		},
		"operation timeout is a genuine fault": {
			err:       fmt.Errorf("walk: %w", context.DeadlineExceeded),
			wantLevel: slog.LevelError,
			wantMsg:   "app.start.failed",
		},
		"plain fault": {
			err:       errors.New("sonarr unreachable"),
			wantLevel: slog.LevelError,
			wantMsg:   "app.start.failed",
		},
	} {
		t.Run(name, func(t *testing.T) {
			rec := capture.Default(t)
			logFailure(tc.err, t.TempDir())
			if got := rec.Records(); len(got) != 1 || got[0].Level != tc.wantLevel || got[0].Message != tc.wantMsg {
				t.Errorf("lines = %v, want one %v %s", got, tc.wantLevel, tc.wantMsg)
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
		if os.Getenv(envDataDir.String()) == "" {
			fmt.Fprintln(os.Stderr, envDataDir.String()+" is not set")
			os.Exit(1)
		}
		os.Args = append([]string{"seadex-scout"}, strings.Fields(args)...)
		main()
		os.Exit(0)
	}
	again.Pause = time.Millisecond
	_, err := storetest.Empty()
	if err = errors.Join(err, flag.Set("rapid.checks", rapidRounds)); err != nil { // before the command line, which wins
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// startPollDaemon serves a real executor over a new store on sock until the
// test ends.
func startPollDaemon(t *testing.T, sock string, run passes.RunFunc) {
	t.Helper()
	d := storeDeps(t, t.TempDir(), nil)
	ss := d.schema
	db, err := openStore(t.Context(), &d)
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

// TestPollSaysWhyNoCheckRuns: an app that cannot run a check is there and says why, so poll sends
// nobody to start the container.
func TestPollSaysWhyNoCheckRuns(t *testing.T) {
	for reason, says := range map[string]string{
		string(store.ReasonUnreadable):   "the store cannot be opened",
		string(store.ReasonFormat):       "the store cannot be opened",
		string(store.ReasonUpdateFailed): "the store cannot be opened",
		passes.LostStore:                 "the data is gone",
		passes.NotSaving:                 "nothing can be saved",
	} {
		t.Run(reason, func(t *testing.T) {
			rec := capture.Default(t)
			sock := filepath.Join(t.TempDir(), "run", "trigger.sock")
			ln, err := passes.ListenTrigger(sock)
			if err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithCancel(t.Context())
			done := onTrigger(ln, func(ln net.Listener) error { return passes.RefuseTrigger(ctx, ln, reason) })
			defer func() { stop(); <-done }()
			for range 2 {
				if code := runPollClient(t.Context(), nil, sock); code != 1 {
					t.Errorf("exit = %d, want 1", code)
				}
			}
			if n := rec.CountLevel(slog.LevelWarn, "poll.pass.failed"); n != 2 || !rec.HasAttr("poll.pass.failed", "reason", reason) || !rec.AttrContains("poll.pass.failed", "detail", says) {
				t.Errorf("%d lines for two polls, want both with %s and %q: %v", n, reason, says, rec.Records())
			}
		})
	}
}

// TestPollTellsTheWrongUserFromAMissingDaemon: root passes the rights of the folder and is refused by
// the daemon of another user, as a schedule outside runs poll that names no user.
func TestPollTellsTheWrongUserFromAMissingDaemon(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"a folder that keeps the user out": {fmt.Errorf("dial: %w", syscall.EACCES), true},
		"a daemon of another user":         {fmt.Errorf("dial: %w", &ownersock.Error{Code: ownersock.CodePeerRefused}), true},
		"no daemon":                        {fmt.Errorf("dial: %w", &ownersock.Error{Code: ownersock.CodeUnavailable}), false},
	} {
		if got := wrongUser(fmt.Errorf("%w: %w", trigger.ErrUnreachable, tc.err)); got != tc.want {
			t.Errorf("%s: wrongUser = %t, want %t", name, got, tc.want)
		}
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
	if n := rec.CountLevel(slog.LevelError, "poll.connection.lost"); n != 1 {
		t.Errorf("ERROR lines naming the lost daemon = %d, want 1: %v", n, rec.Messages())
	}
}

// TestReportIsAnUnknownSubcommand: `report` meets the refusal every unknown
// word meets, exit 2 naming the valid invocations, before anything in the
// data folder opens.
func TestReportIsAnUnknownSubcommand(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"report", "reprot"} {
		t.Run(word, func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.CommandContext(t.Context(), self)
			cmd.Env = append(os.Environ(), mainHelperArgsEnv+"="+word, envDataDir.String()+"="+dir, childGORACE())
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
				t.Errorf("the line has no error_type: %s", lines[0])
			}
			if made, err := os.ReadDir(dir); err != nil || len(made) > 0 {
				t.Errorf("%s made %v in the data folder, %v; want nothing", word, made, err)
			}
		})
	}
}

// TestHelpAndVersion: both answer on standard output and with 0, and also where a start fails, as
// with a data folder that is no absolute path. Help for a command that does not exist is refused
// as the command is.
func TestHelpAndVersion(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		words, dir string
		want       []string
		code       int
	}{
		{words: "version", dir: "data", want: []string{"v9.8.7\n"}},
		{words: "help", dir: "data", want: []string{"seadex-scout poll [--full | --reevaluate]\n", "seadex-scout admin <command>\n", "seadex-scout store <command>\n", "seadex-scout version\n"}},
		{words: "help poll", dir: "data", want: []string{"seadex-scout poll [--full | --reevaluate]\n"}},
		{words: "help admin", dir: "data", want: []string{"seadex-scout admin temporary-password"}},
		{words: "help store", dir: "data", want: []string{"seadex-scout store restore"}},
		{words: "admin help", dir: "data", want: []string{"seadex-scout admin temporary-password"}},
		{words: "store help", dir: "data", want: []string{"seadex-scout store restore"}},
		{words: "help reprot", dir: t.TempDir(), code: 2, want: []string{validArgsHint}},
		{words: "version 3", dir: t.TempDir(), code: 2, want: []string{validArgsHint}},
	} {
		t.Run(c.words, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), self)
			cmd.Env = append(os.Environ(), mainHelperArgsEnv+"="+c.words, envDataDir.String()+"="+c.dir, "BUILD_VERSION=v9.8.7", childGORACE())
			out, _ := cmd.Output()
			if code := cmd.ProcessState.ExitCode(); code != c.code {
				t.Errorf("seadex-scout %s exits %d, want %d", c.words, code, c.code)
			}
			said := strings.NewReplacer(`\u003c`, "<", `\u003e`, ">").Replace(string(out))
			for _, want := range c.want {
				if !strings.Contains(said, want) {
					t.Errorf("seadex-scout %s does not say %q:\n%s", c.words, want, said)
				}
			}
			if c.words == "version" && said != c.want[0] {
				t.Errorf("seadex-scout version prints %q, want %q alone", said, c.want[0])
			}
		})
	}
}

// TestAdminResetPasswordIsUnknown: `admin reset-password` exits 2 and names the
// commands there are, before any socket call.
func TestAdminResetPasswordIsUnknown(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), self)
	cmd.Env = append(os.Environ(), mainHelperArgsEnv+"=admin reset-password --keep-keys", envDataDir.String()+"="+t.TempDir(), childGORACE())
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("seadex-scout admin reset-password: %v, want exit 2; output:\n%s", err, out)
	}
	if !strings.Contains(string(out), "temporary-password") {
		t.Errorf("the output names no temporary-password:\n%s", out)
	}
}

// invalidInvocationLine decodes line, failing t unless it is the ERROR
// invalid-invocation line naming the valid invocations.
func invalidInvocationLine(t *testing.T, line string) (rec struct {
	Level, Msg, Valid string
	ErrorKind         string `json:"error_type"`
},
) {
	t.Helper()
	if err := json.Unmarshal([]byte(line), &rec); err != nil {
		t.Fatalf("the line is not JSON: %v: %s", err, line)
	}
	if rec.Level != "ERROR" || rec.Msg != "app.command.refused" {
		t.Errorf("line = %s %q, want ERROR %q", rec.Level, rec.Msg, "app.command.refused")
	}
	if rec.Valid != validArgsHint {
		t.Errorf("valid = %q, want %q", rec.Valid, validArgsHint)
	}
	return rec
}

// getHealthz is the answer to GET /healthz on checks: the status and the trimmed
// body.
func getHealthz(t *testing.T, checks []health.Check) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	health.CheckHandler(checks...).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://192.0.2.10:29301/healthz", nil))
	return w.Code, strings.TrimSpace(w.Body.String())
}

// waitHealthz polls /healthz on checks until it answers want, the owner having
// set the verdict, failing after 10 seconds; it returns the last answer.
func waitHealthz(t *testing.T, checks []health.Check, want int) (int, string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		code, body := getHealthz(t, checks)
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

// TestAFailedStartSaysWhatHelps: the line of a start that could not write names the
// folder, the user and the command, and that of a port its variable. A port that is
// forbidden is no folder.
func TestAFailedStartSaysWhatHelps(t *testing.T) {
	at := func(err error) error {
		return fmt.Errorf("the certificate: %w", &fs.PathError{Op: "mkdirat", Path: "tls", Err: err})
	}
	chown := fmt.Sprintf("user %[1]d may not write in /data: run `chown -R %[1]d:%[2]d` and `chmod -R u+rwX` as root", os.Getuid(), os.Getgid())
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"another user's":   {at(syscall.EACCES), chown},
		"not permitted":    {at(syscall.EPERM), chown},
		"only for reading": {at(syscall.EROFS), "/data can only be read: mount it without :ro"},
		"a full disk":      {at(syscall.ENOSPC), ""},
		"a forbidden port": {&net.OpError{Op: "listen", Net: "tcp", Err: os.NewSyscallError("bind", syscall.EACCES)}, ""},
		"a port in use": {
			&server.PortError{Err: fmt.Errorf("cannot listen on LISTEN_ADDR: %w", syscall.EADDRINUSE)},
			"cannot listen on LISTEN_ADDR: address already in use; stop the program that has it",
		},
		"no mounted folder": {sqlitestore.ErrNotMounted, "the data folder is not mounted"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := capture.Default(t)
			logFailure(tc.err, "/data")
			got, said := rec.AttrValueExact("app.start.failed", "fix")
			if said != (tc.want != "") || !strings.HasPrefix(got, tc.want) {
				t.Errorf("fix = %q (said: %t), want %q", got, said, tc.want)
			}
		})
	}
}
