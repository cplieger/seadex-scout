package seadexapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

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
	t.Run("a window count", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "gone", http.StatusNotFound)
		}))
		defer srv.Close()
		var o observed
		if _, err := NewClient(srv.Client(), srv.URL, WithObserver(o.observer())).CountWindow(t.Context(), time.Unix(1, 0)); err == nil {
			t.Fatal("CountWindow on a 404 = nil error")
		}
		if len(o.attempts) != 1 || o.attempts[0].Status != http.StatusNotFound {
			t.Errorf("attempts = %+v, want one answered 404", o.attempts)
		}
		if len(o.outcomes) != 1 || o.outcomes[0].Err == nil {
			t.Errorf("outcomes = %+v, want one failed call", o.outcomes)
		}
	})
	t.Run("an entries page", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, entriesPath) {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, `{"totalPages":1,"totalItems":0,"items":[]}`)
		}))
		defer srv.Close()
		var o observed
		_, _ = NewClient(srv.Client(), srv.URL, WithObserver(o.observer())).FetchEntries(t.Context(), Options{})
		if len(o.outcomes) != 1 || o.outcomes[0].Err != nil || o.outcomes[0].Attempts != 1 {
			t.Errorf("outcomes = %+v, want one answered call", o.outcomes)
		}
		if len(o.attempts) != 1 || o.attempts[0].Status != http.StatusOK {
			t.Errorf("attempts = %+v, want one answered 200", o.attempts)
		}
	})
}
