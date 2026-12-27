package telemetry_test

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/httpclient"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/telemetry"
)

// clock is a settable time for a folder's buckets.
type clock struct {
	at time.Time
	mu sync.Mutex
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *clock) set(at time.Time) {
	c.mu.Lock()
	c.at = at
	c.mu.Unlock()
}

func (f *fixture) buckets(t *testing.T) []telemetry.CallBucket {
	t.Helper()
	var out []telemetry.CallBucket
	err := f.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		out, err = f.t.CallBuckets(r)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// only is the one stored bucket.
func only(t *testing.T, got []telemetry.CallBucket) telemetry.CallBucket {
	t.Helper()
	if len(got) != 1 {
		t.Fatalf("buckets = %+v, want one", got)
	}
	return got[0]
}

func flush(t *testing.T, folder *telemetry.Folder) {
	t.Helper()
	if err := folder.Flush(t.Context()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
}

// statuses answers each request with the next status of seq, then 200.
func statuses(seq ...int) *httptest.Server {
	var n atomic.Int64
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		i := int(n.Add(1)) - 1
		if i < len(seq) {
			w.WriteHeader(seq[i])
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
}

func failures(class telemetry.Failure) map[telemetry.Failure]int64 {
	if class == "" {
		return map[telemetry.Failure]int64{}
	}
	return map[telemetry.Failure]int64{class: 1}
}

func TestCallsFoldEachGetBytesCall(t *testing.T) {
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 64)))
	}))
	t.Cleanup(big.Close)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	for _, c := range []struct {
		name     string
		url      func(t *testing.T) string
		opts     []httpclient.GetOption
		failure  telemetry.Failure
		attempts int64
		waits    int64
	}{
		{name: "a 200", url: serve(), attempts: 1},
		{
			name: "a 503 then a 200", url: serve(http.StatusServiceUnavailable), attempts: 2,
			opts: []httpclient.GetOption{httpclient.WithMaxAttempts(2)},
		},
		{
			name: "a 429 waited out then a 200", url: serve(http.StatusTooManyRequests), attempts: 2, waits: 1,
			opts: []httpclient.GetOption{httpclient.WithMaxAttempts(2)},
		},
		{name: "a 401", url: serve(http.StatusUnauthorized), attempts: 1, failure: telemetry.FailureAuth},
		{name: "a 403", url: serve(http.StatusForbidden), attempts: 1, failure: telemetry.FailureAuth},
		{name: "a 429 not retried", url: serve(http.StatusTooManyRequests), attempts: 1, failure: telemetry.FailureRateLimit},
		{name: "a 404", url: serve(http.StatusNotFound), attempts: 1, failure: telemetry.FailurePermanent},
		{name: "a 500 on the last try", url: serve(http.StatusInternalServerError), attempts: 1, failure: telemetry.FailureTransient},
		{
			name: "a body over its cap", url: func(*testing.T) string { return big.URL }, attempts: 1, failure: telemetry.FailureTooLarge,
			opts: []httpclient.GetOption{httpclient.WithMaxBodyBytes(16)},
		},
		{name: "a refused connection", url: func(*testing.T) string { return closed.URL }, attempts: 1, failure: telemetry.FailureTransient},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := openTelemetry(t)
			folder := telemetry.NewFolder(f.st, f.t, func() time.Time { return t0 })
			opts := append([]httpclient.GetOption{
				httpclient.WithMaxAttempts(1), httpclient.WithBaseDelay(time.Millisecond),
				httpclient.WithObserver(folder.Calls("seadex")),
			}, c.opts...)
			_, _ = httpclient.GetBytes(t.Context(), http.DefaultClient, c.url(t), opts...)
			flush(t, folder)

			got := only(t, f.buckets(t))
			if got.Upstream != "seadex" || !got.Hour.Equal(t0) {
				t.Errorf("bucket is %s at %v, want seadex at %v", got.Upstream, got.Hour, t0)
			}
			if got.Calls != 1 || got.Attempts != c.attempts || got.Retries != c.attempts-1 || got.Waits != c.waits {
				t.Errorf("calls %d attempts %d retries %d waits %d, want 1, %d, %d, %d",
					got.Calls, got.Attempts, got.Retries, got.Waits, c.attempts, c.attempts-1, c.waits)
			}
			if want := failures(c.failure); !maps.Equal(got.Failures, want) {
				t.Errorf("failures = %v, want %v", got.Failures, want)
			}
		})
	}
}

