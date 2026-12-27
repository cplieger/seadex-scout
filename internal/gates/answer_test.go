package gates

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/httpclient"
	httpclientv2 "github.com/cplieger/go/httpclient/v2"
)

// TestHTTPAnswer is the switch SeaDex, AniList and the animap release read
// share.
func TestHTTPAnswer(t *testing.T) {
	reset := &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}
	for _, tc := range []struct {
		err  error
		name string
		want callgate.Answer
	}{
		{
			name: "a 429 is Limited with its wait", err: &httpclient.StatusError{Code: 429, RetryAfter: 40 * time.Second},
			want: callgate.Answer{Kind: callgate.Limited, Status: 429, RetryAfter: 40 * time.Second},
		},
		{
			name: "a 429 with no wait is Limited on the curve", err: &httpclient.StatusError{Code: 429},
			want: callgate.Answer{Kind: callgate.Limited, Status: 429},
		},
		{
			name: "a 503 with a Retry-After is Limited", err: fmt.Errorf("page 2: %w", &httpclient.StatusError{Code: 503, RetryAfter: time.Minute}),
			want: callgate.Answer{Kind: callgate.Limited, Status: 503, RetryAfter: time.Minute},
		},
		{
			name: "a 503 without one is Transient", err: &httpclient.StatusError{Code: 503},
			want: callgate.Answer{Kind: callgate.Transient, Status: 503},
		},
		{
			name: "a 502 is Transient", err: &httpclient.StatusError{Code: 502},
			want: callgate.Answer{Kind: callgate.Transient, Status: 502},
		},
		{
			name: "a 504 is Transient", err: &httpclient.StatusError{Code: 504},
			want: callgate.Answer{Kind: callgate.Transient, Status: 504},
		},
		{
			name: "a 429 at headers is Limited", err: httpclientv2.NewStatusError(429, 90*time.Second),
			want: callgate.Answer{Kind: callgate.Limited, Status: 429, RetryAfter: 90 * time.Second},
		},
		{
			name: "a 503 at headers with no wait is Transient", err: httpclientv2.NewStatusError(503, 0),
			want: callgate.Answer{Kind: callgate.Transient, Status: 503},
		},
		{
			name: "mapread's 503 is Transient", err: fmt.Errorf("refresh: %w", &mapread.StatusError{Code: 503}),
			want: callgate.Answer{Kind: callgate.Transient, Status: 503},
		},
		{
			name: "mapread's 429 is Limited", err: &mapread.StatusError{Code: 429},
			want: callgate.Answer{Kind: callgate.Limited, Status: 429},
		},
		{
			name: "mapread's 403 rate limit is Limited", err: mapreadRateLimit(t),
			want: callgate.Answer{Kind: callgate.Limited, Status: 403, RetryAfter: httpclientv2.RetryAfterCap},
		},
		{
			name: "a 401 is OK", err: &httpclient.StatusError{Code: 401},
			want: callgate.Answer{Kind: callgate.OK, Status: 401},
		},
		{
			name: "a 500 is OK", err: &httpclient.StatusError{Code: 500},
			want: callgate.Answer{Kind: callgate.OK, Status: 500},
		},
		{
			name: "a 404 is OK", err: &httpclient.StatusError{Code: 404},
			want: callgate.Answer{Kind: callgate.OK, Status: 404},
		},
		{
			name: "a transport error is Transient with its cause", err: fmt.Errorf("fetch: %w", reset),
			want: callgate.Answer{Kind: callgate.Transient, Cause: httpclientv2.CauseReset},
		},
		{
			name: "an attempt timeout is Transient", err: httpclient.AttemptTimeout(context.DeadlineExceeded),
			want: callgate.Answer{Kind: callgate.Transient, Cause: httpclientv2.CauseTimeout},
		},
		{
			name: "a body over its cap is OK", err: &httpclient.ResponseTooLargeError{Limit: 1},
			want: callgate.Answer{Kind: callgate.OK},
		},
		{
			name: "an undecodable body is OK", err: errors.New("decode: unexpected end of JSON input"),
			want: callgate.Answer{Kind: callgate.OK},
		},
		{
			name: "a cancelled call is OK", err: context.Canceled,
			want: callgate.Answer{Kind: callgate.OK},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := httpAnswer(tc.err); got != tc.want {
				t.Errorf("httpAnswer = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// mapreadRateLimit is mapread's error for GitHub's 403 rate limit, which
// carries X-RateLimit-Remaining 0 and a Retry-After over RetryAfterCap.
func mapreadRateLimit(t *testing.T) error {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)
	_, err := mapread.Source{Repo: "cplieger/animap", Base: srv.URL}.Latest(t.Context(), srv.Client())
	if se, ok := errors.AsType[*mapread.StatusError](err); !ok || !se.RateLimited() {
		t.Fatalf("Latest on a 403 rate limit = %v, want a rate-limited *mapread.StatusError", err)
	}
	return err
}

// TestAniListAnswer: a 429 with no Retry-After holds until the reset AniList
// reported, once its remaining figure is 0.
func TestAniListAnswer(t *testing.T) {
	at := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		err       error
		name      string
		pools     []callgate.Pool
		wantReset time.Time
		wantWait  time.Duration
	}{
		{
			name: "spent budget gives its reset", err: &httpclient.StatusError{Code: 429},
			pools: []callgate.Pool{{Remaining: 0, Limit: 90, Reset: at}}, wantReset: at,
		},
		{
			name: "a Retry-After wins over the reset", err: &httpclient.StatusError{Code: 429, RetryAfter: 30 * time.Second},
			pools: []callgate.Pool{{Remaining: 0, Limit: 90, Reset: at}}, wantWait: 30 * time.Second,
		},
		{
			name: "budget left gives no reset", err: &httpclient.StatusError{Code: 429},
			pools: []callgate.Pool{{Remaining: 3, Limit: 90, Reset: at}},
		},
		{name: "no figures give no reset", err: &httpclient.StatusError{Code: 429}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := aniListAnswer(func() []callgate.Pool { return tc.pools })(tc.err)
			if got.Kind != callgate.Limited || !got.Reset.Equal(tc.wantReset) || got.RetryAfter != tc.wantWait {
				t.Errorf("answer = %+v, want Limited, reset %v, wait %v", got, tc.wantReset, tc.wantWait)
			}
		})
	}
	if got := aniListAnswer(nil)(&httpclient.StatusError{Code: 502}); got.Kind != callgate.Transient {
		t.Errorf("a 502 = %+v, want Transient", got)
	}
}
