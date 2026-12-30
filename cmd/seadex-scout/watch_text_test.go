package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestWatchShowsArrTextThroughTheRule: Radarr's queue lists a grabbed
// release with a status line quoting the AnimeBytes passkey in a tracker
// link and bare, beside Sonarr's and Radarr's keys, and its history then
// ends the download failed with a message quoting them the same way. The
// activity log shows both through the arr text rule: the grab's step message
// after the queue read and its end message after the history read are those
// lines redacted, and the store holds no byte of any of the three secrets.
func TestWatchShowsArrTextThroughTheRule(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true, keys: &sentinelKeys})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	p.up.setReads(fakeSonarr, nil)
	p.up.setReads(fakeRadarr, nil)
	p.watchRound(t)

	quote := quotingSecrets(sentinelKeys.abPasskey)
	const redacted = "Indexer failed: https://tracker.example… passkey [redacted], radarr [redacted]"
	owner := p.ownerSession(t, time.Now())
	grab := func() *wire.GrabRecord {
		t.Helper()
		var log wire.Activity
		p.readAPI(t, owner, "/api/activity?kind=grab", &log)
		if len(log.Items) != 1 || log.Items[0].Grab == nil {
			t.Fatalf("the activity log's grabs = %+v, want the one of dl-1", log.Items)
		}
		return log.Items[0].Grab
	}
	p.clock.advance(time.Minute)
	p.up.setReads(fakeRadarr, []fakeDownload{{ID: "dl-1", State: "importBlocked", Item: 1001, Size: 100, Left: 0, Messages: []string{"Queue line: " + quote}}},
		fakeHistory{Date: p.clock.now(), Event: "grabbed", DownloadID: "dl-1", Title: "Movie 1001", GUID: "https://nyaa.si/view/1001", Source: "Rss", ID: 1, Item: 1001})
	p.watchRound(t)
	if got, want := grab().StepMessage, []string{"Queue line: " + redacted}; !slices.Equal(got, want) {
		t.Errorf("after the queue read the grab's step message = %q, want %q", got, want)
	}
	p.clock.advance(time.Minute)
	p.up.listQueue(fakeRadarr)
	p.up.addHistory(fakeRadarr, fakeHistory{Date: p.clock.now(), Event: "downloadFailed", DownloadID: "dl-1", Title: "Movie 1001", Message: "History end: " + quote, ID: 2, Item: 1001})
	p.watchRound(t)
	if got, want := grab().Message, "History end: "+redacted; got != want {
		t.Errorf("after the history read the grab's end message = %q, want %q", got, want)
	}

	stored := storeFile(t, p)
	for name, secret := range map[string]string{"AnimeBytes passkey": sentinelKeys.abPasskey, "Sonarr key": sentinelKeys.sonarrKey, "Radarr key": sentinelKeys.radarrKey} {
		if strings.Contains(stored, secret) {
			t.Errorf("the store file holds the %s", name)
		}
	}
}
