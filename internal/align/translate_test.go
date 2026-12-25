package align_test

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/align"
	"github.com/cplieger/seadex-scout/internal/mapping"
)

// orderFixture is testdata/orders.json: each series' episodes in one order
// and each entry's aired placements, as [season, episode, TVDB episode id].
type orderFixture struct {
	Series  map[string][][3]int `json:"series"`
	Entries map[string][][3]int `json:"entries"`
}

func loadOrders(t *testing.T) orderFixture {
	t.Helper()
	data, err := os.ReadFile("testdata/orders.json")
	if err != nil {
		t.Fatal(err)
	}
	var f orderFixture
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f orderFixture) listing(t *testing.T, name string) []align.SeriesEpisode {
	t.Helper()
	rows, ok := f.Series[name]
	if !ok {
		t.Fatalf("no series %q in testdata/orders.json", name)
	}
	out := make([]align.SeriesEpisode, len(rows))
	for i, r := range rows {
		out[i] = align.SeriesEpisode{Season: r[0], Episode: r[1], TVDBID: r[2]}
	}
	return out
}

func (f orderFixture) placements(t *testing.T, anilist string) []mapping.Placement {
	t.Helper()
	rows, ok := f.Entries[anilist]
	if !ok {
		t.Fatalf("no entry %q in testdata/orders.json", anilist)
	}
	out := make([]mapping.Placement, len(rows))
	for i, r := range rows {
		out[i] = mapping.Placement{Season: r[0], Episode: r[1], TVDBID: r[2]}
	}
	return out
}

// run is episodes first to last of season, as pairs.
func run(season, first, last int) []align.Pair {
	var out []align.Pair
	for ep := first; ep <= last; ep++ {
		out = append(out, align.Pair{Season: season, Episode: ep})
	}
	return out
}

// wholeSeasons is every episode the listing has in each of seasons.
func wholeSeasons(listed []align.SeriesEpisode, seasons ...int) []align.Pair {
	var out []align.Pair
	for _, ep := range listed {
		if slices.Contains(seasons, ep.Season) {
			out = append(out, align.Pair{Season: ep.Season, Episode: ep.Episode})
		}
	}
	slices.SortFunc(out, comparePairs)
	return out
}

func comparePairs(a, b align.Pair) int {
	if a.Season != b.Season {
		return a.Season - b.Season
	}
	return a.Episode - b.Episode
}

func TestTranslateOrder(t *testing.T) {
	f := loadOrders(t)
	book := f.listing(t, "monogatari-book")
	tests := []struct {
		name       string
		series     string
		entry      string
		wantPairs  []align.Pair
		wantKind   align.ScopeKind
		wantSeason int
		wantNumber align.Numbering
		wantFound  int
		wantTotal  int
	}{
		{
			// Book S1 lists 16 episodes, so 12 of them stay an episode set.
			name: "Monogatari 5081 aired S1E1-12 is Book S1E1-12", series: "monogatari-book", entry: "5081",
			wantPairs: run(1, 1, 12), wantKind: align.ScopeEpisodes, wantNumber: align.NumberingSame,
			wantFound: 12, wantTotal: 12,
		},
		{
			name: "Monogatari 11597 aired S2 is the whole of Book S3", series: "monogatari-book", entry: "11597",
			wantPairs: run(3, 1, 11), wantKind: align.ScopeSeason, wantSeason: 3, wantNumber: align.NumberingDiffers,
			wantFound: 11, wantTotal: 11,
		},
		{
			name: "Monogatari 15689 aired S0E3-6 is the whole of Book S4", series: "monogatari-book", entry: "15689",
			wantPairs: run(4, 1, 4), wantKind: align.ScopeSeason, wantSeason: 4, wantNumber: align.NumberingDiffers,
			wantFound: 4, wantTotal: 4,
		},
		{
			name: "Monogatari 17074 is Book S5, S6, S8, S9 and S10, not adjacent", series: "monogatari-book", entry: "17074",
			wantPairs: wholeSeasons(book, 5, 6, 8, 9, 10), wantKind: align.ScopeEpisodes, wantNumber: align.NumberingDiffers,
			wantFound: 26, wantTotal: 26,
		},
		{
			name: "Monogatari 173533 spans four Book seasons", series: "monogatari-book", entry: "173533",
			wantPairs: slices.Concat(run(15, 1, 1), run(16, 2, 3), run(17, 1, 5), run(18, 1, 6)),
			wantKind:  align.ScopeEpisodes, wantNumber: align.NumberingDiffers, wantFound: 14, wantTotal: 14,
		},
		{
			name: "Monogatari 21745 aired S5 is Book S13E13-19", series: "monogatari-book", entry: "21745",
			wantPairs: run(13, 13, 19), wantKind: align.ScopeEpisodes, wantNumber: align.NumberingDiffers,
			wantFound: 7, wantTotal: 7,
		},
		{
			// The DVD order reorders episodes inside season 1; the sets are equal.
			name: "Cowboy Bebop 1 with Sonarr's ids is the whole of DVD S1", series: "bebop-dvd", entry: "1",
			wantPairs: run(1, 1, 26), wantKind: align.ScopeSeason, wantSeason: 1, wantNumber: align.NumberingSame,
			wantFound: 26, wantTotal: 26,
		},
		{
			// Six AniDB parts land on one TVDB episode, which counts once.
			name: "Cowboy Bebop 5 aired S0E3 is DVD S0E2", series: "bebop-dvd", entry: "5",
			wantPairs: run(0, 2, 2), wantKind: align.ScopeEpisodes, wantNumber: align.NumberingDiffers,
			wantFound: 1, wantTotal: 1,
		},
		{
			name: "an aired-order series keeps the aired season", series: "bebop-aired", entry: "1",
			wantPairs: run(1, 1, 26), wantKind: align.ScopeSeason, wantSeason: 1, wantNumber: align.NumberingSame,
			wantFound: 26, wantTotal: 26,
		},
		{
			name: "an aired-order series keeps the aired episodes", series: "monogatari-aired", entry: "5081",
			wantPairs: run(1, 1, 12), wantKind: align.ScopeEpisodes, wantNumber: align.NumberingSame,
			wantFound: 12, wantTotal: 12,
		},
		{
			name: "an aired-order series keeps a whole aired season", series: "monogatari-aired", entry: "11597",
			wantPairs: run(2, 1, 11), wantKind: align.ScopeSeason, wantSeason: 2, wantNumber: align.NumberingSame,
			wantFound: 11, wantTotal: 11,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := align.TranslateOrder(f.listing(t, tt.series), f.placements(t, tt.entry))
			if got.Cause != align.Placed {
				t.Errorf("Cause = %v, want placed", got.Cause)
			}
			if !slices.Equal(got.Pairs, tt.wantPairs) {
				t.Errorf("Pairs = %v, want %v", got.Pairs, tt.wantPairs)
			}
			if got.Kind != tt.wantKind || got.Season != tt.wantSeason {
				t.Errorf("scope = %v season %d, want %v season %d", got.Kind, got.Season, tt.wantKind, tt.wantSeason)
			}
			if got.Numbering != tt.wantNumber {
				t.Errorf("Numbering = %v, want %v", got.Numbering, tt.wantNumber)
			}
			if got.Found != tt.wantFound || got.Total != tt.wantTotal {
				t.Errorf("found %d of %d, want %d of %d", got.Found, got.Total, tt.wantFound, tt.wantTotal)
			}
		})
	}
}

