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

	"github.com/cplieger/seadex-scout/internal/healthmark"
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

// serveListeners binds cfg's server on three loopback ports and serves them
// until the test ends, answering their bound addresses. logs holds the
// server's log unless cfg names its own logger.
func serveListeners(t *testing.T, cfg *Config) (product, plain, ops string, logs *lockedBuffer) {
	t.Helper()
	logs = &lockedBuffer{}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewTextHandler(logs, nil))
	}
	cfg.Addr, cfg.PlainAddr, cfg.OpsAddr = "127.0.0.1:0", "127.0.0.1:0", "127.0.0.1:0"
	s, _ := testServer(t, cfg)
	ctx, cancel := context.WithCancel(t.Context())
	ls, err := s.Listen(ctx)
	if err != nil {
		cancel()
		t.Fatalf("Listen: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- ls.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve after cancel = %v, want nil", err)
		}
	})
	if ls.OpsAddr() == nil {
		t.Fatal("Listen bound no ops listener")
	}
	return ls.Addr().String(), ls.PlainAddr().String(), ls.OpsAddr().String(), logs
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
	product, plain, ops, logs := serveListeners(t, &Config{})
	unmatched := overHTTPS(t, product, "192.0.2.10:9119", http.MethodGet, "/no-such-page")
	for _, path := range opsPaths {
		name := strings.TrimPrefix(path, "/")
		for _, host := range []string{"127.0.0.1:8119", "localhost:8119", "192.0.2.10:8119", "[2001:db8::1]:8119"} {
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
			a := overHTTPS(t, product, "192.0.2.10:9119", http.MethodGet, path)
			if a.code != unmatched.code || a.header.Get("Content-Type") != unmatched.header.Get("Content-Type") || a.header.Get(treeHeader) != "" {
				t.Errorf("GET %s on the product port = %d %s %q, want the unmatched answer %d %s",
					path, a.code, a.header.Get("Content-Type"), a.body, unmatched.code, unmatched.header.Get("Content-Type"))
			}
		})
	}
	for _, path := range []string{"/", "/openapi.json", "/api/openapi.json", "/api/reference", "/nyaa/api?t=caps", "/healthz/x", "/library"} {
		t.Run("another ops path answers 404"+strings.ReplaceAll(path, "/", "_"), func(t *testing.T) {
			a := overTCP(t, ops, "127.0.0.1:8119", http.MethodGet, path)
			if env := decodeEnvelope(t, bytes.NewReader(a.body)); a.code != http.StatusNotFound || env.Code != wire.CodeNotFound {
				t.Errorf("GET %s on the ops listener = %d %s, want 404 not_found", path, a.code, a.body)
			}
			if got := a.header.Get("Cache-Control"); got != "no-store" {
				t.Errorf("GET %s on the ops listener Cache-Control = %q, want no-store", path, got)
			}
			checkPolicy(t, "GET "+path+" on the ops listener", a.header, wantCSP)
		})
	}
	t.Run("an ops path refuses POST", func(t *testing.T) {
		a := overTCP(t, ops, "127.0.0.1:8119", http.MethodPost, "/healthz")
		if a.code != http.StatusMethodNotAllowed {
			t.Errorf("POST /healthz on the ops listener = %d, want 405", a.code)
		}
		if got := a.header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("POST /healthz Cache-Control = %q, want no-store", got)
		}
		checkPolicy(t, "POST /healthz on the ops listener", a.header, wantCSP)
	})
	t.Run("the plain port serves the feed, and leads the rest to HTTPS", func(t *testing.T) {
		_, port, err := net.SplitHostPort(product)
		if err != nil {
			t.Fatal(err)
		}
		if a := overTCP(t, plain, "127.0.0.1:9118", http.MethodGet, "/nyaa/api?t=caps"); a.header.Get(treeHeader) != "torznab" {
			t.Errorf("GET /nyaa on the plain port = %d %s, did not reach the feed", a.code, a.body)
		}
		for _, path := range []string{"/", "/api/library", "/healthz"} {
			if a := overTCP(t, plain, "127.0.0.1:9118", http.MethodGet, path); a.code != http.StatusPermanentRedirect || a.header.Get("Location") != "https://127.0.0.1:"+port+path {
				t.Errorf("GET %s on the plain port = %d to %q, want 308 to HTTPS", path, a.code, a.header.Get("Location"))
			}
		}
		if a := overHTTPS(t, product, "127.0.0.1:9119", http.MethodGet, "/nyaa/api?t=caps"); a.header.Get(treeHeader) != "torznab" {
			t.Errorf("GET /nyaa over HTTPS = %d %s, did not reach the feed", a.code, a.body)
		}
	})
	t.Run("each bind logs its INFO line", func(t *testing.T) {
		l := logs.String()
		for _, want := range []string{"https://" + product + "/", "addr=" + plain, "addr=" + ops} {
			if !strings.Contains(l, "level=INFO") || !strings.Contains(l, want) {
				t.Errorf("no INFO line naming %s:\n%s", want, l)
			}
		}
	})
}

