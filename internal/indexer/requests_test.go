package indexer

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/telemetry"
)

// sinkRecorder is a RequestSink that keeps what it is handed.
type sinkRecorder struct {
	got []telemetry.Request
	mu  sync.Mutex
}

func (s *sinkRecorder) Record(r *telemetry.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, *r)
}

func (s *sinkRecorder) records() []telemetry.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]telemetry.Request(nil), s.got...)
}

// panickingTransport panics on every request, as a handler bug would.
type panickingTransport struct{}

func (panickingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	panic("upstream transport panicked")
}

// one serves target through ix's handler tree and returns the one record it
// handed sink.
func one(t *testing.T, ix *Indexer, sink *sinkRecorder, target string) telemetry.Request {
	t.Helper()
	before := len(sink.records())
	ix.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
	got := sink.records()[before:]
	if len(got) != 1 {
		t.Fatalf("GET %s handed %d records to the sink, want 1: %+v", target, len(got), got)
	}
	return got[0]
}

func TestRequestRecords(t *testing.T) {
	env := telemetry.Key{Env: true}
	// httptest.NewRequest's peer.
	const client = "192.0.2.1"
	type want struct {
		scope    string
		function telemetry.Function
		class    telemetry.Class
		key      telemetry.Key
		outcome  telemetry.Outcome
		reason   string
	}
	check := func(t *testing.T, got *telemetry.Request, w want) {
		t.Helper()
		if got.Scope != w.scope || got.Function != w.function || got.Class != w.class || got.Key != w.key ||
			got.Outcome != w.outcome || got.Reason != w.reason {
			t.Errorf("record = scope %q, function %q, class %q, key %+v, outcome %q, reason %q; want %+v",
				got.Scope, got.Function, got.Class, got.Key, got.Outcome, got.Reason, w)
		}
		if got.Client != client {
			t.Errorf("client = %q, want %q", got.Client, client)
		}
		if got.At.IsZero() || got.Duration < 0 {
			t.Errorf("at %v, duration %v: want the request's start and a duration", got.At, got.Duration)
		}
	}
	served := func(t *testing.T, cfg *Config) (*Indexer, *sinkRecorder) {
		t.Helper()
		sink := &sinkRecorder{}
		cfg.Requests = sink
		return freshNyaaIndexer(t, cfg, nil), sink
	}

	t.Run("caps", func(t *testing.T) {
		ix, sink := served(t, &Config{})
		got := one(t, ix, sink, "/nyaa?t=caps&apikey=k")
		check(t, &got, want{"nyaa", telemetry.FunctionCaps, telemetry.ClassNone, env, telemetry.OutcomeAnswered, ""})
	})
	t.Run("an answered tv rss read", func(t *testing.T) {
		ix, sink := served(t, &Config{})
		got := one(t, ix, sink, "/nyaa?t=tvsearch&cat=5000,5070&apikey=k")
		check(t, &got, want{"nyaa", telemetry.FunctionRSS, telemetry.ClassTV, env, telemetry.OutcomeAnswered, ""})
	})
	t.Run("an answered movies rss read", func(t *testing.T) {
		ix, sink := served(t, &Config{})
		got := one(t, ix, sink, "/nyaa?t=search&cat=2000&apikey=k")
		check(t, &got, want{"nyaa", telemetry.FunctionRSS, telemetry.ClassMovies, env, telemetry.OutcomeAnswered, ""})
	})
	t.Run("an answered search with its terms", func(t *testing.T) {
		ix, sink := served(t, &Config{})
		got := one(t, ix, sink, "/nyaa?t=tvsearch&q=Frieren&season=1&ep=2&cat=5070&apikey=k")
		check(t, &got, want{"nyaa", telemetry.FunctionSearch, telemetry.ClassTV, env, telemetry.OutcomeAnswered, ""})
		if got.Query != "Frieren" || got.Season != "1" || got.Episode != "2" {
			t.Errorf("terms = q %q, season %q, ep %q; want Frieren, 1, 2", got.Query, got.Season, got.Episode)
		}
	})
	t.Run("a long query term is capped", func(t *testing.T) {
		ix, sink := served(t, &Config{})
		got := one(t, ix, sink, "/nyaa?t=search&q="+strings.Repeat("a", 1000)+"&apikey=k")
		// The log params' cap: the term's first 256 bytes, then textsafe's "..." mark.
		if want := strings.Repeat("a", 256) + "..."; got.Query != want {
			t.Errorf("query term = %d bytes, want the term's first 256 and the mark (%d)", len(got.Query), len(want))
		}
	})
	t.Run("a bad apikey", func(t *testing.T) {
		ix, sink := served(t, &Config{})
		got := one(t, ix, sink, "/nyaa?t=search&cat=5070&apikey=wrong")
		check(t, &got, want{"", telemetry.FunctionRSS, telemetry.ClassTV, telemetry.Key{}, telemetry.OutcomeRejected, telemetry.ReasonBadKey})
	})
	t.Run("no tracker scope", func(t *testing.T) {
		ix, sink := served(t, &Config{})
		got := one(t, ix, sink, "/?t=caps&apikey=k")
		check(t, &got, want{"", telemetry.FunctionCaps, telemetry.ClassNone, env, telemetry.OutcomeRejected, telemetry.ReasonNoScope})
	})
	t.Run("the AnimeBytes passkey missing", func(t *testing.T) {
		ix, sink := served(t, &Config{Live: live(UpstreamConfig{ABTorznabURL: "http://prowlarr/2/api"})})
		got := one(t, ix, sink, "/ab?t=search&cat=5070&apikey=k")
		check(t, &got, want{"ab", telemetry.FunctionRSS, telemetry.ClassTV, env, telemetry.OutcomeRejected, telemetry.ReasonABPasskey})
	})
	t.Run("no feed key", func(t *testing.T) {
		sink := &sinkRecorder{}
		ix := New(&Config{Requests: sink, Feed: servedEmpty(), Live: live(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}, nil, nil)
		got := one(t, ix, sink, "/nyaa?t=search&cat=5070&apikey=k")
		check(t, &got, want{"", telemetry.FunctionRSS, telemetry.ClassTV, telemetry.Key{}, telemetry.OutcomeRejected, telemetry.ReasonFeedKeyNotSet})
	})
	t.Run("a snapshot fault", func(t *testing.T) {
		sink := &sinkRecorder{}
		ix := New(&Config{Keys: envKey("k"), Requests: sink, Feed: &Feed{}, Live: live(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}, nil, nil)
		got := one(t, ix, sink, "/nyaa?t=search&cat=5070&apikey=k")
		check(t, &got, want{"nyaa", telemetry.FunctionRSS, telemetry.ClassTV, env, telemetry.OutcomeFault, telemetry.ReasonSnapshotUnavailable})
	})
	t.Run("a panic", func(t *testing.T) {
		sink := &sinkRecorder{}
		cfg := &Config{Keys: envKey("k"), Requests: sink, Feed: servedEmpty(), Live: live(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}
		ix := New(cfg, slog.New(slog.DiscardHandler), &http.Client{Transport: panickingTransport{}})
		got := one(t, ix, sink, "/nyaa?t=search&q=Frieren&apikey=k")
		check(t, &got, want{"nyaa", telemetry.FunctionSearch, telemetry.ClassNone, env, telemetry.OutcomeFault, telemetry.ReasonPanic})
	})
	t.Run("no sink records nothing and serves", func(t *testing.T) {
		ix := freshNyaaIndexer(t, &Config{}, nil)
		rec := httptest.NewRecorder()
		ix.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nyaa?t=caps&apikey=k", nil))
		if rec.Code != http.StatusOK {
			t.Errorf("caps without a sink = %d, want 200", rec.Code)
		}
	})
}

func TestRequestRecordCounts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	now := time.Now().UTC()
	writeSnapshotFile(t, path, &snapshot{
		Owners: owns(), Published: map[string]bool{},
		NyaaFeed: []journalItem{
			{Title: "Show - S01 (1080p) [G]", GUID: "https://nyaa.si/view/42", Key: "nyaa:42", FirstSeen: now.Add(-time.Hour)},
			{Title: "Show - S02 (1080p) [G]", GUID: "https://nyaa.si/view/43", Key: "nyaa:43", FirstSeen: now.Add(-time.Hour)},
		},
	})
	sink := &sinkRecorder{}
	ix := warmedIndexer(&Config{Keys: envKey("k"), Requests: sink, Feed: storeAt(t, path).feed, Live: live(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}, nil, nil)
	got := one(t, ix, sink, "/nyaa?t=search&apikey=k")
	if got.Returned != 2 || got.Truncated {
		t.Errorf("returned %d, truncated %t; want the two journaled items, not truncated", got.Returned, got.Truncated)
	}
}

func TestRequestRecordTruncated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	title := strings.Repeat("&", maxPersistedFieldBytes)
	feed := make([]journalItem, 500)
	now := time.Now().UTC()
	for i := range feed {
		id := strconv.Itoa(i + 1)
		feed[i] = journalItem{Title: title, GUID: "https://nyaa.si/view/" + id, PubDate: now, Key: "nyaa:" + id, FirstSeen: now}
	}
	writeSnapshotFile(t, path, &snapshot{Owners: owns(), Published: map[string]bool{}, NyaaFeed: feed})
	sink := &sinkRecorder{}
	ix := warmedIndexer(&Config{Keys: envKey("k"), Requests: sink, Feed: storeAt(t, path).feed, Live: live(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}, nil, nil)
	got := one(t, ix, sink, "/nyaa?t=search&apikey=k&limit=1000")
	if !got.Truncated || got.Returned <= 0 || got.Returned >= 500 {
		t.Errorf("truncated %t, returned %d; want a truncated feed of 0 < n < 500 items", got.Truncated, got.Returned)
	}
}

func TestRequestRecordDuration(t *testing.T) {
	const slow = 20 * time.Millisecond
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(slow)
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = io.WriteString(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>x</title></channel></rss>`)
	}))
	t.Cleanup(srv.Close)
	sink := &sinkRecorder{}
	ix := freshNyaaIndexer(t, &Config{Requests: sink, Live: live(UpstreamConfig{NyaaTorznabURL: srv.URL})}, nil)
	got := one(t, ix, sink, "/nyaa?t=search&q=Frieren&apikey=k")
	if got.Duration < slow {
		t.Errorf("duration = %v, want at least the upstream's %v", got.Duration, slow)
	}
}

// TestRequestLineAtDebug pins the request line's level: the record is the
// request's store, so its line is a debug trace.
func TestRequestLineAtDebug(t *testing.T) {
	for name, query := range map[string]string{"caps": "t=caps", "rss": "cat=5070", "search": "t=tvsearch&q=Frieren"} {
		t.Run(name, func(t *testing.T) {
			log, rec := capture.New()
			ix := freshNyaaIndexer(t, &Config{}, log)
			if _, code := serveRaw(ix, "/nyaa", query); code != http.StatusOK {
				t.Fatalf("GET /nyaa?%s = %d, want 200", query, code)
			}
			var debug, other int
			for _, r := range rec.Records() {
				if r.Message != "indexer request" {
					continue
				}
				if r.Level == slog.LevelDebug {
					debug++
				} else {
					other++
				}
			}
			if debug != 1 || other != 0 {
				t.Errorf("indexer request lines: %d at DEBUG, %d at another level; want one at DEBUG", debug, other)
			}
		})
	}
}
