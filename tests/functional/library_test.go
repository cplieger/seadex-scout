//go:build functional

package functional

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/seadex-scout/internal/fakeup"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// libraryEntry is one AniList entry of the Overview fixture: Sonarr series
// id-100 holds one episode file of group (none when empty), and SeaDex
// lists the entry with best as its best and alt as an alternative, or not
// at all when best is empty.
type libraryEntry struct {
	best, alt, group string
	id               int
	incomplete       bool
}

// overviewEntries hold a judged copy of most of the shapes the Overview
// counts, and specialEntry, whose copy is series 102's special and turns
// hidden once specials are excluded.
var overviewEntries = []libraryEntry{
	{id: 101, group: otherGroup, best: bestGroup},
	{id: 102, group: bestGroup, best: bestGroup},
	{id: 103, group: "Alt", best: bestGroup, alt: "Alt"},
	{id: 104, group: otherGroup},
	{id: 105, group: otherGroup, best: bestGroup, incomplete: true},
	{id: 106, best: bestGroup},
	{id: 109, group: otherGroup, best: bestGroup},
	{id: 110, group: otherGroup, best: bestGroup, incomplete: true},
}

const (
	specialEntry   = 107
	addedEntry     = 108
	ignoredEntry   = 105
	dismissedEntry = 109
)

func showTitle(id int) string { return fmt.Sprintf("Show %d", id) }

func episodeFile(id int, group string) string {
	if group == "" {
		return fmt.Sprintf("%s - 01.mkv", showTitle(id))
	}
	return fmt.Sprintf("%s - 01 [%s].mkv", showTitle(id), group)
}

// serveOverviewLibrary serves entries and the special to the fakes, each
// SeaDex entry updated at updated.
func (u *upstream) serveOverviewLibrary(t *testing.T, entries []libraryEntry, updated time.Time) {
	t.Helper()
	var (
		seadex []fakeup.SeaDexEntry
		media  []fakeup.AniListMedia
		series []fakeup.Series
		doc    mapread.Document
	)
	torrent := func(id int, group string, best bool) fakeup.SeaDexTorrent {
		return fakeup.SeaDexTorrent{
			ReleaseGroup: group, Tracker: "Nyaa", IsBest: best,
			InfoHash: fmt.Sprintf("%040x", id*1000+len(group)), URL: fmt.Sprintf("https://nyaa.si/view/%d%s", id, group),
			Files: []fakeup.SeaDexFile{{Name: episodeFile(id, group), Length: gib}},
		}
	}
	for _, e := range entries {
		media = append(media, fakeup.AniListMedia{ID: e.id, Romaji: showTitle(e.id), Format: "TV", Year: 2020})
		files := []fakeup.ArrFile{{Path: showTitle(e.id) + "/" + episodeFile(e.id, e.group), Group: e.group, Season: 1, Episodes: []int{1}, Size: gib}}
		if e.id == 102 {
			files = append(files, fakeup.ArrFile{Path: showTitle(e.id) + "/" + showTitle(e.id) + " - S00E01 [Best].mkv", Group: bestGroup, Episodes: []int{1}, Size: gib})
		}
		series = append(series, fakeup.Series{ID: e.id - 100, Title: showTitle(e.id), TVDBID: e.id * 100, Year: 2020, Files: files})
		doc.Anime = append(doc.Anime, mapread.Anime{
			AniDBID: e.id, TVDBID: e.id * 100, Last: mapread.Last{Regular: 1},
			Episodes: []mapread.Run{{Kind: mapread.Regular, Start: 1, End: 1}},
		})
		doc.Entries = append(doc.Entries, mapread.Entry{AniListID: e.id, Parts: []mapread.Part{{AniDBID: e.id, Kind: mapread.Regular}}})
		if e.best == "" {
			continue
		}
		s := fakeup.SeaDexEntry{AniListID: e.id, Updated: updated, Incomplete: e.incomplete, Torrents: []fakeup.SeaDexTorrent{torrent(e.id, e.best, true)}}
		if e.alt != "" {
			s.Torrents = append(s.Torrents, torrent(e.id, e.alt, false))
		}
		seadex = append(seadex, s)
	}
	media = append(media, fakeup.AniListMedia{ID: specialEntry, Romaji: "Show 102 Special", Format: "SPECIAL", Year: 2020})
	seadex = append(seadex, fakeup.SeaDexEntry{AniListID: specialEntry, Updated: updated, Torrents: []fakeup.SeaDexTorrent{{
		ReleaseGroup: bestGroup, Tracker: "Nyaa", IsBest: true, InfoHash: fmt.Sprintf("%040x", specialEntry), URL: "https://nyaa.si/view/107",
		Files: []fakeup.SeaDexFile{{Name: showTitle(102) + " - S00E01 [Best].mkv", Length: gib}},
	}}})
	doc.Anime = append(doc.Anime, mapread.Anime{
		AniDBID: specialEntry, TVDBID: 102 * 100, Last: mapread.Last{Regular: 1},
		Episodes: []mapread.Run{{Kind: mapread.Regular, Start: 1, End: 1, TVDB: &[]mapread.Target{{Season: 0, Episode: 1}}}},
	})
	doc.Entries = append(doc.Entries, mapread.Entry{AniListID: specialEntry, Parts: []mapread.Part{{AniDBID: specialEntry, Kind: mapread.Regular}}})
	slices.SortFunc(doc.Anime, func(a, b mapread.Anime) int { return a.AniDBID - b.AniDBID })
	slices.SortFunc(doc.Entries, func(a, b mapread.Entry) int { return a.AniListID - b.AniListID })
	err := errors.Join(
		u.SeaDex.Set(fakeup.SeaDexState{Entries: seadex}),
		u.AniList.Set(fakeup.AniListState{Media: media}),
		u.Animap.Set(fakeup.AnimapState{Document: &doc}),
		u.Sonarr.Set(fakeup.SonarrState{APIKey: sonarrKey, Series: series}),
	)
	if err != nil {
		t.Fatal(err)
	}
}

