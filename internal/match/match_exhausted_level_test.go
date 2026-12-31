package match

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/anilist"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestAniListExhaustionWarnsOnceWithAppContext pins the OTHER half of the AniList door's
// terminal-level demotion across the real client: the generic httpclient verdict is absent from
// WARN and the contextual matcher record is still published. It is the cross-layer
// assertion the package-local tests cannot make - the siblings here pin the matcher's
// records against fakes with no httpclient in the stack, and internal/anilist's
// TestRequestExhaustedTerminalRecordIsDemoted pins the level with no matcher above it. A
// total batch outage is the shape one permanently-failing upstream reaches, and the per-id
// fallback is skipped in that case, which is what makes this ONE warning.
func TestAniListExhaustionWarnsOnceWithAppContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	// One logger for both layers: the library's verdict and the app's land in
	// the same recorder, which is what an operator's Loki stream sees.
	logger, recorder := capture.New()
	client := anilist.NewClient(srv.Client(), srv.URL, anilist.WithRate(100000), anilist.WithLogger(logger))

	res := New(Config{AniList: client, Logger: logger}).Match(t.Context(),
		[]seadex.Entry{{AniListID: 41}, {AniListID: 42}}, &library.Snapshot{}, mapping.NewIndex(mapping.Source{}), Memo{})

	if !res.Degraded {
		t.Error("Degraded = false, want true on a total AniList outage")
	}
	if n := recorder.CountLevel(slog.LevelWarn, "httpclient.request.exhausted"); n != 0 {
		t.Errorf("httpclient generic terminal line logged at WARN %d times, want 0 (the app's record is the one that warns): %v", n, recorder.Messages())
	}
	if n := recorder.CountExact("anilist batch prefetch failed; skipping per-id fallback for pending ids"); n != 1 {
		t.Errorf("contextual total-outage WARN count = %d, want 1: %v", n, recorder.Messages())
	}
	// Demoted, not suppressed: the diagnosis stays available at Debug.
	if !recorder.Contains("httpclient.request.exhausted") {
		t.Errorf("httpclient terminal line missing entirely, want it kept at Debug: %v", recorder.Messages())
	}
}
