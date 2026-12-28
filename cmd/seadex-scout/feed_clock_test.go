package main

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// rssItem is what an arr keeps of a served RSS item when it grabs it.
type rssItem struct {
	Title    string `xml:"title"`
	GUID     string `xml:"guid"`
	Comments string `xml:"comments"`
}

// rssRead is Radarr's RSS sync of the Nyaa feed with key: the items it
// is served.
func (p *passHarness) rssRead(t *testing.T, key string) []rssItem {
	t.Helper()
	return p.feedItems(t, "t=search&cat=2000&extended=1&offset=0&limit=100", key)
}

// feedItems is one Radarr read of the Nyaa feed with query and key: the
// items it is served.
func (p *passHarness) feedItems(t *testing.T, query, key string) []rssItem {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet,
		"http://192.0.2.10:9118/nyaa/api?"+query+"&apikey="+url.QueryEscape(key), nil)
	p.c.server.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("Radarr's read %s = %d %s, want 200", query, w.Code, w.Body)
	}
	var rss struct {
		Items []rssItem `xml:"channel>item"`
	}
	if err := xml.Unmarshal(w.Body.Bytes(), &rss); err != nil {
		t.Fatalf("Radarr's read %s does not decode: %v\n%s", query, err, w.Body)
	}
	return rss.Items
}

// newerTracker is the tracker page of the release curateNewer makes movie
// 1001's best.
const newerTracker = "https://nyaa.si/view/9001"

// curateNewer has SeaDex curate a new best for movie 1001 an hour on, and
// runs the quick check that puts it in the feed another hour on.
func curateNewer(t *testing.T, p *passHarness) {
	t.Helper()
	p.clock.advance(time.Hour)
	p.up.editEntry(1001, p.clock.now(), func(e *seadex.Entry) {
		b := &e.Torrents[0]
		b.ReleaseGroup, b.URL, b.Files[0].Name = "Newer", newerTracker, "Movie 1001 [Newer].mkv"
	})
	p.clock.advance(time.Hour)
	if rep := p.run(t.Context(), passes.KindQuick); rep.Failed || len(rep.Skipped) != 0 {
		t.Fatalf("the quick check after the curation = %+v, want a clean pass", rep)
	}
}

// TestFeedAgesOnTheDaemonClock reads the feed on the daemon's clock, which
// stamps an item when a check publishes it: the item is served from then
// until 14 days after it, however far the wall clock is.
func TestFeedAgesOnTheDaemonClock(t *testing.T) {
	keys := harnessKeys
	keys.feedKey = "test-key"
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true, keys: &keys})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	curateNewer(t, p)
	published := p.clock.now()

	served := func() bool {
		t.Helper()
		return slices.ContainsFunc(p.rssRead(t, keys.feedKey), func(it rssItem) bool {
			return it.GUID == newerTracker && it.Comments == seadex.EntryURL(1001)
		})
	}
	if !served() {
		t.Errorf("the RSS read at the publish's time does not serve the published release %s", newerTracker)
	}
	p.clock.advance(published.Add(14*24*time.Hour - time.Hour).Sub(p.clock.now()))
	if !served() {
		t.Errorf("the RSS read 13 days 23 hours after the publish does not serve %s", newerTracker)
	}
	p.clock.advance(2 * time.Hour)
	if served() {
		t.Errorf("the RSS read 14 days 1 hour after the publish still serves %s", newerTracker)
	}
}
