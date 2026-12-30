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

// TestAnEntryReadAsksNoArr: the entry lists the last week's grabs as the app
// knows them, and only the call for its grabs sends its arr a request.
func TestAnEntryReadAsksNoArr(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	owner := p.ownerSession(t, time.Now())
	p.up.setReads(fakeSonarr, nil, fakeHistory{Date: p.clock.now(), Event: "grabbed", DownloadID: "NEW", Title: "Release NEW", ID: 1, Item: 1, Episode: 1001})
	p.up.setReads(fakeRadarr, nil)
	p.watchRound(t)
	calls := func() int { return p.up.fakeCalls(fakeSonarr) + p.up.fakeCalls(fakeRadarr) }
	before := calls()
	var e wire.Entry
	p.readAPI(t, owner, "/api/entries/1", &e)
	if sent := calls() - before; sent != 0 {
		t.Errorf("reading the entry sent the arrs %d requests, want none", sent)
	}
	if len(e.Grabs) != 1 || len(e.Grabs[0].Records) != 1 || e.Grabs[0].Records[0].Title != "Release NEW" {
		t.Errorf("the entry's grabs = %+v, want the week's one", e.Grabs)
	}
	var g wire.EntryGrabs
	p.readAPI(t, owner, "/api/entries/1/grabs", &g)
	if calls() == before {
		t.Error("reading the entry's grabs asked no arr")
	}
}

// TestEntryGrabsFromTheArrsHistory: an entry's grabs read over the API are every
// one its arr knows of, however old, newest first, on Sonarr and on Radarr. While
// the arr does not answer, the list holds the last week's and says so.
func TestEntryGrabsFromTheArrsHistory(t *testing.T) {
	t.Parallel()
	const day = 24 * time.Hour
	for _, tc := range []struct {
		arr, target string
		item        int
	}{
		{arr: fakeSonarr, target: "/api/entries/1/grabs", item: 1},
		{arr: fakeRadarr, target: "/api/entries/1001/grabs", item: 1001},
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
				var e wire.EntryGrabs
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
