package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/seadex-scout/internal/server/porttest"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// lockedBuffer is a log sink a serving goroutine and the test share.
type lockedBuffer struct {
	b  bytes.Buffer
	mu sync.Mutex
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// serveListeners opens ports with set for cfg's server and serves them until the test ends,
// answering their addresses. logs holds the server's log unless cfg names its own logger.
func serveListeners(t *testing.T, cfg *Config, set *httpserver.PortSettings) (at httpserver.PortAddrs, logs *lockedBuffer) {
	t.Helper()
	logs = &lockedBuffer{}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewTextHandler(logs, nil))
	}
	s, _ := testServer(t, cfg)
	c := httpserver.PortsConfig{Name: "seadex-scout", DataDir: t.TempDir(), Addrs: porttest.Loopback, Logger: cfg.Log, Settings: *set}
	c.Addrs.Ops = "127.0.0.1:0"
	s.Ops(&c)
	ports, err := httpserver.OpenPorts(t.Context(), &c)
	if err != nil {
		t.Fatalf("OpenPorts: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, ports) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve after cancel = %v, want nil", err)
		}
	})
	return ports.Addrs(), logs
}

// tcpAnswer is one response read whole.
type tcpAnswer struct {
	header http.Header
	body   []byte
	code   int
}

// overTCP sends method path to addr with Host host, over plain HTTP, and
// overHTTPS the same over TLS; neither follows a redirect.
func overTCP(t *testing.T, addr, host, method, path string) tcpAnswer {
	t.Helper()
	return overURL(t, "http://"+addr+path, host, method)
}

func overHTTPS(t *testing.T, addr, host, method, path string) tcpAnswer {
	t.Helper()
	return overURL(t, "https://"+addr+path, host, method)
}

