package indexer

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestFeedLogsHoldNoKeyOrQuery: at DEBUG, no log record of a bad-key, caps
// or search request holds the presented key or the raw query string, whose
// apikey parameter is the key.
func TestFeedLogsHoldNoKeyOrQuery(t *testing.T) {
	const key, wrong = "feed-key-sentinel-31f0", "wrong-key-sentinel-8a2c"
	var buf bytes.Buffer
	srv := emptyRSSUpstream(t)
	ix := New(&Config{Keys: envKey(key), Feed: servedEmpty(), Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL + "/1/api", ProwlarrAPIKey: "pk"})},
		slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})), srv.Client())
	h := ix.Handler()
	for _, target := range []string{
		"/nyaa?t=caps&apikey=" + wrong,
		"/nyaa?t=caps&apikey=" + key,
		"/nyaa?t=search&q=Frieren&apikey=" + key,
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://192.0.2.10:29302"+target, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %q", target, w.Code, w.Body)
		}
	}
	logged := buf.String()
	if !strings.Contains(logged, `"t":"search"`) {
		t.Fatalf("no DEBUG line for the search, so the check proves nothing:\n%s", logged)
	}
	for _, s := range []string{key, wrong, "apikey="} {
		if strings.Contains(logged, s) {
			t.Errorf("a log record holds %q:\n%s", s, logged)
		}
	}
}
