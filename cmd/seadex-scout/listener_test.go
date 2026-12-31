package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// freeAddrPair answers two loopback addresses that differ and that no
// listener holds when it returns: both listeners stay open until both ports
// are chosen, so the kernel cannot hand one port out twice.
func freeAddrPair(t *testing.T) (product, ops string) {
	t.Helper()
	var addrs [2]string
	for i := range addrs {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ln.Close() }()
		addrs[i] = ln.Addr().String()
	}
	return addrs[0], addrs[1]
}

// probeClient bounds each request, so a connection a listener accepts and
// never answers fails the poll within its deadline.
var probeClient = &http.Client{Timeout: time.Second, Transport: &http.Transport{
	DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // the test's own certificate
}}

// waitServing polls url until it answers, failing after 10 seconds.
func waitServing(t *testing.T, url string) *http.Response {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := probeClient.Get(url)
		if err == nil {
			return resp
		}
		if time.Now().After(deadline) {
			t.Fatalf("the listener never answered %s: %v", url, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// pollDraining polls url until it answers other than 200, failing after 5
// seconds, and returns that answer.
func pollDraining(t *testing.T, url string) (code int, body string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := probeClient.Get(url)
		if err == nil {
			b, rerr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			// A request at the very moment the drain begins can name the health
			// check instead, so it is asked again.
			if rerr == nil && resp.StatusCode != http.StatusOK && !strings.Contains(string(b), "has stopped updating") {
				return resp.StatusCode, string(b)
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never answered other than 200 within 5 s: %v", url, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// listen binds cfg's server on free loopback ports, answering the listeners
// and the HTTPS and ops addresses. Nobody has an account in it.
func listen(t *testing.T, cfg *server.Config) (ls *server.Listeners, product, ops string) {
	t.Helper()
	cfg.Addr, cfg.OpsAddr = freeAddrPair(t)
	cfg.PlainAddr = "127.0.0.1:0"
	st, err := store.Open(t.Context(), t.TempDir(), store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	people, err := st.People()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Keys = sealed.NewEphemeral()
	re, err := openReach(t.Context(), &composeDeps{dir: t.TempDir(), clock: passes.WallClock{}}, &reachInputs{db: people, keys: cfg.Keys})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = re.close() })
	cfg.People, cfg.Certs, cfg.Trusted = re.people, re.certs, re.trusted
	cfg.Sections, cfg.File, cfg.Deps.Settings = settings.New(cfg.Keys), st.File, &composed{}
	srv, err := server.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ls, err = srv.Listen(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return ls, cfg.Addr, cfg.OpsAddr
}

// TestStartListener runs the two listeners the daemon starts: they serve
// until stop, and stop returns once they drained, or once a request that
// outlasts the grace was cut off and has ended. Serial: capture swaps slog.Default.
func TestStartListener(t *testing.T) {
	t.Run("serves until stop and stops clean", func(t *testing.T) {
		rec := capture.Default(t)
		ls, product, ops := listen(t, &server.Config{})
		stop := startListener(t.Context(), ls)
		resp := waitServing(t, "http://"+ops+"/healthz")
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET /healthz on the ops listener = %d, want 200", resp.StatusCode)
		}
		resp = waitServing(t, "https://"+product+"/api/openapi.json")
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET /api/openapi.json on the product port = %d, want 200", resp.StatusCode)
		}
		stop()
		for _, addr := range []string{product, ls.PlainAddr().String(), ops} {
			if _, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
				t.Errorf("%s still accepts after stop returned", addr)
			}
		}
		for _, r := range rec.Records() {
			if r.Level >= slog.LevelWarn {
				t.Errorf("a clean stop logged %v %q", r.Level, r.Message)
			}
		}
	})

	t.Run("a request that outlasts the grace is cut off and ends before stop returns, and healthz answers 503 through the drain", func(t *testing.T) {
		rec := capture.Default(t)
		entered := make(chan struct{})
		var ended atomic.Bool
		feed := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			close(entered)
			<-r.Context().Done()
			time.Sleep(100 * time.Millisecond) // its last read of what the stop closes next
			ended.Store(true)
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		marks := healthmark.New()
		ownHealth(ctx, marks)
		marks.Ready()
		ls, _, ops := listen(t, &server.Config{Torznab: feed, Deps: server.Deps{Health: marks.Checks()}})
		stop := startListener(ctx, ls)
		resp := waitServing(t, "http://"+ops+"/healthz")
		_ = resp.Body.Close()
		go func() {
			if resp, err := http.Get("http://" + ls.PlainAddr().String() + "/nyaa/api?t=caps"); err == nil {
				_ = resp.Body.Close()
			}
		}()
		<-entered

		start := time.Now()
		cancel()
		took := make(chan time.Duration, 1)
		go func() {
			stop()
			took <- time.Since(start)
		}()
		code, body := pollDraining(t, "http://"+ops+"/healthz")
		if code != http.StatusServiceUnavailable || !strings.Contains(body, "starting or stopping") {
			t.Errorf("ops /healthz during the drain = %d %s, want 503 naming starting or stopping", code, body)
		}
		if d := <-took; d < 2*time.Second || d > 8*time.Second {
			t.Errorf("stop took %v, want the grace of 3 s and not much more", d)
		}
		if !ended.Load() {
			t.Error("stop returned while the request still ran")
		}
		if n := rec.CountLevel(slog.LevelWarn, "listener shutdown budget expired; in-flight requests aborted"); n != 1 {
			t.Errorf("drain WARN lines = %d, want 1: %v", n, rec.Messages())
		}
	})
}

// TestLogListenerStop classifies the listener's Run errors: the end of a
// shutdown is a WARN, a failure while the daemon runs an ERROR. Serial:
// capture swaps slog.Default.
func TestLogListenerStop(t *testing.T) {
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for name, tc := range map[string]struct {
		ctx       context.Context
		err       error
		wantMsg   string
		wantLevel slog.Level
	}{
		"the shutdown grace expired": {
			ctx: cancelled, err: fmt.Errorf("server: %w", context.DeadlineExceeded),
			wantMsg: "listener shutdown budget expired; in-flight requests aborted", wantLevel: slog.LevelWarn,
		},
		"the shutdown ended it": {
			ctx: cancelled, err: fmt.Errorf("server: %w", context.Canceled),
			wantMsg: "listener stopped during shutdown", wantLevel: slog.LevelWarn,
		},
		"a fault while running": {
			ctx: t.Context(), err: errors.New("server: accept: too many open files"),
			wantMsg: "listener stopped", wantLevel: slog.LevelError,
		},
	} {
		t.Run(name, func(t *testing.T) {
			rec := capture.Default(t)
			logListenerStop(tc.ctx, tc.err)
			got := rec.Records()
			if len(got) != 1 || got[0].Message != tc.wantMsg || got[0].Level != tc.wantLevel {
				t.Errorf("records = %v, want one %v %q", rec.Messages(), tc.wantLevel, tc.wantMsg)
			}
		})
	}
}

// TestReadListenEnv reads the listeners' variables: the addresses, and the two
// lists as they were written, which openReach judges.
func TestReadListenEnv(t *testing.T) {
	t.Setenv(server.ListenVar, "127.0.0.1:9201")
	t.Setenv(server.PlainListenVar, "127.0.0.1:9202")
	t.Setenv(server.OpsListenVar, "127.0.0.1:9200")
	t.Setenv(wire.AllowedHostsVar, "nas.lan, ab.example.com")
	t.Setenv(envTrustedProxies.String(), "172.18.0.0/16, 10.0.0.5")
	got := readListenEnv()
	want := listenEnv{
		addr: "127.0.0.1:9201", plain: "127.0.0.1:9202", ops: "127.0.0.1:9200",
		hosts: []string{"nas.lan", "ab.example.com"}, proxies: []string{"172.18.0.0/16", "10.0.0.5"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("readListenEnv = %+v, want %+v", got, want)
	}
}

// TestAnUnsetListIsNoFault: a start without ALLOWED_HOSTS and TRUSTED_PROXIES logs no
// ERROR, and nothing is wrong with how people reach the app.
func TestAnUnsetListIsNoFault(t *testing.T) {
	t.Setenv(wire.AllowedHostsVar, "")
	t.Setenv(envTrustedProxies.String(), "")
	rec := capture.Default(t)
	env := readListenEnv()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{hosts: env.hosts, trustedProxies: env.proxies})
	if n := rec.CountLevel(slog.LevelError, ""); n != 0 {
		t.Errorf("%d ERROR lines, want none: %v", n, rec.Messages())
	}
	if got := p.c.reach.conditions(); len(got) != 0 {
		t.Errorf("the conditions of the ways in = %+v, want none", got)
	}
}

// TestBadListEntriesAreNamedByPlace: an entry of either list that cannot be
// used is dropped with one ERROR naming the variable and its place, never its
// text, since a credential miswired into the variable would reach the log. The
// others count.
func TestBadListEntriesAreNamedByPlace(t *testing.T) {
	const typed = "sentinel_not_an_address"
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{
		trustedProxies: []string{typed, "10.0.0.5", "0.0.0.0/0"}, hosts: []string{"nas.lan", typed + "/x"},
	})
	for variable, want := range map[string][]string{envTrustedProxies.String(): {"1", "3"}, wire.AllowedHostsVar: {"2"}} {
		var at []string
		for _, r := range rec.Records() {
			attrs := map[string]string{}
			r.Attrs(func(a slog.Attr) bool { attrs[a.Key] = a.Value.String(); return true })
			if r.Level == slog.LevelError && attrs["variable"] == variable {
				at = append(at, attrs["position"])
			}
		}
		if !slices.Equal(at, want) {
			t.Errorf("%s: refused at %v, want %v", variable, at, want)
		}
	}
	if strings.Contains(logText(t, rec), typed) {
		t.Error("an entry's text reached the log")
	}
	b := p.atHomeBrowser()
	b.host = "nas.lan"
	if w := b.ask(t, http.MethodGet, "/api/auth/state", ""); w.Code != http.StatusOK {
		t.Errorf("by the name beside the bad one = %d %s, want 200", w.Code, w.Body)
	}
	if got := p.c.reach.trusted.Live(); len(got) != 1 || got[0].String() != "10.0.0.5/32" {
		t.Errorf("trusted = %v, want the one address", got)
	}
	d := decodeAnswer[wire.HealthDetail](t, "access", p.call(t, p.ownerSession(t, time.Now()), http.MethodGet, "/api/health/access", nil), http.StatusOK)
	if d.Component.State == wire.HealthOK {
		t.Errorf("the component access = %+v, want the bad entries told", d.Component)
	}
}
