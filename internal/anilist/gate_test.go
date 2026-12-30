package anilist

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/httpclient/v2"
)

// testGate is an AniList gate with spacing between its background starts,
// reading a 429 as a hold for its Retry-After.
func testGate(t *testing.T, spacing time.Duration) *callgate.Binding {
	t.Helper()
	g, err := callgate.New(callgate.Config{
		Service: "anilist", Spacing: spacing, Disables: noDisables{}, Logger: slog.New(slog.DiscardHandler),
		Classify: func(err error) callgate.Answer {
			if he, ok := errors.AsType[*httpclient.StatusError](err); ok && he.Code == http.StatusTooManyRequests {
				return callgate.Answer{Kind: callgate.Limited, Status: he.Code, RetryAfter: he.RetryAfter()}
			}
			return callgate.Answer{Kind: callgate.OK}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return g.Bind(t.Context(), masked.Secret{})
}

// noDisables is a callgate.DisableStore that keeps no record.
type noDisables struct{}

func (noDisables) Disables(context.Context, string) ([]callgate.Record, error) { return nil, nil }

func (noDisables) PutDisable(context.Context, string, callgate.Record) error { return nil }

func (noDisables) DeleteDisable(context.Context, string, string) error { return nil }

func (noDisables) Hash(context.Context, masked.Secret) (string, error) { return "fingerprint", nil }

func (noDisables) Verify(context.Context, string, masked.Secret) (bool, error) { return false, nil }

func TestHeldGateSendsNothing(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	c := NewClient(srv.Client(), srv.URL, WithRate(100000), WithBinding(testGate(t, 0)))

	if _, err := c.Fetch(t.Context(), 1); err == nil {
		t.Fatal("Fetch on a 429 = nil error")
	}
	if _, err := c.Fetch(t.Context(), 1); !errors.Is(err, callgate.ErrHeld) {
		t.Errorf("Fetch while held = %v, want upstream_held", err)
	}
	if _, err := c.FetchMany(t.Context(), []int{1, 2}); !errors.Is(err, callgate.ErrHeld) {
		t.Errorf("FetchMany while held = %v, want upstream_held", err)
	}
	if requests != 1 {
		t.Errorf("requests = %d, want 1", requests)
	}
}

func TestCallsStartTheGatesSpacingApart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var starts []time.Duration
		rt := roundTrip(func(*http.Request) (*http.Response, error) {
			starts = append(starts, time.Since(start))
			return &http.Response{
				StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(okMedia)),
			}, nil
		})
		c := NewClient(&http.Client{Transport: rt}, "https://graphql.example.test", WithRate(100000), WithBinding(testGate(t, time.Minute)))
		for range 2 {
			if _, err := c.Fetch(t.Context(), 1); err != nil {
				t.Fatalf("Fetch: %v", err)
			}
		}
		if got := fmt.Sprint(starts); got != "[0s 1m0s]" {
			t.Errorf("request starts = %s, want [0s 1m0s]", got)
		}
	})
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPoolsReportTheRateHeaders(t *testing.T) {
	reset := time.Now().Add(40 * time.Second).Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rateHeaders(w, "87", strconv.FormatInt(reset, 10))
		w.Header().Set("X-RateLimit-Limit", "90")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, okMedia)
	}))
	defer srv.Close()
	c := NewClient(srv.Client(), srv.URL, WithRate(100000))
	if got := c.Pools(); got != nil {
		t.Errorf("Pools before any response = %+v, want none", got)
	}

	if _, err := c.Fetch(t.Context(), 1); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	got := c.Pools()
	if len(got) != 1 {
		t.Fatalf("Pools = %+v, want one pool", got)
	}
	if got[0].Name != "" || got[0].Remaining != 87 || got[0].Limit != 90 || !got[0].Reset.Equal(time.Unix(reset, 0)) {
		t.Errorf("pool = %+v, want remaining 87, limit 90, reset %v", got[0], time.Unix(reset, 0))
	}
}
