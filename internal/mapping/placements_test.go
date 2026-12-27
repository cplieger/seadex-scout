package mapping

import (
	"slices"
	"testing"

	"github.com/cplieger/animap/mapread"
)

// withIDs is target t carrying the TVDB episode ids of its run's episodes.
func withIDs(t mapread.Target, ids ...int) mapread.Target {
	t.EpisodeIDs = ids
	return t
}

// listedRun is r with AniDB's episode ids for its episodes.
func listedRun(r mapread.Run, ids ...int) mapread.Run {
	r.AniDBEpisodeIDs = ids
	return r
}

// TestProject_placementsCarryTheTVDBEpisodeIDs pins the facts order
// translation reads: every TVDB episode an entry lands on in its series,
// season 0 included, in TheTVDB's aired numbering with animap's TVDB episode
// id, each aired episode once.
func TestProject_placementsCarryTheTVDBEpisodeIDs(t *testing.T) {
	const series = 970
	tests := []struct {
		name   string
		runs   []mapread.Run
		want   []Placement
		last   int
		listed bool
	}{
		{
			name: "a season run and a special",
			last: 3,
			runs: []mapread.Run{
				regular(1, 2, targets(withIDs(at(1, 5), 9105, 9106))),
				regular(3, 3, targets(withIDs(at(0, 2), 9002))),
			},
			want: []Placement{{Season: 0, Episode: 2, TVDBID: 9002}, {Season: 1, Episode: 5, TVDBID: 9105}, {Season: 1, Episode: 6, TVDBID: 9106}},
		},
		{
			// Bebop film 5's shape: several parts on one TVDB episode.
			name: "two episodes on one TVDB episode count once",
			last: 2,
			runs: []mapread.Run{
				regular(1, 1, targets(withIDs(at(0, 3), 360926))),
				regular(2, 2, targets(withIDs(at(0, 3), 360926))),
			},
			want: []Placement{{Season: 0, Episode: 3, TVDBID: 360926}},
		},
		{
			name: "a placement animap holds no id for keeps id 0",
			last: 2,
			runs: []mapread.Run{regular(1, 2, targets(at(2, 1)))},
			want: []Placement{{Season: 2, Episode: 1}, {Season: 2, Episode: 2}},
		},
		{
			// Landing nowhere is stated by a run AniDB lists.
			name:   "an episode landing nowhere adds none",
			last:   2,
			listed: true,
			runs: []mapread.Run{
				listedRun(regular(1, 1, targets(withIDs(at(1, 1), 9101))), 6001),
				listedRun(regular(2, 2, targets()), 6002),
			},
			want: []Placement{{Season: 1, Episode: 1, TVDBID: 9101}},
		},
		{
			// Where the unstated episode lands is unknown, so no placement set
			// is the entry's.
			name: "an unstated episode leaves none",
			last: 2,
			runs: []mapread.Run{
				regular(1, 1, targets(withIDs(at(1, 1), 9101))),
				regular(2, 2, nil),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := mapread.Anime{AniDBID: 60, Type: "TV", TVDBID: series, Last: mapread.Last{Regular: tt.last}, Episodes: tt.runs, EpisodesListed: tt.listed}
			e := mapread.Entry{AniListID: 61, Type: "TV", Parts: []mapread.Part{{AniDBID: 60, Kind: mapread.Regular}}}
			_, got := projected(t, encode(t, document([]mapread.Anime{a}, []mapread.Entry{e})))
			m := got[61].m
			if !slices.Equal(m.Placements, tt.want) {
				t.Errorf("Placements = %v, want %v", m.Placements, tt.want)
			}
			wantSeries := series
			if tt.want == nil {
				wantSeries = 0
			}
			if m.PlacementsTvdb != wantSeries {
				t.Errorf("PlacementsTvdb = %d, want %d", m.PlacementsTvdb, wantSeries)
			}
		})
	}
}

// TestIndex_MappingForDropsPlacementsOnAnotherSeries pins that placements
// belong to animap's series: an override naming another TVDB id loses them.
func TestIndex_MappingForDropsPlacementsOnAnotherSeries(t *testing.T) {
	facts := Mapping{Placements: []Placement{{Season: 1, Episode: 1, TVDBID: 9101}}, PlacementsTvdb: 970}
	for _, tc := range []struct {
		name string
		tvdb int
		want []Placement
	}{
		{name: "animap's series", tvdb: 970, want: facts.Placements},
		{name: "another series", tvdb: 971},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := Record{AniListID: 61, AniDBID: 60, TvdbID: tc.tvdb, SeasonKind: SeasonPresent, SeasonTvdb: 1}
			idx := NewIndex(Source{Records: []Record{rec}, Mappings: map[int]Mapping{60: facts}})
			got, _ := idx.MappingFor(&rec)
			if !slices.Equal(got.Placements, tc.want) {
				t.Errorf("Placements = %v, want %v", got.Placements, tc.want)
			}
		})
	}
}