// serve returns the URL of a server answering seq then 200.
func serve(seq ...int) func(t *testing.T) string {
	return func(t *testing.T) string {
		srv := statuses(seq...)
		t.Cleanup(srv.Close)
		return srv.URL
	}
}

func TestCallsFoldADoCall(t *testing.T) {
	srv := statuses(http.StatusUnauthorized)
	t.Cleanup(srv.Close)
	f := openTelemetry(t)
	folder := telemetry.NewFolder(f.st, f.t, func() time.Time { return t0 })
	_, err := httpclient.Do(t.Context(), func(ctx context.Context) (int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, http.NoBody)
		if err != nil {
			return 0, err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, err
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode, fmtWrap(httpclient.CheckStatus(resp))
	}, httpclient.WithMaxAttempts(3), httpclient.WithObserver(folder.Calls("anilist")))
	if err == nil {
		t.Fatal("Do answered no error for a 401")
	}
	flush(t, folder)
	got := only(t, f.buckets(t))
	if got.Calls != 1 || got.Attempts != 1 {
		t.Errorf("calls %d attempts %d, want 1 and 1 (a 401 is not retried)", got.Calls, got.Attempts)
	}
	if want := failures(telemetry.FailureAuth); !maps.Equal(got.Failures, want) {
		t.Errorf("failures = %v, want %v", got.Failures, want)
	}
}

// fmtWrap wraps a status error as a client's own error would.
func fmtWrap(err error) error {
	if err == nil {
		return nil
	}
	return errors.Join(errors.New("anilist: query"), err)
}

func TestCallsCancelledByTheCallerAreNoFailure(t *testing.T) {
	f := openTelemetry(t)
	folder := telemetry.NewFolder(f.st, f.t, func() time.Time { return t0 })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	srv := statuses()
	t.Cleanup(srv.Close)
	_, _ = httpclient.GetBytes(ctx, http.DefaultClient, srv.URL, httpclient.WithObserver(folder.Calls("mapping")))
	flush(t, folder)
	got := only(t, f.buckets(t))
	if got.Calls != 1 || len(got.Failures) != 0 {
		t.Errorf("calls %d failures %v, want one call and no failure", got.Calls, got.Failures)
	}
}

func TestCallsLatencyBuckets(t *testing.T) {
	f := openTelemetry(t)
	folder := telemetry.NewFolder(f.st, f.t, func() time.Time { return t0 })
	obs := folder.Calls("prowlarr:nyaa")
	for _, d := range []time.Duration{
		0, 100 * time.Millisecond, // 100 ms
		100*time.Millisecond + time.Nanosecond, 300 * time.Millisecond, // 300 ms
		time.Second,                                 // 1 s
		2 * time.Second,                             // 3 s
		10 * time.Second,                            // 10 s
		30 * time.Second,                            // 30 s
		30*time.Second + time.Nanosecond, time.Hour, // more
	} {
		obs.Attempt(httpclient.Attempt{Duration: d, Number: 1})
	}
	flush(t, folder)
	got := only(t, f.buckets(t))
	if want := [telemetry.Buckets]int64{2, 2, 1, 1, 1, 1, 2}; got.Latency != want {
		t.Errorf("latency = %v, want %v (bounds 100 ms, 300 ms, 1 s, 3 s, 10 s, 30 s, more)", got.Latency, want)
	}
	if got.Attempts != 10 {
		t.Errorf("attempts = %d, want 10", got.Attempts)
	}
}

func TestCallsBucketPerUpstreamAndHour(t *testing.T) {
	f := openTelemetry(t)
	clk := &clock{at: t0.Add(59 * time.Minute)}
	folder := telemetry.NewFolder(f.st, f.t, clk.now)
	call := func(upstream string) {
		folder.Calls(upstream).Outcome(httpclient.Outcome{Attempts: 1})
	}
	call("seadex")
	call("seadex")
	call("anilist")
	clk.set(t0.Add(time.Hour))
	call("seadex")
	flush(t, folder)
	call("seadex")
	flush(t, folder)

	type row struct {
		upstream string
		hour     time.Time
		calls    int64
	}
	var got []row
	for _, b := range f.buckets(t) {
		got = append(got, row{b.Upstream, b.Hour, b.Calls})
	}
	want := []row{{"anilist", t0, 1}, {"seadex", t0, 2}, {"seadex", t0.Add(time.Hour), 2}}
	if !slices.EqualFunc(got, want, func(a, b row) bool {
		return a.upstream == b.upstream && a.hour.Equal(b.hour) && a.calls == b.calls
	}) {
		t.Errorf("buckets = %+v, want %+v (a second flush adds to the stored hour)", got, want)
	}
}

