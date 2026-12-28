package server

import (
	"bytes"
	"context"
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

// serveListeners binds cfg's server on two loopback ports and serves them
// until the test ends, answering the bound product and ops addresses. logs
// holds the server's log unless cfg names its own logger.
func serveListeners(t *testing.T, cfg *Config) (product, ops string, logs *lockedBuffer) {
	t.Helper()
	logs = &lockedBuffer{}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewTextHandler(logs, nil))
	}
	cfg.Addr, cfg.OpsAddr = "127.0.0.1:0", "127.0.0.1:0"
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
	return ls.ProductAddr().String(), ls.OpsAddr().String(), logs
}

// tcpAnswer is one response read whole.
type tcpAnswer struct {
	header http.Header
	body   []byte
	code   int
}

// overTCP sends method path to addr with Host host.
func overTCP(t *testing.T, addr, host, method, path string) tcpAnswer {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, "http://"+addr+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("%s %s on %s: %v", method, path, addr, err)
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

func TestTwoPorts(t *testing.T) {
	product, ops, logs := serveListeners(t, &Config{})
	unmatched := overTCP(t, product, "192.0.2.10:9118", http.MethodGet, "/no-such-page")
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
			a := overTCP(t, product, "192.0.2.10:9118", http.MethodGet, path)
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
	t.Run("the Torznab tree stays on the product port", func(t *testing.T) {
		if a := overTCP(t, product, "192.0.2.10:9118", http.MethodGet, "/nyaa/api?t=caps"); a.header.Get(treeHeader) != "torznab" {
			t.Errorf("GET /nyaa on the product port = %d, did not reach the feed", a.code)
		}
	})
	t.Run("each bind logs its INFO line", func(t *testing.T) {
		l := logs.String()
		for _, want := range []string{"http://" + product + "/", "addr=" + ops} {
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
	_, ops, _ := serveListeners(t, &Config{Hold: store.ReasonFormat, Deps: Deps{Health: marks.Checks()}})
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

// TestOpsHostCheck: the ops listener runs the app tree's live host policy,
// so a name answers only once it is listed or saved as the public URL.
func TestOpsHostCheck(t *testing.T) {
	hosts := NewHosts(HostsConfig{Allowed: []string{"seadex-scout"}})
	_, ops, _ := serveListeners(t, &Config{Hosts: hosts})
	for _, path := range opsPaths {
		t.Run("a listed name answers "+strings.TrimPrefix(path, "/"), func(t *testing.T) {
			if a := overTCP(t, ops, "seadex-scout:8119", http.MethodGet, path); a.code != http.StatusOK {
				t.Errorf("GET %s with Host seadex-scout:8119 = %d %s, want 200", path, a.code, a.body)
			}
		})
		t.Run("an unlisted name is refused on "+strings.TrimPrefix(path, "/"), func(t *testing.T) {
			a := overTCP(t, ops, "rebind.example", http.MethodGet, path)
			env := decodeEnvelope(t, bytes.NewReader(a.body))
			if a.code != http.StatusForbidden || env.Code != wire.CodeHostNotAllowed || env.Message != hostNotAllowedMessage {
				t.Errorf("GET %s with Host rebind.example = %d %s, want 403 host_not_allowed with the remedy", path, a.code, a.body)
			}
			if got := a.header.Get("Cache-Control"); got != "no-store" {
				t.Errorf("GET %s with Host rebind.example Cache-Control = %q, want no-store", path, got)
			}
			checkPolicy(t, "GET "+path+" with Host rebind.example", a.header, wantCSP)
		})
	}
	t.Run("a public URL saved after start is admitted with no restart", func(t *testing.T) {
		if a := overTCP(t, ops, "scout.example.com", http.MethodGet, "/metrics"); a.code != http.StatusForbidden {
			t.Fatalf("GET /metrics before the save = %d, want 403", a.code)
		}
		hosts.SetPublicURL("https://scout.example.com", 1)
		if a := overTCP(t, ops, "scout.example.com", http.MethodGet, "/metrics"); a.code != http.StatusOK {
			t.Errorf("GET /metrics after the save = %d %s, want 200", a.code, a.body)
		}
	})
	t.Run("the hold state names no settings remedy", func(t *testing.T) {
		marks := healthmark.New()
		marks.SetStoreUnavailable(healthmark.ClassFormat)
		marks.Ready()
		_, rops, _ := serveListeners(t, &Config{Hold: store.ReasonFormat, Deps: Deps{Health: marks.Checks()}})
		a := overTCP(t, rops, "seadex-scout:8119", http.MethodGet, "/healthz")
		if env := decodeEnvelope(t, bytes.NewReader(a.body)); a.code != http.StatusForbidden || env.Message != holdHostNotAllowedMessage {
			t.Errorf("GET /healthz in the hold state with Host seadex-scout:8119 = %d %s, want 403 with the hold remedy", a.code, a.body)
		}
	})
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

func TestOpsPortOnTheProductPortRefusesStart(t *testing.T) {
	for _, raw := range []string{":9118", "0.0.0.0:9118", " :9118 "} {
		t.Run(strings.TrimSpace(raw), func(t *testing.T) {
			s, _ := testServer(t, &Config{OpsAddr: raw})
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			_, err := s.Listen(ctx)
			if err == nil {
				t.Fatalf("Listen with OPS_LISTEN_ADDR %q = nil, want the refusal", raw)
			}
			for _, want := range []string{OpsListenVar, productPortName, "another port"} {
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
		ops     bool
	}{{"the product port", productPortName, false}, {"the ops listener", OpsListenVar, true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			held, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = held.Close() })
			cfg := &Config{Addr: held.Addr().String(), OpsAddr: "127.0.0.1:0"}
			if tc.ops {
				cfg.Addr, cfg.OpsAddr = "127.0.0.1:0", held.Addr().String()
			}
			s, _ := testServer(t, cfg)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			start := time.Now()
			ls, err := s.Listen(ctx)
			if err == nil {
				t.Fatalf("Listen over a held port bound %v", ls.ProductAddr())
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
	s, err := New(&Config{
		Log: slog.New(slog.NewTextHandler(&buf, nil)), Torznab: writeUntilCut(cut), TorznabWriteTimeout: 300 * time.Millisecond,
		UI: writeUntilCut(cut),
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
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