// libraryRead is the part of a library.get page these cases read.
type libraryRead struct {
	Items []wire.LibraryCopy `json:"items"`
	Total int64              `json:"total"`
	Seq   int64              `json:"seq"`
}

// countsRead is a library.counts answer with its facets keyed by code.
type countsRead struct {
	Facets  map[string]map[string]int64 `json:"facets"`
	Total   int64                       `json:"total"`
	Matched int64                       `json:"matched"`
}

func (b *browser) library(t *testing.T, query string) libraryRead {
	t.Helper()
	resp, body := b.send(t, http.MethodGet, "/api/v1/library?"+query, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/library?%s = %d %s", query, resp.StatusCode, body)
	}
	return decodeAs[libraryRead](t, "library.get", body)
}

func (b *browser) counts(t *testing.T, query string) countsRead {
	t.Helper()
	resp, body := b.send(t, http.MethodGet, "/api/v1/library/counts?"+query, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/library/counts?%s = %d %s", query, resp.StatusCode, body)
	}
	return decodeAs[countsRead](t, "library.counts", body)
}

// fullCheck runs `poll --full` against s's daemon and waits for its pass.
func (s *authSite) fullCheck(t *testing.T) {
	t.Helper()
	n := len(s.d.logs.all(func(r logRecord) bool { return r.msg() == "pass finished" && r.str("kind") == string(passes.KindFull) }))
	pollFull(t, s.dir)
	s.d.waitPass(t, passes.KindFull, n+1)
}

// overviewItem is one Overview count: the value the screen shows, read from
// library.counts as the screen reads it, and the Library query its link
// opens, in the API's repeated-parameter form.
type overviewItem struct {
	name  string
	query string
	shows int64
}

func sumOf(m map[string]int64, keys ...string) int64 {
	var n int64
	for _, k := range keys {
		n += m[k]
	}
	return n
}

// overviewItems are S3's items over the unfiltered counts all, the
// seen=new counts fresh, and the Hidden or kept group's own counts.
func overviewItems(all, fresh, hiddenOrKept countsRead) []overviewItem {
	groups := []string{"upgrade", "manual", "maybe", "withheld"}
	items := []overviewItem{
		{name: "Not aligned tile", query: "need=any", shows: sumOf(all.Facets["need"], groups...)},
		{name: "New to check", query: "need=manual&need=maybe&need=withheld&seen=new", shows: sumOf(fresh.Facets["need"], "manual", "maybe", "withheld")},
		{name: "Hidden or kept", query: "seen=hidden&seen=kept&hidden=1", shows: hiddenOrKept.Matched},
		{name: "the share bar's copy count", query: "", shows: all.Total},
	}
	for _, g := range groups {
		items = append(items,
			overviewItem{name: g + " tile", query: "need=" + g, shows: all.Facets["need"][g]},
			overviewItem{name: g + " tile's new badge", query: "need=" + g + "&seen=new", shows: fresh.Facets["need"][g]})
	}
	for _, g := range []string{"resolved", "verdict", "cleared", "added"} {
		items = append(items, overviewItem{name: g + " Since group", query: "seen=" + g, shows: all.Facets["seen"][g]})
	}
	for _, v := range slices.Sorted(maps.Keys(all.Facets["verdict"])) {
		items = append(items, overviewItem{name: v + " legend chip", query: "verdict=" + v, shows: all.Facets["verdict"][v]})
	}
	return items
}