// A flush whose write did not run (its context ended while it waited for
// the writer) keeps its calls for the shutdown's flush.
func TestCallsKeptWhenAFlushFails(t *testing.T) {
	f := openTelemetry(t)
	folder := telemetry.NewFolder(f.st, f.t, func() time.Time { return t0 })
	obs := folder.Calls("seadex")
	obs.Outcome(httpclient.Outcome{Attempts: 1})
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if err := folder.Flush(ended); !errors.Is(err, context.Canceled) {
		t.Fatalf("Flush with an ended context = %v, want context.Canceled", err)
	}
	if got := f.buckets(t); len(got) != 0 {
		t.Fatalf("buckets after a failed flush = %+v, want none", got)
	}
	obs.Outcome(httpclient.Outcome{Attempts: 1})
	flush(t, folder)
	if got := only(t, f.buckets(t)); got.Calls != 2 {
		t.Errorf("calls after the next flush = %d, want 2 (the failed flush's call and the later one)", got.Calls)
	}
	flush(t, folder)
	if got := only(t, f.buckets(t)); got.Calls != 2 {
		t.Errorf("calls after a flush with nothing new = %d, want 2", got.Calls)
	}
}

func TestTransportCountsEachRoundTrip(t *testing.T) {
	var served atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served.Add(1)
		switch r.URL.Path {
		case "/moved":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/401":
			w.WriteHeader(http.StatusUnauthorized)
		case "/429":
			w.WriteHeader(http.StatusTooManyRequests)
		case "/500":
			w.WriteHeader(http.StatusInternalServerError)
		case "/501":
			w.WriteHeader(http.StatusNotImplemented)
		case "/404":
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	for _, c := range []struct {
		name    string
		url     string
		failure telemetry.Failure
		calls   int64
	}{
		{name: "a 200", url: srv.URL + "/ok", calls: 1},
		{name: "a redirect followed to a 200", url: srv.URL + "/moved", calls: 2},
		{name: "a 401", url: srv.URL + "/401", calls: 1, failure: telemetry.FailureAuth},
		{name: "a 429", url: srv.URL + "/429", calls: 1, failure: telemetry.FailureRateLimit},
		{name: "a 500 sent once", url: srv.URL + "/500", calls: 1, failure: telemetry.FailureTransient},
		{name: "a 501", url: srv.URL + "/501", calls: 1, failure: telemetry.FailurePermanent},
		{name: "a 404", url: srv.URL + "/404", calls: 1, failure: telemetry.FailurePermanent},
		{name: "a refused connection", url: closed.URL, calls: 1, failure: telemetry.FailureTransient},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := openTelemetry(t)
			folder := telemetry.NewFolder(f.st, f.t, func() time.Time { return t0 })
			client := &http.Client{Transport: folder.Transport("arr:sonarr", nil)}
			before := served.Load()
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, c.url, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err == nil {
				_ = resp.Body.Close()
			}
			flush(t, folder)
			got := only(t, f.buckets(t))
			if got.Upstream != "arr:sonarr" || got.Calls != c.calls || got.Attempts != c.calls || got.Retries != 0 {
				t.Errorf("%s calls %d attempts %d retries %d, want arr:sonarr %d, %d, 0",
					got.Upstream, got.Calls, got.Attempts, got.Retries, c.calls, c.calls)
			}
			if want := failures(c.failure); !maps.Equal(got.Failures, want) {
				t.Errorf("failures = %v, want %v", got.Failures, want)
			}
			if c.failure != "" && c.url != closed.URL {
				if n := served.Load() - before; n != 1 {
					t.Errorf("the server saw %d requests, want 1 (the transport sends once)", n)
				}
			}
		})
	}
}

func TestTransportCountsConcurrentRoundTrips(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/500" {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(srv.Close)
	f := openTelemetry(t)
	folder := telemetry.NewFolder(f.st, f.t, func() time.Time { return t0 })
	client := &http.Client{Transport: folder.Transport("arr:radarr", nil)}
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			path := "/ok"
			if i%4 == 0 {
				path = "/500"
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+path, http.NoBody)
			if err != nil {
				t.Error(err)
				return
			}
			resp, err := client.Do(req)
			if err == nil {
				_ = resp.Body.Close()
			}
		})
	}
	wg.Wait()
	flush(t, folder)
	got := only(t, f.buckets(t))
	if got.Calls != 40 || got.Failures[telemetry.FailureTransient] != 10 || len(got.Failures) != 1 {
		t.Errorf("calls %d failures %v, want 40 calls and 10 transient", got.Calls, got.Failures)
	}
}

