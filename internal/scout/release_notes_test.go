package scout

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/audit"
	"github.com/cplieger/seadex-scout/internal/compare"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestReleaseNotesAreInTheirOrder: a release that has every note but the one that shuts
// another out carries them in the order of the API.
func TestReleaseNotesAreInTheirOrder(t *testing.T) {
	tagged := []string{"Incomplete", "broken "}
	notes := func(tracker, url string, tags []string, clean bool) []wire.ReleaseNote {
		return releaseNotes(&compare.Option{Torrent: &seadex.Torrent{Tracker: tracker, URL: url, Tags: tags}, Obtainable: clean, Filtered: !clean})
	}
	want := []wire.ReleaseNote{wire.NoteBroken, wire.NoteIncomplete, wire.NoteURLError, wire.NoteUnobtainable, wire.NoteFiltered}
	if got := notes("Nyaa", "nyaa.si:view/1", tagged, false); !slices.Equal(got, want) {
		t.Errorf("notes = %v, want %v", got, want)
	}
	want[2] = wire.NoteUnknownTracker
	if got := notes("Made up", "https://made-up.example/1", tagged, false); !slices.Equal(got, want) {
		t.Errorf("notes = %v, want %v", got, want)
	}
	if got := notes("Nyaa", "https://nyaa.si/view/1", []string{"BD"}, true); got != nil {
		t.Errorf("a clean release has %v, want none", got)
	}
}

// TestACoarseJudgementSaysSo: what the comparison calls approximate is so in the stored copy.
func TestACoarseJudgementSaysSo(t *testing.T) {
	for _, approx := range []bool{true, false} {
		cv := &audit.CopyVerdict{Match: &match.Match{}, Item: &library.Item{}, Verdict: audit.VerdictUnlisted}
		if got := judgedCopy(cv, &compare.Outcome{Approx: approx}).Judged.Approx; got != approx {
			t.Errorf("the copy's approx = %t, want %t", got, approx)
		}
	}
}
