package match

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

func hiddenReason(res *Result, alID int, arr string) (HiddenReason, bool) {
	for _, h := range res.Hidden {
		if h.AniListID == alID && h.Arr == arr {
			return h.Reason, true
		}
	}
	return "", false
}

// TestMatchReportsWhyACopyIsHidden pins the hidden reasons: each
// in-library copy the matcher leaves
// out is reported with its reason and its arr item.
func TestMatchReportsWhyACopyIsHidden(t *testing.T) {
	for _, tc := range []struct {
		name            string
		specials        []int
		items           []library.Item
		hiddenArr       string
		want            HiddenReason
		hiddenArrID     int
		excludeSpecials bool
	}{
		{
			name: "a special with specials excluded", excludeSpecials: true, specials: []int{9},
			items:     []library.Item{radarrFilm(true), sonarrSeries(true)},
			hiddenArr: library.ArrSonarr, hiddenArrID: 7, want: HiddenSpecialsOff,
		},
		{
			name: "a series the film is placed on no unit of", specials: nil,
			items:     []library.Item{sonarrSeries(true)},
			hiddenArr: library.ArrSonarr, hiddenArrID: 7, want: HiddenNotPlacedInSeries,
		},
		{
			name: "a fileless film beside a judged special", specials: []int{9},
			items:     []library.Item{radarrFilm(false), sonarrSeries(true)},
			hiddenArr: library.ArrRadarr, hiddenArrID: 3, want: HiddenOtherCopyJudged,
		},
		{
			name: "a fileless special beside the judged film", specials: []int{9},
			items:     []library.Item{radarrFilm(false), sonarrSeries(false)},
			hiddenArr: library.ArrSonarr, hiddenArrID: 7, want: HiddenOtherCopyJudged,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap := &library.Snapshot{Items: tc.items}
			res := New(Config{AniList: &countingAniList{}, ExcludeSpecials: tc.excludeSpecials}).Match(t.Context(), []seadex.Entry{{AniListID: 1}}, snap, copiesIndex(placedFilm, tc.specials), Memo{})
			if len(res.Hidden) != 1 {
				t.Fatalf("Hidden = %+v, want one copy", res.Hidden)
			}
			h := res.Hidden[0]
			if h.AniListID != 1 || h.Arr != tc.hiddenArr || h.Reason != tc.want {
				t.Errorf("Hidden[0] = (%d, %q, %q), want (1, %q, %q)", h.AniListID, h.Arr, h.Reason, tc.hiddenArr, tc.want)
			}
			if h.Item == nil || h.Item.ArrID != tc.hiddenArrID {
				t.Errorf("Hidden[0].Item = %+v, want the %s item %d", h.Item, tc.hiddenArr, tc.hiddenArrID)
			}
		})
	}
}

func TestMatchHidesNoCopyBesideOneJudgedAlone(t *testing.T) {
	snap := &library.Snapshot{Items: []library.Item{radarrFilm(true)}}
	res := New(Config{AniList: &countingAniList{}}).Match(t.Context(), []seadex.Entry{{AniListID: 1}}, snap, copiesIndex(placedFilm, []int{9}), Memo{})
	if len(res.Hidden) != 0 {
		t.Errorf("Hidden = %+v, want none: the Sonarr copy is not in the library", res.Hidden)
	}
}

func TestWithExcludeSpecialsDecidesTheSpecialsPolicy(t *testing.T) {
	snap := &library.Snapshot{Items: []library.Item{radarrFilm(true), sonarrSeries(true)}}
	base := New(Config{AniList: &countingAniList{}})
	for _, on := range []bool{true, false} {
		res := base.WithExcludeSpecials(on).Match(t.Context(), []seadex.Entry{{AniListID: 1}}, snap, copiesIndex(placedFilm, []int{9}), Memo{})
		hidden := len(res.Hidden) == 1 && res.Hidden[0].Reason == HiddenSpecialsOff
		if hidden != on {
			t.Errorf("WithExcludeSpecials(%t): Hidden = %+v, want the special hidden for specials off: %t", on, res.Hidden, on)
		}
	}
	if res := base.Match(t.Context(), []seadex.Entry{{AniListID: 1}}, snap, copiesIndex(placedFilm, []int{9}), Memo{}); len(res.Hidden) != 0 {
		t.Errorf("the base matcher hid %+v after a copy changed its policy", res.Hidden)
	}
}
