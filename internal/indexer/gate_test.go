package indexer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
)

// scopeGate is a Prowlarr scope's gate over base, its switch GateAnswer,
// with spacing between its background starts, and the binding of key on it.
func scopeGate(t *testing.T, base string, spacing time.Duration, key string) ScopeGate {
	t.Helper()
	return observedGate(t, base, spacing, key, callgate.Observer{})
}

// observedGate is scopeGate with an observer.
func observedGate(t *testing.T, base string, spacing time.Duration, key string, observer callgate.Observer) ScopeGate {
	t.Helper()
	dests, refused := callgate.ParseDestinations([]string{base + "/"})
	if len(refused) != 0 {
		t.Fatalf("ParseDestinations(%q) refused %v", base, refused)
	}
	g, err := callgate.New(callgate.Config{
		Service: "prowlarr", Destinations: dests, Spacing: spacing, Classify: GateAnswer,
		Disables: noDisables{}, Logger: slog.New(slog.DiscardHandler), Observer: observer,
	})
	if err != nil {
		t.Fatal(err)
	}
	return ScopeGate{Gate: g, Binding: g.Bind(t.Context(), masked.NewSecret(key))}
}

// noDisables is a callgate.DisableStore that keeps no record.
type noDisables struct{}

func (noDisables) Disables(context.Context, string) ([]callgate.Record, error) { return nil, nil }

func (noDisables) PutDisable(context.Context, string, callgate.Record) error { return nil }

func (noDisables) DeleteDisable(context.Context, string, string) error { return nil }

func (noDisables) Hash(context.Context, masked.Secret) (string, error) { return "fingerprint", nil }

func (noDisables) Verify(context.Context, string, masked.Secret) (bool, error) { return false, nil }

func TestHeldScopeSendsNothing(t *testing.T) {
	var mu sync.Mutex
	requests := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests[r.URL.Path]++
		mu.Unlock()
		if r.URL.Path == "/1/api" {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = io.WriteString(w, strings.ReplaceAll(sampleFeed, "http://prowlarr:9696", "http://"+r.Host))
	}))
	defer srv.Close()
	nyaa, ab := srv.URL+"/1/api", srv.URL+"/2/api"
	gs := map[string]ScopeGate{
		upstreamNyaa: scopeGate(t, nyaa, 0, "test-key"),
		upstreamAB:   scopeGate(t, ab, 0, "test-key"),
	}
	ix := New(&Config{
		Upstreams: on(UpstreamConfig{NyaaTorznabURL: nyaa, ABTorznabURL: ab, ProwlarrAPIKey: "test-key", Gates: gs}),
	}, slog.New(slog.DiscardHandler), srv.Client())
	params := url.Values{"t": {"search"}, "q": {"Frieren"}}

	if _, _, err := upstreamForScope(ix.liveUpstreams(), upstreamNyaa).search(t.Context(), params); err == nil {
		t.Fatal("search on a 429 = nil error")
	}
	_, _, err := upstreamForScope(ix.liveUpstreams(), upstreamNyaa).search(t.Context(), params)
	if !errors.Is(err, callgate.ErrHeld) {
		t.Errorf("search while the scope is held = %v, want upstream_held", err)
	}
	if _, _, err := upstreamForScope(ix.liveUpstreams(), upstreamAB).search(t.Context(), params); err != nil {
		t.Errorf("search on the other scope = %v, want it sent", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests["/1/api"] != 1 || requests["/2/api"] != 1 {
		t.Errorf("requests = %v, want one at each scope", requests)
	}
}

// TestSearchesArePersonCallsAndTheHarvestIsBackground: an arr's search waits
// on its answer, so it is never spaced, while the harvest's queries are a
// pass's and start the gate's spacing apart.
func TestSearchesArePersonCallsAndTheHarvestIsBackground(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var starts []time.Duration
		rt := roundTrip(func(r *http.Request) (*http.Response, error) {
			starts = append(starts, time.Since(start))
			body := strings.ReplaceAll(sampleFeed, "http://prowlarr:9696", "http://"+r.URL.Host)
			return &http.Response{
				StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/rss+xml"}},
				Body: io.NopCloser(strings.NewReader(body)),
			}, nil
		})
		const nyaa = "http://prowlarr:9696/1/api"
		g := scopeGate(t, nyaa, time.Minute, "test-key")
		up := UpstreamConfig{
			NyaaTorznabURL: nyaa, ProwlarrAPIKey: "test-key",
			Gates: map[string]ScopeGate{upstreamNyaa: g},
		}
		client := &http.Client{Transport: rt}
		params := url.Values{"t": {"search"}, "q": {"Frieren"}}
		for _, tc := range []struct {
			name string
			u    *upstream
			want string
		}{
			{"the server's search", New(&Config{Upstreams: on(up)}, nil, client).liveUpstreams()[0], "[0s 0s]"},
			{"the writer's harvest", NewFeedWriter(&FeedWriterConfig{Upstreams: on(up)}, nil, client).liveUpstreams()[0], "[0s 1m0s]"},
		} {
			time.Sleep(time.Hour)
			start, starts = time.Now(), nil
			for range 2 {
				if _, _, err := tc.u.search(t.Context(), params); err != nil {
					t.Fatalf("%s: %v", tc.name, err)
				}
			}
			if got := fmt.Sprint(starts); got != tc.want {
				t.Errorf("%s: request starts = %s, want %s", tc.name, got, tc.want)
			}
		}
	})
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
