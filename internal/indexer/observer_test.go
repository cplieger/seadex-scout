package indexer

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/httpclient"
)

// scopeObserved records each scope's attempts as an observer per scope
// hears them.
type scopeObserved struct {
	attempts map[string][]int
	outcomes map[string]int
	mu       sync.Mutex
}

func (o *scopeObserved) observer(scope string) httpclient.Observer {
	return httpclient.Observer{
		Attempt: func(a httpclient.Attempt) {
			o.mu.Lock()
			defer o.mu.Unlock()
			o.attempts[scope] = append(o.attempts[scope], a.Status)
		},
		Outcome: func(httpclient.Outcome) {
			o.mu.Lock()
			defer o.mu.Unlock()
			o.outcomes[scope]++
		},
	}
}

func TestUpstreamsObserveTheirOwnCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ab" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = io.WriteString(w, emptyTorznab())
	}))
	t.Cleanup(srv.Close)
	o := &scopeObserved{attempts: map[string][]int{}, outcomes: map[string]int{}}
	ups := newWiring(srv.Client(), nil, time.Now, &Upstreams{Observer: o.observer}, callgate.Background).upstreams(&UpstreamConfig{
		NyaaTorznabURL: srv.URL + "/nyaa", ABTorznabURL: srv.URL + "/ab",
		ProwlarrAPIKey: "k", ABPasskey: "0123456789abcdef0123456789abcdef",
	})
	if len(ups) != 2 {
		t.Fatalf("wired %d upstreams, want 2", len(ups))
	}
	for _, u := range ups {
		_, _, _ = u.search(t.Context(), url.Values{"t": {"search"}})
	}
	// Do reads a try's status only from its error, so an answered search's is 0.
	want := map[string][]int{upstreamNyaa: {0}, upstreamAB: {http.StatusUnauthorized}}
	for scope, statuses := range want {
		if got := o.attempts[scope]; !slices.Equal(got, statuses) {
			t.Errorf("%s attempt statuses = %v, want %v (its own search)", scope, got, statuses)
		}
		if o.outcomes[scope] != 1 {
			t.Errorf("%s outcomes = %d, want 1", scope, o.outcomes[scope])
		}
	}
}
