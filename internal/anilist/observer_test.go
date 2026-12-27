package anilist

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/cplieger/go/httpclient"
)

type observed struct {
	attempts []httpclient.Attempt
	outcomes []httpclient.Outcome
	mu       sync.Mutex
}

func (o *observed) observer() httpclient.Observer {
	return httpclient.Observer{
		Attempt: func(a httpclient.Attempt) { o.mu.Lock(); o.attempts = append(o.attempts, a); o.mu.Unlock() },
		Outcome: func(c httpclient.Outcome) { o.mu.Lock(); o.outcomes = append(o.outcomes, c); o.mu.Unlock() },
	}
}

func TestClientObservesEachRequest(t *testing.T) {
	t.Run("an answered request", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"data":{}}`))
		}))
		defer srv.Close()
		var o observed
		if _, err := NewClient(srv.Client(), srv.URL, WithRate(100000), WithObserver(o.observer())).request(t.Context(), "query", nil); err != nil {
			t.Fatalf("request: %v", err)
		}
		if len(o.attempts) != 1 || o.attempts[0].Err != nil {
			t.Errorf("attempts = %+v, want one answered try", o.attempts)
		}
		if len(o.outcomes) != 1 || o.outcomes[0].Err != nil {
			t.Errorf("outcomes = %+v, want one answered call", o.outcomes)
		}
	})
	t.Run("a refused request", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "no", http.StatusUnauthorized)
		}))
		defer srv.Close()
		var o observed
		if _, err := NewClient(srv.Client(), srv.URL, WithRate(100000), WithObserver(o.observer())).request(t.Context(), "query", nil); err == nil {
			t.Fatal("request on a 401 = nil error")
		}
		if len(o.attempts) != 1 || o.attempts[0].Status != http.StatusUnauthorized {
			t.Errorf("attempts = %+v, want one answered 401", o.attempts)
		}
		if len(o.outcomes) != 1 || !errors.Is(o.outcomes[0].Err, httpclient.ErrUnauthorized) {
			t.Errorf("outcomes = %+v, want one call whose error is ErrUnauthorized", o.outcomes)
		}
	})
}
