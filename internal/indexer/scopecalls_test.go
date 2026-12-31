package indexer

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/callfail"
)

const scopeCallsKey = "prowlarr-key-0123456789abcdef"

func statusUpstream(t *testing.T, calls *ScopeCalls, status func(n int) int) *upstream {
	t.Helper()
	return statusUpstreamAt(t, calls, time.Now, status)
}

// statusUpstreamAt is statusUpstream on the daemon clock now.
func statusUpstreamAt(t *testing.T, calls *ScopeCalls, now func() time.Time, status func(n int) int) *upstream {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code := status(int(n.Add(1)))
		if code != http.StatusOK {
			w.WriteHeader(code)
			_, _ = io.WriteString(w, "denied "+r.Header.Get("X-Api-Key"))
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = io.WriteString(w, emptyTorznab())
	}))
	t.Cleanup(srv.Close)
	log, _ := capture.New()
	ups := newWiring(srv.Client(), log, now, &Upstreams{Redact: plainRedact, Calls: calls}, callgate.Background).upstreams(&UpstreamConfig{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: scopeCallsKey})
	if len(ups) != 1 {
		t.Fatalf("wired %d upstreams, want 1", len(ups))
	}
	return ups[0]
}

func TestScopeCallsCountARefusedKey(t *testing.T) {
	calls := NewScopeCalls()
	sent := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	u := statusUpstreamAt(t, calls, func() time.Time { return sent }, func(int) int { return http.StatusUnauthorized })
	if _, _, err := u.search(t.Context(), url.Values{"t": {"search"}}); err == nil {
		t.Fatal("search against a 401 succeeded")
	}
	got := calls.Snapshot()[upstreamNyaa]
	if !got.Observed || got.LastClass != ClassCredentials || got.Failures[ClassCredentials] != 1 {
		t.Fatalf("facts = %+v, want an observed credentials failure", got)
	}
	if !got.LastAt.Equal(sent) || got.LastError == "" || strings.Contains(got.LastError, scopeCallsKey) {
		t.Errorf("last at %v, error %q: want the send time %v on the daemon's clock and a redacted error", got.LastAt, got.LastError, sent)
	}
	if want := (callfail.Failure{Sentence: "The server does not accept the key or the sign-in."}); got.Call != want {
		t.Errorf("the call failed with %+v, want %+v", got.Call, want)
	}
	if got.Latency <= 0 {
		t.Errorf("latency %v on a clock that never moves, want the call's measured time", got.Latency)
	}
}

// TestScopeCallsCountA403ApartFromTheKey: a 403, which a proxy's access rule
// answers too, is never counted as a refused key (GateAnswer).
func TestScopeCallsCountA403ApartFromTheKey(t *testing.T) {
	calls := NewScopeCalls()
	u := statusUpstream(t, calls, func(int) int { return http.StatusForbidden })
	if _, _, err := u.search(t.Context(), url.Values{"t": {"search"}}); err == nil {
		t.Fatal("search against a 403 succeeded")
	}
	if got := calls.Snapshot()[upstreamNyaa]; got.LastClass != ClassUnavailable || got.Failures[ClassCredentials] != 0 {
		t.Errorf("facts = %+v, want the 403 counted unavailable and no credentials failure", got)
	}
}

// TestScopeCallsRedactTheRecordedError hands record an error that reflects the
// key and the feed URL's userinfo password: LastError keeps the text without either.
func TestScopeCallsRedactTheRecordedError(t *testing.T) {
	calls := NewScopeCalls()
	u := newUpstream(nil, nil, time.Now, upstreamNyaa, "http://user:userinfo-pass-71d2@prowlarr:9696/1/api", scopeCallsKey, calls)
	u.record(time.Now(), 0, errors.New("denied "+scopeCallsKey+" for userinfo-pass-71d2"), false)
	got := calls.Snapshot()[upstreamNyaa].LastError
	if !strings.HasPrefix(got, "denied ") || strings.Contains(got, scopeCallsKey) || strings.Contains(got, "userinfo-pass-71d2") {
		t.Errorf("LastError = %q, want the error text with the key and the password redacted", got)
	}
}

// TestScopeCallsStampOnTheConsumersClock: the server's and the feed
// writer's Prowlarr calls are stamped by the clock each was built with.
func TestScopeCallsStampOnTheConsumersClock(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = io.WriteString(w, emptyTorznab())
	}))
	t.Cleanup(srv.Close)
	served, harvested := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC), time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		at   time.Time
		wire func(cfg UpstreamConfig, calls *ScopeCalls) *upstream
	}{
		{"the server", served, func(cfg UpstreamConfig, calls *ScopeCalls) *upstream {
			return New(&Config{Now: func() time.Time { return served }, Upstreams: on(cfg, calls)}, nil, srv.Client()).liveUpstreams()[0]
		}},
		{"the feed writer", harvested, func(cfg UpstreamConfig, calls *ScopeCalls) *upstream {
			return NewFeedWriter(&FeedWriterConfig{Now: func() time.Time { return harvested }, Upstreams: on(cfg, calls)}, nil, srv.Client()).liveUpstreams()[0]
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			calls := NewScopeCalls()
			u := c.wire(UpstreamConfig{NyaaTorznabURL: srv.URL}, calls)
			if _, _, err := u.search(t.Context(), url.Values{"t": {"search"}}); err != nil {
				t.Fatalf("search: %v", err)
			}
			if got := calls.Snapshot()[upstreamNyaa].LastAt; !got.Equal(c.at) {
				t.Errorf("the call's send time = %v, want %v", got, c.at)
			}
		})
	}
}