// TestOpsListenerInTheHoldState: with the store unable to open the ops
// listener still answers, and /healthz names the class.
func TestOpsListenerInTheHoldState(t *testing.T) {
	marks := healthmark.New()
	marks.SetStoreUnavailable(healthmark.ClassFormat)
	marks.Ready()
	_, _, ops, _ := serveListeners(t, &Config{Hold: store.ReasonFormat, Deps: Deps{Health: marks.Checks()}})
	for _, host := range []string{"127.0.0.1:8119", "192.0.2.10:8119"} {
		t.Run("healthz for "+host, func(t *testing.T) {
			a := overTCP(t, ops, host, http.MethodGet, "/healthz")
			if a.code != http.StatusServiceUnavailable || !strings.Contains(string(a.body), "the store cannot be opened (store_format)") {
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

// TestOpsHostCheck: the ops listener answers to the names of ALLOWED_HOSTS,
// and refuses any other one.
func TestOpsHostCheck(t *testing.T) {
	_, _, ops, _ := serveListeners(t, &Config{Hosts: []string{"seadex-scout"}})
	for _, path := range opsPaths {
		t.Run("a listed name answers "+strings.TrimPrefix(path, "/"), func(t *testing.T) {
			if a := overTCP(t, ops, "seadex-scout:8119", http.MethodGet, path); a.code != http.StatusOK {
				t.Errorf("GET %s with Host seadex-scout:8119 = %d %s, want 200", path, a.code, a.body)
			}
		})
		t.Run("an unlisted name is refused on "+strings.TrimPrefix(path, "/"), func(t *testing.T) {
			a := overTCP(t, ops, "rebind.example", http.MethodGet, path)
			env := decodeEnvelope(t, bytes.NewReader(a.body))
			if a.code != http.StatusForbidden || env.Code != wire.CodeHostNotAllowed || !strings.Contains(env.Remediation, wire.AllowedHostsVar) {
				t.Errorf("GET %s with Host rebind.example = %d %s, want 403 host_not_allowed with the remedy", path, a.code, a.body)
			}
			if got := a.header.Get("Cache-Control"); got != "no-store" {
				t.Errorf("GET %s with Host rebind.example Cache-Control = %q, want no-store", path, got)
			}
			checkPolicy(t, "GET "+path+" with Host rebind.example", a.header, wantCSP)
		})
	}
}

func TestOpsAddr(t *testing.T) {
	for _, tc := range []struct{ name, raw, want string }{
		{"unset", "", ":8119"},
		{"blank", " \t", ":8119"},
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

// TestTwoSettingsForOnePortRefuseTheStart: each pair of the three ports that
// would bind one socket is refused, naming both variables.
func TestTwoSettingsForOnePortRefuseTheStart(t *testing.T) {
	for name, tc := range map[string]struct {
		cfg  Config
		want []string
	}{
		"ops on the HTTPS port":   {Config{OpsAddr: " :9119 "}, []string{OpsListenVar, ListenVar}},
		"ops on the plain port":   {Config{OpsAddr: "0.0.0.0:9118"}, []string{OpsListenVar, PlainListenVar}},
		"plain on the HTTPS port": {Config{PlainAddr: ":9119"}, []string{PlainListenVar, ListenVar}},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := testServer(t, &tc.cfg)
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			_, err := s.Listen(ctx)
			if err == nil {
				t.Fatal("Listen = nil, want the refusal")
			}
			for _, want := range append(tc.want, "another port") {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Listen = %v, want it to name %q", err, want)
				}
			}
		})
	}
}

// TestHeldPortEndsTheStart: a port another listener holds fails Listen
// after the bind rule's retry window, naming the setting; go/httpserver
// keeps the address out of the error.
func TestHeldPortEndsTheStart(t *testing.T) {
	for _, tc := range []struct {
		name    string
		setting string
	}{{"the HTTPS port", ListenVar}, {"the plain port", PlainListenVar}, {"the ops listener", OpsListenVar}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			held, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = held.Close() })
			cfg := &Config{Addr: "127.0.0.1:0", PlainAddr: "127.0.0.1:0", OpsAddr: "127.0.0.1:0"}
			*map[string]*string{ListenVar: &cfg.Addr, PlainListenVar: &cfg.PlainAddr, OpsListenVar: &cfg.OpsAddr}[tc.setting] = held.Addr().String()
			s, _ := testServer(t, cfg)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			start := time.Now()
			ls, err := s.Listen(ctx)
			if err == nil {
				t.Fatalf("Listen over a held port bound %v", ls.Addr())
			}
			if took := time.Since(start); took > 10*time.Second {
				t.Errorf("Listen failed after %v, want the 5 s retry window", took)
			}
			for _, want := range []string{tc.setting, "port already in use"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Listen = %v, want it to name %q", err, want)
				}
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
