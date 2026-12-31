package anilist

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

const okMedia = `{"data":{"Media":{"id":1,"format":"TV","seasonYear":2023,"title":{"romaji":"A"}}}}`

// rateHeaders writes AniList's budget headers when their values are non-empty.
func rateHeaders(w http.ResponseWriter, remaining, reset string) {
	if remaining != "" {
		w.Header().Set("X-RateLimit-Remaining", remaining)
	}
	if reset != "" {
		w.Header().Set("X-RateLimit-Reset", reset)
	}
}

func near(got, want time.Time) bool {
	d := got.Sub(want)
	return d > -2*time.Second && d < 2*time.Second
}

func TestBudgetBeforeAnyResponseIsUnknown(t *testing.T) {
	c := NewClient(http.DefaultClient, "https://example.test")
	got := c.rateBudget()
	if got.RemainingKnown {
		t.Errorf("RemainingKnown = true before any response (Remaining %d)", got.Remaining)
	}
	if !got.Reset.IsZero() {
		t.Errorf("Reset = %v before any response, want zero", got.Reset)
	}
	if !got.PenaltyUntil.IsZero() {
		t.Errorf("PenaltyUntil = %v before any response, want zero", got.PenaltyUntil)
	}
}

func TestBudgetRecordsTheLastRateHeaders(t *testing.T) {
	reset := time.Now().Add(40 * time.Second).Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rateHeaders(w, "87", strconv.FormatInt(reset, 10))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, okMedia)
	}))
	defer srv.Close()

	c := NewClient(srv.Client(), srv.URL, WithRate(100000))
	if _, err := c.Fetch(t.Context(), 1); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	got := c.rateBudget()
	if !got.RemainingKnown || got.Remaining != 87 {
		t.Errorf("Remaining = %d (known %v), want 87 (known)", got.Remaining, got.RemainingKnown)
	}
	if want := time.Unix(reset, 0); !got.Reset.Equal(want) {
		t.Errorf("Reset = %v, want %v", got.Reset, want)
	}
	if !got.PenaltyUntil.IsZero() {
		t.Errorf("PenaltyUntil = %v with 87 remaining, want zero (no penalty)", got.PenaltyUntil)
	}
}

func TestBudgetKeepsTheLastValuesAcrossAResponseWithoutHeaders(t *testing.T) {
	reset := time.Now().Add(40 * time.Second).Unix()
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n++
		if n == 1 {
			rateHeaders(w, "50", strconv.FormatInt(reset, 10))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, okMedia)
	}))
	defer srv.Close()

	c := NewClient(srv.Client(), srv.URL, WithRate(100000))
	for range 2 {
		if _, err := c.Fetch(t.Context(), 1); err != nil {
			t.Fatalf("Fetch: %v", err)
		}
	}
	got := c.rateBudget()
	if !got.RemainingKnown || got.Remaining != 50 {
		t.Errorf("Remaining = %d (known %v), want 50 from the first response", got.Remaining, got.RemainingKnown)
	}
	if want := time.Unix(reset, 0); !got.Reset.Equal(want) {
		t.Errorf("Reset = %v, want %v from the first response", got.Reset, want)
	}
}

func TestBudgetIgnoresMalformedHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rateHeaders(w, "many", "soon")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, okMedia)
	}))
	defer srv.Close()

	c := NewClient(srv.Client(), srv.URL, WithRate(100000))
	if _, err := c.Fetch(t.Context(), 1); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	got := c.rateBudget()
	if got.RemainingKnown {
		t.Errorf("RemainingKnown = true from a malformed header (Remaining %d)", got.Remaining)
	}
	if !got.Reset.IsZero() {
		t.Errorf("Reset = %v from a malformed header, want zero", got.Reset)
	}
}

func TestBudgetLowRemainingShowsThePenalty(t *testing.T) {
	reset := time.Now().Add(20 * time.Second).Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rateHeaders(w, "1", strconv.FormatInt(reset, 10))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, okMedia)
	}))
	defer srv.Close()

	c := NewClient(srv.Client(), srv.URL, WithRate(100000))
	if _, err := c.Fetch(t.Context(), 1); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	got := c.rateBudget()
	if !got.RemainingKnown || got.Remaining != 1 {
		t.Errorf("Remaining = %d (known %v), want 1", got.Remaining, got.RemainingKnown)
	}
	if !near(got.PenaltyUntil, time.Unix(reset, 0)) {
		t.Errorf("PenaltyUntil = %v, want about the reset %v", got.PenaltyUntil, time.Unix(reset, 0))
	}
}

func TestBudgetRateLimitedResponseRecordsBudgetAndPenalty(t *testing.T) {
	reset := time.Now().Add(17 * time.Second).Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "17")
		rateHeaders(w, "0", strconv.FormatInt(reset, 10))
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	c := NewClient(srv.Client(), srv.URL, WithRate(60))
	start := time.Now()
	if _, err := c.do(t.Context(), []byte(`{}`)); err == nil {
		t.Fatal("do() on a 429 returned nil error")
	}
	got := c.rateBudget()
	if !got.RemainingKnown || got.Remaining != 0 {
		t.Errorf("Remaining = %d (known %v), want 0", got.Remaining, got.RemainingKnown)
	}
	if want := time.Unix(reset, 0); !got.Reset.Equal(want) {
		t.Errorf("Reset = %v, want %v", got.Reset, want)
	}
	if !near(got.PenaltyUntil, start.Add(17*time.Second)) {
		t.Errorf("PenaltyUntil = %v, want about %v (Retry-After 17)", got.PenaltyUntil, start.Add(17*time.Second))
	}
}

func TestBudgetEnvelopeRateLimitRecordsBudget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "5")
		rateHeaders(w, "0", "")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"errors":[{"message":"Too Many Requests","status":429}]}`)
	}))
	defer srv.Close()

	c := NewClient(srv.Client(), srv.URL, WithRate(60))
	if _, err := c.do(t.Context(), []byte(`{}`)); err == nil {
		t.Fatal("do() on an envelope 429 returned nil error")
	}
	got := c.rateBudget()
	if !got.RemainingKnown || got.Remaining != 0 {
		t.Errorf("Remaining = %d (known %v), want 0", got.Remaining, got.RemainingKnown)
	}
	if got.PenaltyUntil.Before(time.Now().Add(3 * time.Second)) {
		t.Errorf("PenaltyUntil = %v, want about 5s ahead", got.PenaltyUntil)
	}
}

func TestBudgetErrorStatusRecordsBudget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rateHeaders(w, "42", "")
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	c := NewClient(srv.Client(), srv.URL, WithRate(60))
	if _, err := c.do(t.Context(), []byte(`{}`)); err == nil {
		t.Fatal("do() on a 400 returned nil error")
	}
	if got := c.rateBudget(); !got.RemainingKnown || got.Remaining != 42 {
		t.Errorf("Remaining = %d (known %v), want 42 from the error answer", got.Remaining, got.RemainingKnown)
	}
}