func TestScopeCallsTransientThenGood(t *testing.T) {
	calls := NewScopeCalls()
	failing := true
	u := statusUpstream(t, calls, func(int) int {
		if failing {
			return http.StatusServiceUnavailable
		}
		return http.StatusOK
	})
	if _, _, err := u.search(t.Context(), nil); err == nil {
		t.Fatal("search against a 503 succeeded")
	}
	got := calls.Snapshot()[upstreamNyaa]
	if got.LastClass != ClassUnavailable || got.Failures[ClassUnavailable] != 1 {
		t.Fatalf("after a 503: facts = %+v, want one unavailable failure", got)
	}
	failing = false
	if _, _, err := u.search(t.Context(), nil); err != nil {
		t.Fatalf("search: %v", err)
	}
	got = calls.Snapshot()[upstreamNyaa]
	if got.LastClass != "" || got.LastError != "" || got.Successes != 1 || got.Failures[ClassUnavailable] != 1 {
		t.Errorf("after a good call: facts = %+v, want the last call clean and the failure count kept", got)
	}
}

func TestScopeCallsIgnoresAnAbandonedCall(t *testing.T) {
	calls := NewScopeCalls()
	u := statusUpstream(t, calls, func(int) int { return http.StatusOK })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, _ = u.search(ctx, nil)
	if got, ok := calls.Snapshot()[upstreamNyaa]; ok {
		t.Errorf("a caller-cancelled call was recorded: %+v", got)
	}
}

func TestScopeCallsNilRecordsNothing(t *testing.T) {
	u := statusUpstream(t, nil, func(int) int { return http.StatusOK })
	if _, _, err := u.search(t.Context(), nil); err != nil {
		t.Fatalf("search: %v", err)
	}
	var calls *ScopeCalls
	if s := calls.Snapshot(); len(s) != 0 {
		t.Errorf("nil recorder snapshot = %v", s)
	}
}

func TestScopeCallsReachBothPaths(t *testing.T) {
	calls := NewScopeCalls()
	cfg := UpstreamConfig{NyaaTorznabURL: "http://prowlarr:9696/1/api", ProwlarrAPIKey: "k"}
	ix := New(&Config{Upstreams: on(cfg, calls)}, nil, http.DefaultClient)
	w := NewFeedWriter(&FeedWriterConfig{Upstreams: on(cfg, calls)}, nil, http.DefaultClient)
	if len(ix.liveUpstreams()) != 1 || ix.liveUpstreams()[0].calls != calls {
		t.Error("the request path's upstream does not report to the recorder")
	}
	if len(w.liveUpstreams()) != 1 || w.liveUpstreams()[0].calls != calls || w.harvest.calls != calls {
		t.Error("the harvest's upstream does not report to the recorder")
	}
}

func TestScopeCallsHarvestLatch(t *testing.T) {
	malformed := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		if malformed {
			_, _ = io.WriteString(w, "this is not torznab xml <<<")
			return
		}
		_, _ = io.WriteString(w, emptyTorznab())
	}))
	defer srv.Close()
	feeds := map[string][]journalItem{upstreamNyaa: {
		{Title: "Show A", Key: "nyaa:42", AniListID: 7},
		{Title: "Show B", Key: "nyaa:43", AniListID: 8},
		{Title: "Show C", Key: "nyaa:44", AniListID: 9},
	}}
	info := func(alID int) EntryInfo {
		return EntryInfo{Title: map[int]string{7: "Show A", 8: "Show B", 9: "Show C"}[alID]}
	}
	calls := NewScopeCalls()
	log, _ := capture.New()
	w := NewFeedWriter(&FeedWriterConfig{Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "k"}, calls)}, log, srv.Client())

	w.harvest.harvestTitles(t.Context(), w.liveUpstreams(), feeds, map[string]string{}, info, "")
	got := calls.Snapshot()[upstreamNyaa]
	if got.HarvestLatch != LatchMalformed || got.LastClass != ClassMalformed {
		t.Fatalf("after a malformed run: facts = %+v, want latch %q and class %q", got, LatchMalformed, ClassMalformed)
	}

	malformed = false
	w.harvest.harvestTitles(t.Context(), w.liveUpstreams(), feeds, map[string]string{}, info, "")
	if got := calls.Snapshot()[upstreamNyaa]; got.HarvestLatch != "" {
		t.Errorf("after a clean run: latch = %q, want none", got.HarvestLatch)
	}
}

// TestScopeCallsBindStartsTheLatchAnew: a harvest latch goes with the binding
// it was left on, and a run that ends on a replaced binding leaves none.
func TestScopeCallsBindStartsTheLatchAnew(t *testing.T) {
	calls, saved := NewScopeCalls(), &callgate.Binding{}
	latch := func() string { return calls.Snapshot()[upstreamNyaa].HarvestLatch }
	old := &upstream{name: upstreamNyaa}
	calls.harvested(old, LatchMalformed)
	calls.Bind(upstreamNyaa, saved)
	if got := latch(); got != "" {
		t.Errorf("the latch after Bind = %q, want none", got)
	}
	calls.harvested(old, LatchMalformed)
	if got := latch(); got != "" {
		t.Errorf("the latch after a run on the replaced binding = %q, want none", got)
	}
	calls.harvested(&upstream{name: upstreamNyaa, bind: saved}, LatchRejected)
	if got := latch(); got != LatchRejected {
		t.Errorf("the latch after a run on the saved binding = %q, want %q", got, LatchRejected)
	}
}
