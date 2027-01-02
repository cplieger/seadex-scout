package main

import (
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// freeAddrs answers three loopback addresses that differ and that no
// listener holds when it returns: all listeners stay open until all ports
// are chosen, so the kernel cannot hand one port out twice.
func freeAddrs(t *testing.T) (product, plain, ops string) {
	t.Helper()
	var addrs [3]string
	for i := range addrs {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ln.Close() }()
		addrs[i] = ln.Addr().String()
	}
	return addrs[0], addrs[1], addrs[2]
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
			if rerr == nil && resp.StatusCode != http.StatusOK {
				return resp.StatusCode, string(b)
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never answered other than 200 within 5 s: %v", url, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// loopback are addresses that no other listener has.
var loopback = listenEnv{addr: "127.0.0.1:0", plain: "127.0.0.1:0", ops: "127.0.0.1:0"}

// listen opens ports for cfg's server, which hang on re. Nobody has an account in it.
func listen(t *testing.T, cfg *server.Config) (srv *server.Server, re *reach, at httpserver.PortAddrs) {
	t.Helper()
	d := storeDeps(t, t.TempDir(), nil)
	d.listen = loopback
	c, err := openCopies(&d)
	if err != nil {
		t.Fatal(err)
	}
	st, err := c.files.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	people, err := st.People()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Keys = sealed.NewEphemeral()
	re = openReach(t.Context(), &d, &reachInputs{db: people, key: &keyFile{sealer: cfg.Keys}})
	t.Cleanup(func() { _ = re.close() })
	cfg.People = re.people
	cfg.Sections, cfg.File, cfg.Backups, cfg.Deps.Settings = settings.New(cfg.Keys), st.File, c.calls, &composed{}
	if srv, err = server.New(cfg); err == nil {
		err = re.openPorts(t.Context(), &d, srv)
	}
	if err != nil {
		t.Fatal(err)
	}
	return srv, re, re.ports.Load().Addrs()
}

// noEnd is for ports that do not fail.
func noEnd(t *testing.T) func(error) {
	return func(err error) { t.Errorf("a port failed: %v", err) }
}

// TestServePorts runs the ports the daemon opens: they serve until stop, and stop returns once they
// drained, or once a request that outlasts the time was cut off and has ended. Serial: capture
// swaps slog.Default.
func TestServePorts(t *testing.T) {
	t.Run("serves until stop and stops clean", func(t *testing.T) {
		rec := capture.Default(t)
		srv, re, at := listen(t, &server.Config{})
		product, ops := at.HTTPS, at.Ops
		stop := servePorts(t.Context(), srv, re, noEnd(t))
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
		for _, addr := range []string{product, at.Plain, ops} {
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
		cfg := &server.Config{Torznab: feed, Deps: server.Deps{Health: marks.Checks()}}
		srv, re, at := listen(t, cfg)
		ops := at.Ops
		stop := servePorts(ctx, srv, re, noEnd(t))
		resp := waitServing(t, "http://"+ops+"/healthz")
		_ = resp.Body.Close()
		go func() {
			if resp, err := http.Get("http://" + at.Plain + "/nyaa/api?t=caps"); err == nil {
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
		if d := <-took; d < 4*time.Second || d > 9*time.Second {
			t.Errorf("stop took %v, want the 5 s that a request has and not much more", d)
		}
		if !ended.Load() {
			t.Error("stop returned while the request still ran")
		}
		if n := rec.CountLevel(slog.LevelWarn, "lifecycle.part.cut"); n != 1 {
			t.Errorf("drain WARN lines = %d, want 1: %v", n, rec.Messages())
		}
	})
}

// TestAPortThatFailsEndsTheApp: nobody reaches an app without its ports. Serial: capture swaps
// slog.Default.
func TestAPortThatFailsEndsTheApp(t *testing.T) {
	rec := capture.Default(t)
	srv, re, _ := listen(t, &server.Config{})
	if err := re.ports.Load().Close(); err != nil {
		t.Fatal(err)
	}
	ends := make(chan error, 1)
	stop := servePorts(t.Context(), srv, re, func(err error) { ends <- err })
	cause := <-ends
	stop()
	ctx, end := context.WithCancelCause(t.Context())
	end(cause)
	if portFailure(ctx) == nil || portFailure(t.Context()) != nil {
		t.Fatalf("the app ends for %v, want the ports", cause)
	}
	logFailure(cause, "/data")
	if stage, _ := rec.AttrValueExact("app.run.failed", "stage"); rec.CountLevel(slog.LevelError, "app.run.failed") != 1 || stage != "ports" {
		t.Errorf("the log says %v, want one app.run.failed at ERROR with the stage ports", rec.Messages())
	}
}

// TestReadListenEnv reads the variables of the ports' addresses, and nothing is set by one that
// the settings have taken over.
func TestReadListenEnv(t *testing.T) {
	t.Setenv(server.ListenVar, "127.0.0.1:9201")
	t.Setenv(server.PlainListenVar, "127.0.0.1:9202")
	t.Setenv(server.OpsListenVar, "127.0.0.1:9200")
	if got, want := readListenEnv(), (listenEnv{addr: "127.0.0.1:9201", plain: "127.0.0.1:9202", ops: "127.0.0.1:9200"}); got != want {
		t.Errorf("readListenEnv = %+v, want %+v", got, want)
	}
}
