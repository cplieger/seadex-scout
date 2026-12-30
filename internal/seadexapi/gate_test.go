package seadexapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/httpclient/v2"
)

// testGate is a SeaDex gate with spacing between its background starts,
// reading a 429 as a hold for its Retry-After.
func testGate(t *testing.T, spacing time.Duration) *callgate.Binding {
	t.Helper()
	g, err := callgate.New(callgate.Config{
		Service: "seadex", Spacing: spacing, Disables: noDisables{}, Logger: slog.New(slog.DiscardHandler),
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
	c := NewClient(srv.Client(), srv.URL, WithBinding(testGate(t, 0)))

	if _, err := c.FetchEntries(t.Context(), Options{}); err == nil {
		t.Fatal("FetchEntries on a 429 = nil error")
	}
	if _, err := c.FetchEntries(t.Context(), Options{}); !errors.Is(err, callgate.ErrHeld) {
		t.Errorf("FetchEntries while held = %v, want upstream_held", err)
	}
	if _, err := c.CountWindow(t.Context(), time.Now()); !errors.Is(err, callgate.ErrHeld) {
		t.Errorf("CountWindow while held = %v, want upstream_held", err)
	}
	if requests != 1 {
		t.Errorf("requests = %d, want 1", requests)
	}
}

func TestPagesStartTheGatesSpacingApart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := &pagedRecordingTransport{started: time.Now()}
		client := NewClient(&http.Client{Transport: tr}, "https://example.test", WithBinding(testGate(t, time.Minute)))
		entries, err := client.FetchEntries(t.Context(), Options{})
		if err != nil {
			t.Fatalf("FetchEntries: %v", err)
		}
		if len(entries) != perPage+1 {
			t.Fatalf("entries = %d, want %d", len(entries), perPage+1)
		}
		if got := fmt.Sprint(tr.times); got != "[0s 1m0s]" {
			t.Errorf("page starts = %s, want [0s 1m0s]", got)
		}
	})
}
