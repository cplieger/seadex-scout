package main

import (
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestAQuickCheckTakesATaggedReleaseOutOfSearchToo: a release SeaDex gives an
// excluded tag leaves the search with the RSS list, at the next quick check.
func TestAQuickCheckTakesATaggedReleaseOutOfSearchToo(t *testing.T) {
	t.Parallel()
	keys := sentinelKeys
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true, keys: &keys, feedExcludeTags: []string{"broken"}})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	curateNewer(t, p)
	p.up.setProwlarrItems(`<item><title>Movie 1001 [Newer]</title><guid>` + newerTracker + `</guid><comments>` + newerTracker + `</comments><size>100</size>` +
		`<enclosure url="@ORIGIN@/1/download?apikey=@KEY@&amp;link=x" length="100" type="application/x-bittorrent"/>` +
		`<torznab:attr name="category" value="2000"/><torznab:attr name="seeders" value="5"/></item>`)
	want := func(what string, n int) {
		t.Helper()
		searched, served := p.feedItems(t, "t=movie&q=Movie+1001&cat=2000", keys.feedKey), p.rssRead(t, keys.feedKey)
		count := func(items []rssItem) (n int) {
			for _, it := range items {
				if it.GUID == newerTracker {
					n++
				}
			}
			return n
		}
		if count(searched) != n || count(served) != n {
			t.Errorf("%s: the search answers %+v and the RSS list %+v, want %s %d times in each", what, searched, served, newerTracker, n)
		}
	}
	want("untagged", 1)
	p.clock.advance(time.Hour)
	p.up.editEntry(1001, p.clock.now(), func(e *seadex.Entry) { e.Torrents[0].Tags = []string{"Broken"} })
	p.clock.advance(time.Hour)
	if rep := p.run(t.Context(), passes.KindQuick); rep.Failed || len(rep.Skipped) != 0 {
		t.Fatalf("the quick check after the tag = %+v, want a clean pass", rep)
	}
	want("tagged", 0)
}