func TestTranslateOrderCauses(t *testing.T) {
	f := loadOrders(t)
	missingID := f.placements(t, "4382")
	missingID[3].TVDBID = 0
	unknownID := append(f.placements(t, "5081"), mapping.Placement{Season: 1, Episode: 13, TVDBID: 1})
	tests := []struct {
		name      string
		listed    []align.SeriesEpisode
		placed    []mapping.Placement
		wantCause align.PlaceCause
		wantFound int
		wantTotal int
	}{
		{
			name:   "an entry placed on no episode of the series is not placed",
			listed: f.listing(t, "monogatari-book"), placed: nil,
			wantCause: align.NotPlaced,
		},
		{
			// It outranks the Sonarr ids being 0 on every listed episode.
			name:   "a placement with no TVDB episode id in animap",
			listed: f.listing(t, "haruhi-2009-no-ids"), placed: missingID,
			wantCause: align.OrderNoMappingID, wantFound: 0, wantTotal: 28,
		},
		{
			name:   "Cowboy Bebop 1 before Sonarr has the ids",
			listed: f.listing(t, "bebop-dvd-no-ids"), placed: f.placements(t, "1"),
			wantCause: align.OrderNoSonarrID, wantFound: 0, wantTotal: 26,
		},
		{
			name:   "Haruhi 4382 before Sonarr has the ids",
			listed: f.listing(t, "haruhi-2009-no-ids"), placed: f.placements(t, "4382"),
			wantCause: align.OrderNoSonarrID, wantFound: 0, wantTotal: 28,
		},
		{
			// TheTVDB built the 2009 order from new episode records.
			name:   "Haruhi 4382 against the 2009 order's own ids",
			listed: f.listing(t, "haruhi-2009"), placed: f.placements(t, "4382"),
			wantCause: align.OrderNotInOrder, wantFound: 0, wantTotal: 28,
		},
		{
			name:   "one id the order lacks leaves the rest unplaced",
			listed: f.listing(t, "monogatari-book"), placed: unknownID,
			wantCause: align.OrderNotInOrder, wantFound: 12, wantTotal: 13,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := align.TranslateOrder(tt.listed, tt.placed)
			if got.Cause != tt.wantCause {
				t.Errorf("Cause = %v, want %v", got.Cause, tt.wantCause)
			}
			if got.Pairs != nil || got.Numbering != align.NumberingNone {
				t.Errorf("an unplaced copy got pairs %v numbering %v, want none", got.Pairs, got.Numbering)
			}
			if got.Found != tt.wantFound || got.Total != tt.wantTotal {
				t.Errorf("found %d of %d, want %d of %d", got.Found, got.Total, tt.wantFound, tt.wantTotal)
			}
		})
	}
}

func TestPlaceCauseNames(t *testing.T) {
	want := map[align.PlaceCause]string{
		align.Placed:           "",
		align.NotPlaced:        "not_placed",
		align.OrderNoMappingID: "map_lacks_episode",
		align.OrderNoSonarrID:  "sonarr_lacks_episode",
		align.OrderNotInOrder:  "not_in_episode_order",
	}
	for cause, name := range want {
		if got := cause.String(); got != name {
			t.Errorf("PlaceCause(%d).String() = %q, want %q", int(cause), got, name)
		}
	}
	numbering := map[align.Numbering]string{align.NumberingNone: "", align.NumberingSame: "same", align.NumberingDiffers: "differs"}
	for n, name := range numbering {
		if got := n.String(); got != name {
			t.Errorf("Numbering(%d).String() = %q, want %q", int(n), got, name)
		}
	}
}
