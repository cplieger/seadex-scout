package match

import (
	"context"
	"log/slog"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/anilist"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// partialOutageAniList models a PARTIAL AniList incident: FetchMany returns
// the first requested id's media together with an error (a failed later
// chunk), and every single Fetch fails transiently.
type partialOutageAniList struct{}

func (partialOutageAniList) Fetch(context.Context, int) (anilist.Media, error) {
	return anilist.Media{}, context.DeadlineExceeded
}

func (partialOutageAniList) FetchMany(_ context.Context, ids []int) (anilist.BatchResult, error) {
	media := map[int]anilist.Media{ids[0]: {Titles: []string{"Returned"}, Format: "TV"}}
	return anilist.BatchResult{
		Media: media,
		// The later chunk never answered trustworthily, so every id but the
		// first keeps the per-id fallback.
		Verdicts: batchVerdictsAbsentAs(ids, media, anilist.VerdictUnverified),
	}, context.DeadlineExceeded
}

// TestMatchTransientFailuresLogWarn pins the non-cancellation side of the
// degraded-lookup log contract (the twin of
// TestMatchCancelledLookupsLogDebugNotWarn): a genuine transient AniList
// failure (not context.Canceled) must surface as the two WARN lines the
// operator's Loki view keys on - the batch-prefetch "incomplete" warn (a
// PARTIAL batch failure: id 41 returned, the error hitting id 42's chunk) and
// the per-id "anilist fallback failed" warn from 42's retry - not be
// misclassified down to the Debug cancellation arm.
func TestMatchTransientFailuresLogWarn(t *testing.T) {
	logger, recorder := capture.New()
	snap := &library.Snapshot{}
	idx := mapping.NewIndex(mapping.Source{})

	res := New(Config{AniList: partialOutageAniList{}, Logger: logger}).Match(t.Context(),
		[]seadex.Entry{{AniListID: 41}, {AniListID: 42}}, snap, idx, Memo{})

	if !res.Degraded {
		t.Error("Degraded = false, want true when a needed AniList lookup fails transiently")
	}
	records := recorder.Records()
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2", len(records))
	}
	if records[0].Message != "anilist batch prefetch incomplete; remaining ids fall back to per-id fetch" || records[0].Level != slog.LevelWarn {
		t.Errorf("batch record = level %s message %q, want WARN incomplete-prefetch message", records[0].Level, records[0].Message)
	}
	if records[1].Message != "anilist fallback failed" || records[1].Level != slog.LevelWarn {
		t.Errorf("fallback record = level %s message %q, want WARN fallback-failed message", records[1].Level, records[1].Message)
	}
}

// TestMatchTotalOutageLogsSingleWarn pins the total-outage log contract: a
// batch prefetch that fails entirely emits exactly ONE alert-stable WARN
// ("anilist batch prefetch failed; skipping per-id fallback for pending ids")
// and NO per-id "anilist fallback failed" lines, since the per-id fallback is
// skipped rather than emitting one doomed WARN per pending id.
// degradedAniList (match_test.go) fails the batch entirely.
func TestMatchTotalOutageLogsSingleWarn(t *testing.T) {
	logger, recorder := capture.New()
	snap := &library.Snapshot{}
	idx := mapping.NewIndex(mapping.Source{})

	res := New(Config{AniList: degradedAniList{}, Logger: logger}).Match(t.Context(),
		[]seadex.Entry{{AniListID: 41}, {AniListID: 42}}, snap, idx, Memo{})

	if !res.Degraded {
		t.Error("Degraded = false, want true on a total AniList outage")
	}
	records := recorder.Records()
	if len(records) != 1 {
		t.Fatalf("records = %d, want 1", len(records))
	}
	if records[0].Message != "anilist batch prefetch failed; skipping per-id fallback for pending ids" || records[0].Level != slog.LevelWarn {
		t.Errorf("record = level %s message %q, want WARN total-outage message", records[0].Level, records[0].Message)
	}
}
