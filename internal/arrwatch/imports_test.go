package arrwatch_test

import (
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/view"
)

// TestAnImportAsksForACheckOfItsEntries: each import is told once, for the
// entries of its title, and again while nobody takes it.
func TestAnImportAsksForACheckOfItsEntries(t *testing.T) {
	f, a := newFixture(t), newArrFake(t, sonarr4Wire)
	f.putCopy(sonarr1, 100, view.Judged{})
	f.putCopy(sonarr2, 100, view.Judged{})
	at := t0.Add(-time.Hour)
	told := func(n int) [][]int {
		t.Helper()
		f.asked = nil
		f.tick(a, n)
		return f.asked
	}
	both := [][]int{{sonarr1.AniListID, sonarr2.AniListID}}

	f.libraryRead = at.Add(-time.Minute)
	a.set(nil, imported(1, at.Add(-2*time.Minute), "OLD", 1), imported(2, at, "H1", 1), grabbed(3, at, "H2", 2))
	if got := told(0); !slices.EqualFunc(got, both, slices.Equal) {
		t.Errorf("the first tick asked for %v, want %v: an import after the last full check", got, both)
	}
	if got := told(1); len(got) != 0 {
		t.Errorf("the next tick asked for %v, want nothing", got)
	}

	f.refuse = true
	a.set(nil, imported(4, at, "H2", 2))
	if got := told(2); len(got) != 1 {
		t.Errorf("a new import asked %d times, want once", len(got))
	}
	f.refuse = false
	if got := told(3); !slices.EqualFunc(got, both, slices.Equal) {
		t.Errorf("after a refusal the next tick asked for %v, want %v", got, both)
	}
	if got := told(4); len(got) != 0 {
		t.Errorf("once taken it was asked again: %v", got)
	}
}

// TestNoFullCheckYetAsksForNothing: the full check to come reads everything.
func TestNoFullCheckYetAsksForNothing(t *testing.T) {
	f, a := newFixture(t), newArrFake(t, sonarr4Wire)
	f.putCopy(sonarr1, 100, view.Judged{})
	a.set(nil, imported(1, t0.Add(-time.Hour), "H1", 1))
	f.tick(a, 0)
	if len(f.asked) != 0 {
		t.Errorf("asked for %v, want nothing", f.asked)
	}
}