func overURL(t *testing.T, url, host, method string) tcpAnswer {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	client := &http.Client{
		Timeout:       5 * time.Second,
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return tcpAnswer{code: resp.StatusCode, header: resp.Header, body: body}
}

// opsPaths are the ops listener's three routes.
var opsPaths = []string{"/healthz", "/readyz", "/metrics"}

func TestThreePorts(t *testing.T) {
	at, _ := serveListeners(t, &Config{}, &httpserver.PortSettings{})
	product, plain, ops := at.HTTPS, at.Plain, at.Ops
	unmatched := overHTTPS(t, product, "192.0.2.10:29300", http.MethodGet, "/no-such-page")
	for _, path := range opsPaths {
		name := strings.TrimPrefix(path, "/")
		for _, host := range []string{"127.0.0.1:29301", "localhost:29301", "192.0.2.10:29301", "[2001:db8::1]:29301"} {
			t.Run("the ops listener answers "+name+" for "+host, func(t *testing.T) {
				a := overTCP(t, ops, host, http.MethodGet, path)
				if a.code != http.StatusOK {
					t.Errorf("GET %s with Host %s = %d %s, want 200", path, host, a.code, a.body)
				}
				if path == "/metrics" && a.header.Get(treeHeader) != "metrics" {
					t.Errorf("GET /metrics with Host %s did not reach the metrics handler", host)
				}
				if got := a.header.Get("Cache-Control"); path != "/metrics" && got != "no-store" {
					t.Errorf("GET %s Cache-Control = %q, want no-store", path, got)
				}
				checkPolicy(t, "GET "+path+" on the ops listener", a.header, wantCSP)
			})
		}
		t.Run(name+" on the product port is the app tree's unmatched answer", func(t *testing.T) {
			a := overHTTPS(t, product, "192.0.2.10:29300", http.MethodGet, path)
			if a.code != unmatched.code || a.header.Get("Content-Type") != unmatched.header.Get("Content-Type") || a.header.Get(treeHeader) != "" {
				t.Errorf("GET %s on the product port = %d %s %q, want the unmatched answer %d %s",
					path, a.code, a.header.Get("Content-Type"), a.body, unmatched.code, unmatched.header.Get("Content-Type"))
			}
		})
	}
	for _, path := range []string{"/", "/openapi.json", "/api/openapi.json", "/api/reference", "/nyaa/api?t=caps", "/healthz/x", "/library"} {
		t.Run("another ops path answers 404"+strings.ReplaceAll(path, "/", "_"), func(t *testing.T) {
			a := overTCP(t, ops, "127.0.0.1:29301", http.MethodGet, path)
			if env := decodeEnvelope(t, bytes.NewReader(a.body)); a.code != http.StatusNotFound || env.Code != wire.CodeNotFound {
				t.Errorf("GET %s on the ops listener = %d %s, want 404 not_found", path, a.code, a.body)
			}
		})
	}
	t.Run("an ops path refuses POST", func(t *testing.T) {
		a := overTCP(t, ops, "127.0.0.1:29301", http.MethodPost, "/healthz")
		if a.code != http.StatusMethodNotAllowed {
			t.Errorf("POST /healthz on the ops listener = %d, want 405", a.code)
		}
	})
	t.Run("the plain port serves the feed, and leads the rest to HTTPS", func(t *testing.T) {
		_, port, err := net.SplitHostPort(product)
		if err != nil {
			t.Fatal(err)
		}
		if a := overTCP(t, plain, "127.0.0.1:29302", http.MethodGet, "/nyaa/api?t=caps"); a.header.Get(treeHeader) != "torznab" {
			t.Errorf("GET /nyaa on the plain port = %d %s, did not reach the feed", a.code, a.body)
		}
		for _, path := range []string{"/", "/api/library", "/healthz"} {
			if a := overTCP(t, plain, "127.0.0.1:29302", http.MethodGet, path); a.code != http.StatusPermanentRedirect || a.header.Get("Location") != "https://127.0.0.1:"+port+path {
				t.Errorf("GET %s on the plain port = %d to %q, want 308 to HTTPS", path, a.code, a.header.Get("Location"))
			}
		}
		if a := overHTTPS(t, product, "127.0.0.1:29300", http.MethodGet, "/nyaa/api?t=caps"); a.header.Get(treeHeader) != "torznab" {
			t.Errorf("GET /nyaa over HTTPS = %d %s, did not reach the feed", a.code, a.body)
		}
	})
}

// TestOpsListenerInTheHoldState: with the store unable to open the ops
// listener still answers, and /healthz names the class.
func TestOpsListenerInTheHoldState(t *testing.T) {
	at, _ := serveListeners(t, &Config{Hold: "damaged", Deps: Deps{Health: failing()}}, &httpserver.PortSettings{})
	ops := at.Ops
	for _, host := range []string{"127.0.0.1:29301", "192.0.2.10:29301"} {
		t.Run("healthz for "+host, func(t *testing.T) {
			a := overTCP(t, ops, host, http.MethodGet, "/healthz")
			if a.code != http.StatusServiceUnavailable || !strings.Contains(string(a.body), "store_unreadable: made-up") {
				t.Errorf("GET /healthz = %d %s, want 503 naming the class", a.code, a.body)
			}
			checkPolicy(t, "GET /healthz in the hold state", a.header, wantCSP)
		})
		t.Run("metrics for "+host, func(t *testing.T) {
			if a := overTCP(t, ops, host, http.MethodGet, "/metrics"); a.code != http.StatusOK || a.header.Get(treeHeader) != "metrics" {
				t.Errorf("GET /metrics = %d, want the metrics handler's 200", a.code)
			}
		})
	}
}

// TestOpsHostCheck: the ops port answers to the names for monitoring, and refuses any other one.
func TestOpsHostCheck(t *testing.T) {
	at, _ := serveListeners(t, &Config{}, &httpserver.PortSettings{OpsHosts: []string{"seadex-scout"}})
	ops := at.Ops
	for _, path := range opsPaths {
		t.Run("a listed name answers "+strings.TrimPrefix(path, "/"), func(t *testing.T) {
			if a := overTCP(t, ops, "seadex-scout:29301", http.MethodGet, path); a.code != http.StatusOK {
				t.Errorf("GET %s with Host seadex-scout:29301 = %d %s, want 200", path, a.code, a.body)
			}
		})
		t.Run("an unlisted name is refused on "+strings.TrimPrefix(path, "/"), func(t *testing.T) {
			a := overTCP(t, ops, "rebind.example", http.MethodGet, path)
			env := decodeEnvelope(t, bytes.NewReader(a.body))
			if a.code != http.StatusForbidden || env.Code != wire.CodeHostNotAllowed || !strings.Contains(env.Remediation, "monitoring") {
				t.Errorf("GET %s with Host rebind.example = %d %s, want 403 host_not_allowed with the remedy", path, a.code, a.body)
			}
		})
	}
}

func TestOpsAddr(t *testing.T) {
	for _, tc := range []struct{ name, raw, want string }{
		{"unset", "", ":29301"},
		{"blank", " \t", ":29301"},
		{"edge spaces cut", " 127.0.0.1:9200\n", "127.0.0.1:9200"},
		{"an address honoured", "127.0.0.1:9200", "127.0.0.1:9200"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := OpsAddr(tc.raw); got != tc.want {
				t.Errorf("OpsAddr(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

// writeUntilCut writes until a write fails, reporting the error and how long
// it took on cut.
func writeUntilCut(cut chan<- error) http.Handler {
	chunk := bytes.Repeat([]byte("x"), 64<<10)
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for {
			if _, err := w.Write(chunk); err != nil {
				cut <- err
				return
			}
		}
	})
}

// TestSlowReaderCutAtEachTreesWriteDeadline covers the product port's two
// trees; the ops listener's timeouts are httpserver's ListenOps's own.
func TestSlowReaderCutAtEachTreesWriteDeadline(t *testing.T) {
	orig := routeWriteTimeout
	routeWriteTimeout = 200 * time.Millisecond
	t.Cleanup(func() { routeWriteTimeout = orig })
	cut := make(chan error, 2)
	var buf bytes.Buffer
	s, _ := testServer(t, &Config{
		Log: slog.New(slog.NewTextHandler(&buf, nil)), Torznab: writeUntilCut(cut), TorznabWriteTimeout: 300 * time.Millisecond,
		UI: writeUntilCut(cut),
	})
	ts := httptest.NewServer(secure(t, s))
	t.Cleanup(ts.Close)
	for _, tc := range []struct{ tree, path string }{{"torznab", "/nyaa"}, {"ui", "/library"}} {
		t.Run(tc.tree, func(t *testing.T) {
			conn, err := net.Dial("tcp", ts.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			start := time.Now()
			if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\n\r\n", tc.path, ts.Listener.Addr()); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-cut:
				if !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Errorf("the write failed with %v, want the deadline", err)
				}
				if took := time.Since(start); took > 3*time.Second {
					t.Errorf("cut after %v", took)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("a reader that never reads held the handler past its write deadline")
			}
		})
	}
}

// TestALineOutlivesTheWriteDeadline: a line of the live lists is one answer that
// goes on, so the deadline of an answer must not end it.
func TestALineOutlivesTheWriteDeadline(t *testing.T) {
	orig := routeWriteTimeout
	routeWriteTimeout = 200 * time.Millisecond
	t.Cleanup(func() { routeWriteTimeout = orig })
	f := newReadsFixture(t)
	ts := httptest.NewUnstartedServer(secure(t, f.srv))
	ts.StartTLS()
	t.Cleanup(ts.Close)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+"/api/lists/live?kind="+store.TopicHealth, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	f.as(req)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := bufio.NewScanner(resp.Body)
	for lines.Scan() && !strings.HasPrefix(lines.Text(), "data:") {
	}
	if resp.StatusCode != http.StatusOK || !strings.Contains(lines.Text(), store.TopicHealth) {
		t.Fatalf("the line opens with %d %q", resp.StatusCode, lines.Text())
	}
	time.Sleep(3 * routeWriteTimeout)
	f.srv.Moved(store.TopicHealth)
	for lines.Scan() {
		if strings.HasPrefix(lines.Text(), "data:") {
			return
		}
	}
	t.Errorf("the line ended (%v) before it told of a change after the write deadline", lines.Err())
}

// TestSixtyFourLines: one more than the limit is refused with its code, and the
// place of one that ended is free again.
func TestSixtyFourLines(t *testing.T) {
	f := newReadsFixture(t)
	ts := httptest.NewUnstartedServer(secure(t, f.srv))
	ts.StartTLS()
	t.Cleanup(ts.Close)
	const perSession = 16 // access's own limit for one session
	var as caller
	opened := 0
	open := func() (status int, body string, end func()) {
		t.Helper()
		if opened%perSession == 0 {
			as = f.creds.ownerCaller(t)
		}
		opened++
		ctx, cancel := context.WithCancel(t.Context())
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/lists/live?kind="+store.TopicHealth, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		as(req)
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(resp.Body)
			body = string(b)
		}
		return resp.StatusCode, body, cancel
	}
	var end func()
	for i := range streamsInTotal {
		status, body, e := open()
		if status != http.StatusOK {
			t.Fatalf("line %d = %d %s, want it open", i+1, status, body)
		}
		t.Cleanup(e)
		end = e
	}
	status, body, e := open()
	e()
	if status != http.StatusTooManyRequests || !strings.Contains(body, string(wire.CodeHeldLimit)) {
		t.Fatalf("one line more = %d %s, want 429 %s", status, body, wire.CodeHeldLimit)
	}
	end()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		status, body, e := open()
		t.Cleanup(e)
		if status == http.StatusOK {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("after one line ended the next = %d %s, want it open", status, body)
		}
	}
}
