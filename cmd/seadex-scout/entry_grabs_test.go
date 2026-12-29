package main

import (
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/wire"
)

// grabLine is what a grab of an entry's list says.
type grabLine struct {
	ID    string
	State wire.GrabState
}

// TestEntryGrabsFromTheArrsHistory: an entry read over the API lists every grab
// its arr knows of, however old, newest first, on Sonarr and on Radarr. While
// the arr does not answer, the list holds the last week's and says so.
func TestEntryGrabsFromTheArrsHistory(t *testing.T) {
	const day = 24 * time.Hour
	for _, tc := range []struct {
		arr, target string
		item        int
	}{
		{arr: fakeSonarr, target: "/api/entries/1", item: 1},
		{arr: fakeRadarr, target: "/api/entries/1001", item: 1001},
	} {
		t.Run(tc.arr, func(t *testing.T) {
			p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
			f := skipFixture()
			firstFullCheck(t, p, &f)
			owner := p.ownerSession(t, time.Now())
			now := p.clock.now()
			at := func(ago time.Duration, id int, event, download string) fakeHistory {
				return fakeHistory{Date: now.Add(-ago), Event: event, DownloadID: download, Title: "Release " + download, GUID: "guid-" + download, ID: id, Item: tc.item, Episode: tc.item*1000 + 1}
			}
			other := at(20*day, 90, "grabbed", "OTHER")
			other.Item = 2
			p.up.setReads(fakeSonarr, nil)
			p.up.setReads(fakeRadarr, nil)
			p.up.setReads(tc.arr, []fakeDownload{{ID: "SLOW", State: "downloading", Item: tc.item, Episodes: []int{tc.item*1000 + 1}, Size: 100, Left: 25}},
				at(400*day, 1, "grabbed", "OLD"), at(400*day-time.Hour, 2, "downloadFolderImported", "OLD"),
				at(30*day, 3, "grabbed", "LOST"),
				at(20*day, 4, "grabbed", "SLOW"),
				at(10*day, 5, "grabbed", "BAD"), at(10*day-time.Hour, 6, "downloadFailed", "BAD"),
				at(2*day, 7, "grabbed", "NEW"), at(2*day-time.Hour, 8, "downloadFolderImported", "NEW"),
				other)
			p.watchRound(t)
			read := func(t *testing.T) (lines []grabLine, unavailable bool) {
				t.Helper()
				var e wire.Entry
				p.readAPI(t, owner, tc.target, &e)
				if len(e.Grabs) != 1 || e.Grabs[0].Arr != wire.Arr(tc.arr) {
					t.Fatalf("grabs = %+v, want one list, %s's", e.Grabs, tc.arr)
				}
				for _, g := range e.Grabs[0].Records {
					lines = append(lines, grabLine{ID: g.Title, State: g.State})
				}
				return lines, e.Grabs[0].HistoryUnavailable
			}

			whole := []grabLine{
				{"Release NEW", wire.GrabImported},
				{"Release BAD", wire.GrabFailed},
				{"Release SLOW", wire.GrabDownloading},
				{"Release LOST", wire.GrabNotInQueue},
				{"Release OLD", wire.GrabImported},
			}
			if got, unavailable := read(t); !reflect.DeepEqual(got, whole) || unavailable {
				t.Errorf("the list = %+v (history unavailable %t), want %+v", got, unavailable, whole)
			}

			p.up.failItemHistory(tc.arr, http.StatusInternalServerError)
			week := []grabLine{{"Release NEW", wire.GrabImported}, {"release SLOW", wire.GrabDownloading}}
			if got, unavailable := read(t); !reflect.DeepEqual(got, week) || !unavailable {
				t.Errorf("with the history refused the list = %+v (history unavailable %t), want the week's %+v and unavailable", got, unavailable, week)
			}
		})
	}
}
