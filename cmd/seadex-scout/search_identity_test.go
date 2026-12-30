package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestSearchStoresNoUpstreamCredential: Prowlarr answers Radarr's search for
// a curated movie once with a GUID and comments link on the tracker's host
// that carry a credential, once with no GUID beside its download link, which
// holds Prowlarr's key. Radarr grabs each result under the GUID and comments
// link it was served, and the arr watch records both grabs, yet the store
// file holds neither the credential nor Prowlarr's key.
func TestSearchStoresNoUpstreamCredential(t *testing.T) {
	t.Parallel()
	const credential = "sentinel-tracker-credential-61b0"
	const page = "https://nyaa.si/view/1001"
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true, keys: &sentinelKeys})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	p.up.setReads(fakeSonarr, nil)
	p.up.setReads(fakeRadarr, nil)
	p.watchRound(t)

	var servedGUIDs []string
	for i, result := range []struct{ guid, comments string }{
		{guid: "<guid>" + page + "?passkey=" + credential + "#" + credential + "</guid>", comments: page + "/" + credential},
		{comments: page},
	} {
		p.up.setProwlarrItems(`<item><title>Movie 1001 [` + bestGroup + `]</title>` + result.guid +
			`<comments>` + result.comments + `</comments><size>100</size>` +
			`<enclosure url="@ORIGIN@/1/download?apikey=@KEY@&amp;link=x" length="100" type="application/x-bittorrent"/>` +
			`<torznab:attr name="category" value="2000"/><torznab:attr name="seeders" value="5"/></item>`)
		served := p.feedItems(t, "t=movie&q=Movie+1001&cat=2000", sentinelKeys.feedKey)
		if len(served) != 1 {
			t.Fatalf("result %d is served as %+v, want one item", i, served)
		}
		if served[0].GUID != page || served[0].Comments != page {
			t.Errorf("result %d is served under guid %q and comments %q, want %s for both", i, served[0].GUID, served[0].Comments, page)
		}
		servedGUIDs = append(servedGUIDs, served[0].GUID)
		p.clock.advance(time.Minute)
		p.up.addHistory(fakeRadarr, fakeHistory{
			Date: p.clock.now(), Event: "grabbed", DownloadID: fmt.Sprintf("download-%d", i), Title: served[0].Title,
			GUID: served[0].GUID, InfoURL: served[0].Comments, Source: "InteractiveSearch", ID: 10 + i, Item: 1001,
		})
		p.watchRound(t)
	}

	stored := map[string]string{}
	for _, g := range p.grabs(t) {
		stored[g.DownloadID] = g.GUID
	}
	for i, guid := range servedGUIDs {
		id := fmt.Sprintf("download-%d", i)
		if got, ok := stored[id]; !ok || got != guid {
			t.Errorf("the grab record of %s holds guid %q (recorded %v), want the served %q", id, got, ok, guid)
		}
	}
	file := storeFile(t, p)
	for name, secret := range map[string]string{"tracker credential": credential, "Prowlarr key": sentinelKeys.prowlarrKey} {
		if strings.Contains(file, secret) {
			t.Errorf("the store file holds the %s", name)
		}
	}
}
