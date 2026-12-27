package finding

import (
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/compare"
)

// The "Most actionable" order: newer revisions
// first, then better releases, each by size change descending with an unknown
// change last, then by identity.
func TestCompareActionable(t *testing.T) {
	upgrade := func(id int, status compare.Status, release, current int64) compare.Finding {
		return compare.Finding{AniListID: id, Arr: "sonarr", Status: status, ReleaseBytes: release, CurrentBytes: current}
	}
	revision := upgrade(1, compare.StatusNewerRevision, 0, 0)
	smallGrowth := upgrade(2, compare.StatusBetter, 12, 10)
	bigGrowth := upgrade(3, compare.StatusBetter, 50, 10)
	shrink := upgrade(4, compare.StatusBetter, 5, 10)
	unknownCurrent := upgrade(5, compare.StatusBetter, 50, 0)
	unknownRelease := upgrade(6, compare.StatusBetter, 0, 10)
	tieLow := upgrade(7, compare.StatusBetter, 20, 10)
	tieHigh := upgrade(8, compare.StatusBetter, 20, 10)
	if Identity(&tieLow) > Identity(&tieHigh) {
		tieLow, tieHigh = tieHigh, tieLow
	}
	if Identity(&unknownCurrent) > Identity(&unknownRelease) {
		unknownCurrent, unknownRelease = unknownRelease, unknownCurrent
	}
	want := []compare.Finding{revision, bigGrowth, tieLow, tieHigh, smallGrowth, shrink, unknownCurrent, unknownRelease}

	for _, tc := range []struct {
		name  string
		order []int
	}{
		{name: "given in order", order: []int{0, 1, 2, 3, 4, 5, 6, 7}},
		{name: "given reversed", order: []int{7, 6, 5, 4, 3, 2, 1, 0}},
		{name: "given shuffled", order: []int{4, 0, 6, 2, 7, 1, 5, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := make([]compare.Finding, 0, len(want))
			for _, i := range tc.order {
				got = append(got, want[i])
			}
			slices.SortFunc(got, func(a, b compare.Finding) int { return CompareActionable(&a, &b) })
			for i := range want {
				if got[i].AniListID != want[i].AniListID {
					t.Errorf("rank %d = AniList %d, want %d (whole order %v)", i+1, got[i].AniListID, want[i].AniListID, ids(got))
				}
			}
		})
	}
}

func TestCompareActionableIsZeroOnlyForOneIdentity(t *testing.T) {
	a := compare.Finding{AniListID: 1, Arr: "sonarr", Status: compare.StatusBetter, InfoHash: strings.Repeat("a", 40)}
	b := a
	if got := CompareActionable(&a, &b); got != 0 {
		t.Errorf("CompareActionable(same finding) = %d, want 0", got)
	}
	b.InfoHash = strings.Repeat("b", 40)
	if CompareActionable(&a, &b) == 0 || CompareActionable(&a, &b) != -CompareActionable(&b, &a) {
		t.Errorf("CompareActionable over two identities = %d and %d, want opposite non-zero signs",
			CompareActionable(&a, &b), CompareActionable(&b, &a))
	}
}

func ids(fs []compare.Finding) []int {
	out := make([]int, 0, len(fs))
	for i := range fs {
		out = append(out, fs[i].AniListID)
	}
	return out
}
