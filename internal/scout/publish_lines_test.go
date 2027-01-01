package scout

import (
	"log/slog"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/view"
)

func TestBaselineJudgedLine(t *testing.T) {
	frieren := view.Key{Arr: library.ArrSonarr, AniListID: 154587}
	radarr := view.Key{Arr: library.ArrRadarr, AniListID: 154587}
	atBest := view.Copy{Shape: view.ShapeJudged, Title: "Frieren", Item: 7, Judged: view.Judged{Verdict: "have_best", Action: "none_at_best"}}
	better := view.Copy{Shape: view.ShapeJudged, Title: "Frieren", Item: 7, Judged: view.Judged{Verdict: "have_alt", Action: "better_release", Finding: "f1"}}
	at := time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)
	s := newStoreState(t)

	rec := capture.Default(t)
	first := &State{Judgement: &Judgement{Now: at, Copies: map[view.Key]view.Copy{frieren: atBest, radarr: atBest}}}
	if err := s.Save(t.Context(), asLoaded(t, s, first)); err != nil {
		t.Fatal(err)
	}
	t.Run("a publish into an empty view logs one library.copies.baselined", func(t *testing.T) {
		if got := rec.CountLevel(slog.LevelInfo, "library.copies.baselined"); got != 1 {
			t.Errorf("%d library.copies.baselined lines at INFO, want 1", got)
		}
		if v, ok := rec.AttrValueExact("library.copies.baselined", "copies"); !ok || v != "2" {
			t.Errorf("library.copies.baselined copies = %q (%v), want 2", v, ok)
		}
		if n := rec.CountExact("library.copy.changed"); n != 0 {
			t.Errorf("%d library.copy.changed lines at the baseline, want none", n)
		}
	})

	rec = capture.Default(t)
	next := &State{Judgement: &Judgement{Now: at.Add(time.Hour), Copies: map[view.Key]view.Copy{frieren: better, radarr: atBest}}}
	if err := s.Save(t.Context(), asLoaded(t, s, next)); err != nil {
		t.Fatal(err)
	}
	t.Run("a later publish logs each changed copy and no baseline", func(t *testing.T) {
		if n := rec.CountExact("library.copies.baselined"); n != 0 {
			t.Errorf("%d library.copies.baselined lines after the baseline, want none", n)
		}
		if n := rec.CountExact("library.copy.changed"); n != 1 {
			t.Errorf("%d library.copy.changed lines, want 1 for the one copy whose state changed", n)
		}
	})
}