// TestLibraryCountsMatchTheirLinks: over the built binary, every facet of
// library.counts and every Overview item's count equals library.get's total
// at the query that count describes.
func TestLibraryCountsMatchTheirLinks(t *testing.T) {
	u := startUpstream(t)
	u.serveOverviewLibrary(t, overviewEntries, time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC))
	site := startAuthSiteOver(t, u, mfaIdP(t), "SONARR_API_KEY="+sonarrKey)
	owner := site.setUp(t)
	public := strings.TrimPrefix(site.public, "https://")
	owner.savePart(t, public, "connections", wire.ConnectionsSave{Sonarr: wire.ArrConnectionSave{URL: u.Sonarr.URL(), Enabled: true}})
	site.fullCheck(t)

	mark := owner.library(t, "limit=1").Seq
	if resp, body := owner.product(t, http.MethodPut, "/api/v1/me/last-seen", mustJSON(t, wire.LastSeenSet{Seq: wire.StoreSeq(mark)})); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/v1/me/last-seen = %d %s", resp.StatusCode, body)
	}

	// After the mark: 101 now holds the best, 102 gets a newer best, 108
	// joins, specials are excluded and 105 is ignored.
	after := slices.Clone(overviewEntries)
	after[0].group = bestGroup
	after[1].best = newBestGroup
	after = append(after, libraryEntry{id: addedEntry, group: otherGroup, best: bestGroup})
	u.serveOverviewLibrary(t, after, time.Now())
	owner.savePart(t, public, "filters", wire.FiltersSettings{
		ExcludeTags: map[string][]string{}, ArrTagsInclude: []string{}, ArrTagsExclude: []string{},
		Ignore: []wire.SafeInt{ignoredEntry}, ExcludeSpecials: true,
	})
	site.fullCheck(t)

	var dismissed *wire.LibraryCopy
	for _, c := range owner.library(t, "need=upgrade&limit=200").Items {
		if c.ALID == dismissedEntry {
			dismissed = &c
		}
	}
	if dismissed == nil {
		t.Fatalf("entry %d's copy is not an upgrade to dismiss", dismissedEntry)
	}
	path := fmt.Sprintf("/api/v1/triage/dismissals/%d/%s", dismissed.ALID, dismissed.Arr)
	if resp, body := owner.product(t, http.MethodPut, path, mustJSON(t, wire.DismissalSet{ReleaseKey: wire.ReleaseKey(dismissed.ReleaseKey)})); resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT %s = %d %s", path, resp.StatusCode, body)
	}

	all := owner.counts(t, "")
	fresh := owner.counts(t, "seen=new")
	for _, f := range []struct{ group, value string }{
		{"need", "upgrade"},
		{"need", "manual"},
		{"need", "maybe"},
		{"seen", "resolved"},
		{"seen", "added"},
		{"hidden", "1"},
		{"ignored", "1"},
		{"dismissed", "1"},
	} {
		if all.Facets[f.group][f.value] == 0 {
			t.Errorf("the fixture holds no copy at %s=%s: %v", f.group, f.value, all.Facets[f.group])
		}
	}
	if fresh.Matched == 0 {
		t.Error("the fixture has no copy new since the mark")
	}

	t.Run("each facet equals library.get's total with that value set", func(t *testing.T) {
		for _, base := range []string{"", "seen=new", "need=any", "verdict=have_best&verdict=have_alt", "q=show"} {
			counts := owner.counts(t, base)
			if got := owner.library(t, base).Total; got != counts.Matched {
				t.Errorf("?%s: library.get total %d, library.counts matched %d", base, got, counts.Matched)
			}
			for group, values := range counts.Facets {
				for value, n := range values {
					q := facetQuery(base, group, value)
					if got := owner.library(t, q).Total; got != n {
						t.Errorf("?%s: facets.%s.%s = %d, library.get total at ?%s = %d", base, group, value, n, q, got)
					}
				}
			}
		}
	})

	t.Run("each Overview item's count equals the Library at its link", func(t *testing.T) {
		for _, item := range overviewItems(all, fresh, owner.counts(t, "seen=hidden&seen=kept&hidden=1")) {
			if got := owner.library(t, item.query).Total; got != item.shows {
				t.Errorf("%s shows %d, library.get total at ?%s = %d", item.name, item.shows, item.query, got)
			}
		}
	})

	t.Run("a read key reads the session's counts and rows", func(t *testing.T) {
		key, _ := owner.mintScoped(t, "reader", "read")
		script := site.browser(t)
		for _, q := range []string{"", "need=upgrade&seen=new", "seen=added"} {
			resp, body := script.send(t, http.MethodGet, "/api/v1/library/counts?"+q, nil, bearer(key))
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET /api/v1/library/counts?%s with the read key = %d %s", q, resp.StatusCode, body)
			}
			if got, want := decodeAs[countsRead](t, "library.counts", body), owner.counts(t, q); !countsEqual(got, want) {
				t.Errorf("?%s: the read key's counts %+v, the session's %+v", q, got, want)
			}
		}
	})
}

// facetQuery is base with group's filter replaced by value.
func facetQuery(base, group, value string) string {
	v, err := url.ParseQuery(base)
	if err != nil {
		panic(err)
	}
	v.Del(group)
	v.Set(group, value)
	return v.Encode()
}

func countsEqual(a, b countsRead) bool {
	if a.Total != b.Total || a.Matched != b.Matched || len(a.Facets) != len(b.Facets) {
		return false
	}
	for g, values := range a.Facets {
		if !maps.Equal(values, b.Facets[g]) {
			return false
		}
	}
	return true
}
