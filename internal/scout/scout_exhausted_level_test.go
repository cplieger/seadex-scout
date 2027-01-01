package scout

import (
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/mapping"
)

// exhaustingMapLoader returns a mapping loader whose upstream answers 503 to every
// attempt, so the refresh runs its tries to exhaustion.
func exhaustingMapLoader(t *testing.T, logger *slog.Logger) *mapping.Loader {
	t.Helper()
	client, src := animapRelease(t, http.StatusServiceUnavailable, nil)
	return mapping.NewLoader(client, src, mapping.WithRefresh(time.Hour), mapping.WithLogger(logger))
}

// staleMappingState is a persisted cache holding usable records fetched beyond
// the loader's refresh window, so a failing refresh degrades to the stale map
// (a *mapping.StaleMapError) instead of returning an unusable one - the shape
// both mapping-degraded log sites are defined against.
func staleMappingState() State {
	return State{
		Mapping: mapping.Cache{
			FetchedAt: time.Now().Add(-2 * time.Hour),
			Records:   []mapping.Record{{AniListID: 154587, TvdbID: 123, SeasonTvdb: 1}},
		},
	}
}

// TestMappingExhaustionWarnsOnceWithAppContext pins the log of an exhausted
// mapping refresh: one WARN line, the app's, carrying its stale_reason.
func TestMappingExhaustionWarnsOnceWithAppContext(t *testing.T) {
	cases := map[string]struct {
		load    func(t *testing.T, logger *slog.Logger, loader *mapping.Loader, st *State)
		wantMsg string
	}{
		"cycle": {
			load: func(t *testing.T, logger *slog.Logger, loader *mapping.Loader, st *State) {
				t.Helper()
				s := newScout(&Deps{Logger: logger, Mapping: loader})
				if _, _, err := s.loadMapping(t.Context(), st); err == nil {
					t.Fatal("loadMapping against a permanently-503 mapping upstream = nil error, want a degraded error")
				}
			},
			wantMsg: "anime_map.refresh.failed",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			logger, recorder := capture.New()
			// One logger for the loader and the scout, as an operator's log
			// stream sees them.
			st := staleMappingState()
			tc.load(t, logger, exhaustingMapLoader(t, logger), &st)

			if n := recorder.CountLevel(slog.LevelWarn, ""); n != 1 {
				t.Errorf("WARN lines = %d, want 1 (the app's record is the one that warns): %v", n, recorder.Messages())
			}
			if n := recorder.CountExact(tc.wantMsg); n != 1 {
				t.Errorf("%q count = %d, want 1 (the contextual record must still be published): %v", tc.wantMsg, n, recorder.Messages())
			}
			if _, ok := recordAttr(recorder, tc.wantMsg, "stale_reason"); !ok {
				t.Errorf("%q carries no stale_reason attribute", tc.wantMsg)
			}
		})
	}
}