func TestPruneCalls(t *testing.T) {
	f := openTelemetry(t)
	now := t0
	clk := &clock{}
	folder := telemetry.NewFolder(f.st, f.t, clk.now)
	cutoff := now.Add(-telemetry.Kept)
	for i := range 1001 {
		clk.set(cutoff.Add(-time.Duration(i+1) * time.Hour))
		folder.Calls("seadex").Outcome(httpclient.Outcome{Attempts: 1})
	}
	clk.set(cutoff)
	folder.Calls("seadex").Outcome(httpclient.Outcome{Attempts: 1})
	clk.set(now)
	folder.Calls("anilist").Outcome(httpclient.Outcome{Attempts: 1})
	flush(t, folder)

	prune := func() bool {
		t.Helper()
		var more bool
		err := f.st.Write(t.Context(), store.OpCarePrune, func(tx *store.Tx) error {
			var err error
			more, err = f.t.PruneCalls(tx, now)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return more
	}
	if !prune() {
		t.Error("the first call over 1,001 expired hours answered no more, want more")
	}
	if n := len(f.buckets(t)); n != 3 {
		t.Errorf("buckets after the first call = %d, want 3 (1,000 deleted)", n)
	}
	if prune() {
		t.Error("the second call answered more, want done")
	}
	var hours []time.Time
	for _, b := range f.buckets(t) {
		hours = append(hours, b.Hour)
	}
	if want := []time.Time{cutoff, now}; !slices.EqualFunc(hours, want, time.Time.Equal) {
		t.Errorf("hours kept = %v, want the hour exactly 14 days old and the current one %v", hours, want)
	}
}

// TestUpstreamCalls reads one upstream's buckets at now, 14 days and 30
// minutes after t0: the hour holding the cutoff started before it and is
// out, as PruneCalls at now deletes it; the next hour and the current one
// are in, oldest first, and another upstream's buckets never are.
func TestUpstreamCalls(t *testing.T) {
	f := openTelemetry(t)
	clk := &clock{at: t0}
	folder := telemetry.NewFolder(f.st, f.t, clk.now)
	now := t0.Add(telemetry.Kept + 30*time.Minute)
	for i, at := range []time.Time{t0.Add(10 * time.Minute), t0.Add(time.Hour), now} {
		clk.set(at)
		for range i + 1 {
			folder.Calls("arr:sonarr").Outcome(httpclient.Outcome{Attempts: 1})
		}
		folder.Calls("arr:sonarr-other").Outcome(httpclient.Outcome{Attempts: 1})
		folder.Calls("seadex").Outcome(httpclient.Outcome{Attempts: 1})
	}
	flush(t, folder)
	var got []telemetry.CallBucket
	err := f.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		got, err = f.t.UpstreamCalls(r, "arr:sonarr", now)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		hour  time.Time
		calls int64
	}
	rows := []row{}
	for _, b := range got {
		if b.Upstream != "arr:sonarr" {
			t.Errorf("bucket of %q in arr:sonarr's read", b.Upstream)
		}
		rows = append(rows, row{b.Hour, b.Calls})
	}
	want := []row{{t0.Add(time.Hour), 2}, {now.Truncate(time.Hour), 3}}
	if !slices.EqualFunc(rows, want, func(a, b row) bool { return a.hour.Equal(b.hour) && a.calls == b.calls }) {
		t.Errorf("arr:sonarr at %v = %+v, want %+v (the hour holding the cutoff left out)", now, rows, want)
	}
}

func TestANilFolderObservesNothing(t *testing.T) {
	var folder *telemetry.Folder
	obs := folder.Calls("seadex")
	if obs.Attempt != nil || obs.Outcome != nil {
		t.Error("a nil folder's observer has a func")
	}
	next := http.DefaultTransport
	if folder.Transport("arr:sonarr", next) != next {
		t.Error("a nil folder's transport is not next")
	}
	if err := folder.Flush(t.Context()); err != nil {
		t.Errorf("a nil folder's flush = %v", err)
	}
}
