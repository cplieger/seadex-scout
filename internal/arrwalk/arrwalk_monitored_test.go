package arrwalk

import (
	"errors"
	"reflect"
	"testing"

	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/seadex-scout/internal/library"
)

// TestWalkReadsTheMonitoredSwitches: the walk keeps the arr's switch of each
// title, season and episode; a season keeps its own where the episode list
// could not be read.
func TestWalkReadsTheMonitoredSwitches(t *testing.T) {
	seasons := []sonarr.Season{{Number: 2, Monitored: true}, {Number: 0}, {Number: 1, Monitored: true}}
	fs := &fakeSonarr{
		series: []sonarr.Series{
			{ID: 1, Title: "On", Monitored: true, Seasons: seasons},
			{ID: 2, Title: "Off", Seasons: seasons},
			{ID: 3, Title: "Episodes unread", Monitored: true, Seasons: seasons},
		},
		episodes: map[int][]sonarr.Episode{1: {
			{Season: 1, Number: 2, Monitored: true}, {Season: 1, Number: 1, Monitored: true}, {Season: 2, Number: 1}, {Season: 0, Number: 4, Monitored: true},
		}},
		episodesErr: map[int]error{3: errors.New("503")},
	}
	fr := &fakeRadarr{movies: []radarr.Movie{{ID: 1, Title: "On", Monitored: true}, {ID: 2, Title: "Off"}}}
	snap, err := NewWalker(&Config{Sonarr: onePass{fs}, Radarr: fr, Logger: discardLogger()}).Walk(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []library.Monitored{
		{Title: true, Seasons: []int{1, 2}, Episodes: map[int][]int{0: {4}, 1: {1, 2}}},
		{Seasons: []int{1, 2}, Episodes: map[int][]int{}},
		{Title: true, Seasons: []int{1, 2}},
		{Title: true},
		{},
	}
	if len(snap.Items) != len(want) {
		t.Fatalf("the walk read %d titles, want %d", len(snap.Items), len(want))
	}
	for i := range want {
		if got := snap.Items[i].Monitored; got == nil || !reflect.DeepEqual(*got, want[i]) {
			t.Errorf("%s %q: monitored = %+v, want %+v", snap.Items[i].Arr, snap.Items[i].Title, got, want[i])
		}
	}
}
