package mapping

import (
	"net/http"
	"testing"
	"time"
)

// TestRefreshRetriesAComeBackLaterStatus pins the mapping door to mapread's
// tries: a 503 on the latest-release check is asked again before the refresh
// fails.
func TestRefreshRetriesAComeBackLaterStatus(t *testing.T) {
	rel := newRelease(t, testTag, nil)
	rel.edit(func(r *release) {
		r.latest = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }
	})
	if _, err := rel.loader(WithRefresh(time.Hour)).refreshCache(t.Context(), &Cache{}); err == nil {
		t.Fatal("refreshCache against a permanently-503 upstream = nil error, want the refresh failure")
	}
	if got := len(rel.paths()); got < 2 {
		t.Errorf("latest-release requests = %d, want more than 1: a 503 is retried", got)
	}
}

// TestRefreshLeavesA429ToTheNextRefresh pins the mapping door to mapread's
// rule for a rate limit: a 429 is not retried on the plain backoff, which
// carries no Retry-After and would spend the rate limit again; the next
// scheduled refresh asks again.
func TestRefreshLeavesA429ToTheNextRefresh(t *testing.T) {
	rel := newRelease(t, testTag, nil)
	rel.edit(func(r *release) {
		r.latest = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) }
	})
	if _, err := rel.loader(WithRefresh(time.Hour)).refreshCache(t.Context(), &Cache{}); err == nil {
		t.Fatal("refreshCache against a 429 upstream = nil error, want the refresh failure")
	}
	if got := len(rel.paths()); got != 1 {
		t.Errorf("latest-release requests = %d, want 1: a 429 is left to the next refresh", got)
	}
}
