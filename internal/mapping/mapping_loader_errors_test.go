package mapping

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/animap/mapread"
)

// TestNewLoader_nilLoggerDefaults pins the nil-logger constructor branch: a
// nil logger falls back to slog.Default() so the loader's log calls cannot
// panic on the fresh-reuse path (which logs at Debug).
func TestNewLoader_nilLoggerDefaults(t *testing.T) {
	l := NewLoader(nil, mapread.Source{Repo: DefaultRepo}, WithRefresh(time.Hour))
	next, err := l.refreshCache(t.Context(), freshCache())
	if err != nil {
		t.Fatalf("refreshCache with nil logger error: %v", err)
	}
	if len(next.Records) != 1 {
		t.Errorf("nil-logger fresh reuse kept %d records, want 1", len(next.Records))
	}
}

// TestLoader_refreshCache_boundsUpstreamErrorText pins the emit-boundary
// sanitization of a refusal's cause: a hostile redirect target or body,
// echoed by mapread into its error, surfaces bounded and single-line instead
// of putting megabytes of server-chosen text into the log stream every
// degraded cycle.
func TestLoader_refreshCache_boundsUpstreamErrorText(t *testing.T) {
	hostile := strings.Repeat("A\u0007\u202e", 5000)
	for name, serve := range map[string]func(*release){
		"a latest-release target": func(r *release) {
			r.latest = func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Location", r.srv.URL+"/x/"+strings.Repeat("%07%E2%80%AE", 2000))
				w.WriteHeader(http.StatusFound)
			}
		},
		"a document": func(r *release) { r.publish(testTag, []byte(`{"version":2,"`+hostile+`":1}`)) },
	} {
		t.Run(name, func(t *testing.T) {
			rel := newRelease(t, testTag, nil)
			rel.edit(serve)
			_, err := rel.loader().refreshCache(t.Context(), &Cache{})
			if err == nil {
				t.Fatal("refreshCache = nil error, want a refusal")
			}
			msg := err.Error()
			if len(msg) > 2*maxLoggedErrorBytes+100 {
				t.Errorf("degraded error text = %d bytes, want bounded near maxLoggedErrorBytes (%d)", len(msg), maxLoggedErrorBytes)
			}
			if strings.ContainsAny(msg, "\n\r\u0007") || strings.Contains(msg, "\u202e") {
				t.Errorf("degraded error text carries a control/bidi rune: %q", msg)
			}
		})
	}
}

// TestLoader_refreshCache_triesTransientStatusesThrice pins which of
// mapread's come-back-later answers the refresh asks again: a transient
// status up to three tries, and a rate limit never, its wait being the
// gate's to hold.
func TestLoader_refreshCache_triesTransientStatusesThrice(t *testing.T) {
	tests := []struct {
		name   string
		status int
		want   int
	}{
		{name: "429 rate limited", status: http.StatusTooManyRequests, want: 1},
		{name: "408 request timeout", status: http.StatusRequestTimeout, want: 3},
		{name: "503 unavailable", status: http.StatusServiceUnavailable, want: 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rel := newRelease(t, testTag, nil)
			rel.edit(func(r *release) {
				r.latest = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tt.status) }
			})
			if _, err := rel.loader().refreshCache(t.Context(), &Cache{}); err == nil {
				t.Fatalf("refreshCache on status %d = nil error, want the refused refresh", tt.status)
			}
			if got := len(rel.paths()); got != tt.want {
				t.Errorf("latest-release requests on status %d = %d, want %d", tt.status, got, tt.want)
			}
		})
	}
}

// TestLoader_Load_zeroIDOverrideIgnored pins NewIndex's keying guard for an
// overlay record with no positive id.
func TestLoader_Load_zeroIDOverrideIgnored(t *testing.T) {
	_, idx, err := unused(WithRefresh(time.Hour)).Load(t.Context(), freshCache(), []Record{{AniListID: 0, TmdbMovies: []int{3}}})
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}
	if _, ok := idx.Lookup(0); ok {
		t.Error("Lookup(0) found a phantom zero-id override entry")
	}
}
