package classify

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestNotesAreTheWires: a release that has every note but the one that shuts another out
// carries them in the order and the words of the API.
func TestNotesAreTheWires(t *testing.T) {
	tagged := []string{"Incomplete", "broken "}
	got := Notes(&seadex.Torrent{Tracker: "Nyaa", URL: "nyaa.si:view/1", Tags: tagged}, true, true)
	other := Notes(&seadex.Torrent{Tracker: "Made up", URL: "https://made-up.example/1", Tags: tagged}, true, true)
	want := (wire.ReleaseNote)("").Values()
	drop := func(n Note) []string {
		return slices.DeleteFunc(slices.Clone(want), func(s string) bool { return s == string(n) })
	}
	texts := func(notes []Note) (out []string) {
		for _, n := range notes {
			out = append(out, string(n))
		}
		return out
	}
	if !slices.Equal(texts(got), drop(NoteUnknownTracker)) || !slices.Equal(texts(other), drop(NoteURLError)) {
		t.Errorf("notes = %v and %v, want %v without the other's refusal", got, other, want)
	}
	if clean := Notes(&seadex.Torrent{Tracker: "Nyaa", URL: "https://nyaa.si/view/1", Tags: []string{"BD"}}, false, false); clean != nil {
		t.Errorf("a clean release has %v, want none", clean)
	}
}
