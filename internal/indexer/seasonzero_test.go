package indexer

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestASpecialWhoseHoldersDisagreeIsServedUnderItsTrackerTitle: two entries
// hold one release on two special runs, so nothing this app writes places it:
// RSS serves the show alone, with no twin, and a search the tracker's own
// title, since the holders agree on no other.
func TestASpecialWhoseHoldersDisagreeIsServedUnderItsTrackerTitle(t *testing.T) {
	const page, tracker = "https://nyaa.si/view/100", "Show S00E01 1080p [G]"
	tor := s0Torrent(page, s0HashA, "G", "Show OVA - 01 (1080p) [G].mkv")
	ix := twinIndexer(t, s0Entries(tor, tor), s0Infos(offeredSpecial(true, 1, 5), offeredSpecial(true, 1, 6)),
		s0Upstream(s0Item(tracker, page, s0HashA)), Config{NyaaTorznabURL: "set"})
	for target, want := range map[string]string{
		"/nyaa?t=tvsearch&q=Show&cat=5070&apikey=k": tracker,
		"/nyaa?t=search&q=Show&apikey=k":            tracker,
		"/nyaa?t=search&q=Show&cat=2000&apikey=k":   tracker,
		routeSonarrRSS: "Show 1080p [G]",
	} {
		if got := serveWire(t, ix, target); len(got) != 1 || got[0].title != want || got[0].twin {
			t.Errorf("serve(%s) = %+v, want %q alone", target, got, want)
		}
	}
}

// TestARowWhoseListingMovedKeepsItsStoredTitle: once SeaDex drops a release's
// key while another listing of its hash stays, the stored row goes on being
// served as it was, whatever the listing left behind says now: the same run,
// another run, another TVDB parent.
func TestARowWhoseListingMovedKeepsItsStoredTitle(t *testing.T) {
	other := offeredSpecial(true, 1, 5)
	other.TvdbID = 5353
	for name, now := range map[string]EntryInfo{"the same run": offeredSpecial(true, 1, 5), "another run": offeredSpecial(true, 1, 6), "another parent": other} {
		t.Run(name, func(t *testing.T) {
			nyaa := s0Torrent("https://nyaa.si/view/400", s0HashD, "G", "Show OVA - 01 (1080p) [G].mkv")
			ab := nyaa
			ab.Tracker, ab.URL = "AB", "https://animebytes.tv/torrents.php?id=1&torrentid=500"
			path := filepath.Join(t.TempDir(), "feed.json")
			seedEmptyFeed(t, path)
			w := newTestWriter(path, "", false)
			first := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
			rebuildWith(t, w, testReads, first, s0Entries(nyaa, ab), s0Infos(offeredSpecial(true, 1, 5), offeredSpecial(true, 1, 5)), FullPass)
			before := served(t, path, requesterTV)
			if !slices.Equal(titlesOf(before), []string{"Show S00E05 1080p [G]"}) {
				t.Fatalf("pass 1 served %+v, want the special alone", before)
			}
			moved := []seadex.Entry{{AniListID: 2, Torrents: []seadex.Torrent{ab}}}
			rebuildWith(t, w, testReads, first.Add(time.Hour), moved, s0Infos(offeredSpecial(true, 1, 5), now), FullPass)
			after := served(t, path, requesterTV)
			if !slices.Equal(titlesOf(after), titlesOf(before)) || after[0].GUID != before[0].GUID || !after[0].PubDate.Equal(first) {
				t.Errorf("after the key left, served %+v, want the stored item %+v", after, before)
			}
		})
	}
}

// TestOnePartOfASeveralEpisodeSpecialIsNoSpecial: a one-file torrent of an
// entry of three episodes the map files as one special gets neither the
// special's label nor its twin: one part is not the whole special.
func TestOnePartOfASeveralEpisodeSpecialIsNoSpecial(t *testing.T) {
	tor := s0Torrent("https://nyaa.si/view/600", s0HashE, "G", "Show OVA - 01 (1080p) [G].mkv")
	ix := twinIndexer(t, s0Entries(tor), s0Infos(offeredSpecial(true, 3, 5)), s0Upstream(), Config{NyaaTorznabURL: "set"})
	for _, it := range serveWire(t, ix, "/nyaa?t=search&cat=5070,5000&apikey=k") {
		if strings.Contains(it.title, "S00E05") {
			t.Errorf("RSS gives %+v for one part of a three-episode entry", it)
		}
	}
}

// TestHoldersOfOnePayloadAgreeOnTheSpecialWhateverTheirGroups: two listings
// of one hash that differ in their release group are one release on one
// run, so the decision writes one twin, without the disputed group, and
// Sonarr's special search is answered.
func TestHoldersOfOnePayloadAgreeOnTheSpecialWhateverTheirGroups(t *testing.T) {
	const page = "https://nyaa.si/view/700"
	a := s0Torrent(page, s0HashA, "G", "Show OVA - 01 (1080p) [G].mkv")
	b := a
	b.ReleaseGroup = "G2"
	ix := twinIndexer(t, s0Entries(a, b), s0Infos(offeredSpecial(true, 1, 5), offeredSpecial(true, 1, 5)), s0Upstream(), Config{NyaaTorznabURL: "set"})
	got := serveWire(t, ix, "/nyaa?t=tvsearch&q=Show&season=0&ep=5&cat=5070&apikey=k")
	if !slices.ContainsFunc(got, func(it wireItem) bool { return it.twin && it.title == "Show S00E05 1080p" }) {
		t.Errorf("special search = %+v, want the twin \"Show S00E05 1080p\", no group", got)
	}
}

// TestCanonicalTwinLeavesOutWhatTheHoldersDispute: an agreed special's one
// twin title takes the release group and Dual Audio only where every holder
// states them, from the holder that sorts first by catalogue facts, so the
// holders' order changes nothing.
func TestCanonicalTwinLeavesOutWhatTheHoldersDispute(t *testing.T) {
	const page = "https://nyaa.si/view/710"
	listing := func(alID int, group string, dual bool) curatedRef {
		tor := s0Torrent(page, s0HashA, group, "Show OVA - 01 (1080p) [G].mkv")
		tor.DualAudio = dual
		e := &seadex.Entry{AniListID: alID, Torrents: []seadex.Torrent{tor}}
		return curatedRef{entry: e, torrent: &e.Torrents[0]}
	}
	run := wanted{kind: wantEpisodes, first: 5, last: 5}
	for name, tc := range map[string]struct {
		holders []curatedRef
		want    string
	}{
		"holders that agree":    {[]curatedRef{listing(1, "G", true), listing(2, "G", true)}, "Show S00E05 1080p Dual Audio [G]"},
		"two groups":            {[]curatedRef{listing(1, "G", true), listing(2, "G2", true)}, "Show S00E05 1080p Dual Audio"},
		"one holder's audio":    {[]curatedRef{listing(1, "G", true), listing(2, "G", false)}, "Show S00E05 1080p [G]"},
		"both, in either order": {[]curatedRef{listing(2, "G2", false), listing(1, "G", true)}, "Show S00E05 1080p"},
	} {
		if got := canonicalTwin(tc.holders, "Show", run); got != tc.want {
			t.Errorf("%s: twin %q, want %q", name, got, tc.want)
		}
	}
}

// TestListingTwinIsAPositiveSeasonsOnly: a listing's own twin is
// one on a positive season, for an entry with a Sonarr route of its own; on
// season 0 the twin is its release's season-0 decision's (canonicalTwin),
// never one listing's.
func TestListingTwinIsAPositiveSeasonsOnly(t *testing.T) {
	tor := s0Torrent("https://nyaa.si/view/720", "", "G", "Show OVA - 01 (1080p) [G].mkv")
	info := EntryInfo{Kind: KindMovie, TvdbID: routedTvdbID, TwinEpisodes: []int{5}, TwinEntryEpisodes: 1, SeriesTitle: "Show"}
	if got := listingTwin(&tor, &info); got != "" {
		t.Errorf("on season 0: %q, want none", got)
	}
	info.TwinSeason, info.Season, info.SeasonKnown = 3, 3, true
	if got := listingTwin(&tor, &info); got != "Show S03E05 1080p [G]" {
		t.Errorf("on season 3: %q, want Show S03E05 1080p [G]", got)
	}
	info.TvdbID = 0
	if got := listingTwin(&tor, &info); got != "" {
		t.Errorf("on season 3 with no Sonarr route: %q, want none", got)
	}
}

// TestEqualRunsUnderTwoSeriesPlaceNothing: holders on the same special run
// of two TVDB series are not one special, so nothing is placed on season 0.
func TestEqualRunsUnderTwoSeriesPlaceNothing(t *testing.T) {
	tor := s0Torrent("https://nyaa.si/view/800", s0HashB, "G", "Show OVA - 01 (1080p) [G].mkv")
	other := offeredSpecial(true, 1, 5)
	other.TvdbID = 5353
	ix := twinIndexer(t, s0Entries(tor, tor), s0Infos(offeredSpecial(true, 1, 5), other), s0Upstream(), Config{NyaaTorznabURL: "set"})
	for _, it := range serveWire(t, ix, "/nyaa?t=search&cat=5070,5000&apikey=k") {
		if strings.Contains(it.title, "S00E05") {
			t.Errorf("RSS gives %+v under two series", it)
		}
	}
}

// TestAnExtraVideoTheCensusCountsIsNoPartOfTheRun: a numbered feature beside
// an unnumbered making-of the census counts as a video is more than the one
// special the run is, so it gets no run.
func TestAnExtraVideoTheCensusCountsIsNoPartOfTheRun(t *testing.T) {
	tor := s0Torrent("https://nyaa.si/view/900", s0HashC, "G", "Show OVA - 01 (1080p) [G].mkv")
	tor.Files = append(tor.Files, seadex.File{Name: "Show Making Of (1080p) [G].mkv", Length: 300 << 20})
	info := offeredSpecial(true, 1, 5)
	if n := len(payload.EpisodesOf(tor.Files).Files()); n != 2 {
		t.Fatalf("fixture: the census counts %d videos, want 2", n)
	}
	if first, last, ok := twinRun(&tor, &info); ok {
		t.Errorf("twinRun = (%d, %d, true) over a feature and a making-of, want no run", first, last)
	}
}

// TestAWholeSeasonOverOneEpisodeIsWithheldForEverySeason: a harvested title
// that reads a whole season, over a file list of one episode no correction
// can place (an entry with no Sonarr route), is withheld for a positive
// season as for S00, so the item keeps its own title.
func TestAWholeSeasonOverOneEpisodeIsWithheldForEverySeason(t *testing.T) {
	const own, raw = "Show 1080p [G]", "Show S01 1080p [G]"
	check := testCheck(t)
	if r := check.read(raw); r.outcome != titleOK || !r.readsSeason(true) {
		t.Fatalf("%q reads %+v, want a whole season", raw, r)
	}
	cur, info := specialHolders(filesTorrent("Show - S01E05 (1080p) [G].mkv"), EntryInfo{Title: "Show", Kind: KindSeries})
	audit := titleAudit{census: censusOver(cur, info), check: check}
	items := []journalItem{{Key: "k", Title: own}}
	applyTitles(items, map[string]string{"k": raw}, audit)
	if items[0].Title != own {
		t.Errorf("served %q, want %q kept", items[0].Title, own)
	}
}

// specialFeedTargets are the three requests that read a special's season-0
// decision: Sonarr's RSS (the twin), Sonarr's special search (the
// catalogue answer and the proxied twin) and a request naming neither arr
// (the tracker title on the agreed run, passed through).
var specialFeedTargets = []string{
	routeSonarrRSS,
	"/nyaa?t=tvsearch&q=Code+Geass&season=00&ep=4&cat=5070&apikey=k",
	"/nyaa?t=search&q=Code+Geass&apikey=k",
}

// specialFeedServer is an upstream that lists the Code Geass film's page
// under a tracker title on its agreed run, S00E04.
func specialFeedServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	const tracker = "[G] Code Geass - S00E04 (1080p)"
	srv := httptest.NewServer(s0Upstream(s0Item(tracker, twinTorrent().URL, "")))
	t.Cleanup(srv.Close)
	return srv, tracker
}

// TestAPublishAndAReloadServeOneSpecial: the season-0 decision is the pass's
// alone, and what it authorizes is written into the stamped fields the
// snapshot already holds, so the feed a pass publishes in process and a cold
// reload of its file serve one twin, one catalogue answer and one
// pass-through of a tracker title on the agreed run.
func TestAPublishAndAReloadServeOneSpecial(t *testing.T) {
	srv, tracker := specialFeedServer(t)
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	cfg := Config{APIKey: "k", SnapshotPath: path, ProwlarrAPIKey: "pk", NyaaTorznabURL: srv.URL}
	live := warmedIndexer(&cfg, nil, srv.Client())
	w := NewFeedWriter(&FeedWriterConfig{Path: path, NyaaTorznabURL: srv.URL, Server: live}, nil, nil)
	if err := w.Rebuild(t.Context(), []seadex.Entry{{AniListID: 21519, Torrents: []seadex.Torrent{twinTorrent()}}}, FeedInfo{Entry: twinFilmInfo}, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	reloaded := warmedIndexer(&cfg, nil, srv.Client())
	for _, target := range specialFeedTargets {
		published, cold := fmt.Sprintf("%+v", serveWire(t, live, target)), fmt.Sprintf("%+v", serveWire(t, reloaded, target))
		if published != cold {
			t.Errorf("serve(%s): published %s, reloaded %s, want one answer", target, published, cold)
		}
	}
	got := serveWire(t, reloaded, specialFeedTargets[2])
	if !slices.ContainsFunc(got, func(it wireItem) bool { return it.title == tracker && !it.twin }) {
		t.Errorf("serve(%s) = %+v, want the tracker's own %q on the agreed run", specialFeedTargets[2], got, tracker)
	}
}

// TestAFileS00NumberOutsideASpecialIsOnlyItsOwn: an entry whose Sonarr scope
// is not the specials season proves no season-0 placement from its files' own
// S00 number: RSS serves the number as the file states it, and there is no
// swap title, so a search serves the tracker's own.
func TestAFileS00NumberOutsideASpecialIsOnlyItsOwn(t *testing.T) {
	const page, tracker = "https://nyaa.si/view/1100", "Show - S00E08 [G]"
	tor := s0Torrent(page, s0HashA, "G", "Show - S00E07 (1080p) [G].mkv")
	whole := EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID}
	ix := twinIndexer(t, s0Entries(tor), s0Infos(whole), s0Upstream(s0Item(tracker, page, s0HashA)), Config{NyaaTorznabURL: "set"})
	for target, want := range map[string]string{routeSonarrRSS: "Show S00E07 1080p [G]", "/nyaa?t=tvsearch&q=Show&cat=5070&apikey=k": tracker} {
		if got := serveWire(t, ix, target); len(got) != 1 || got[0].title != want {
			t.Errorf("serve(%s) = %+v, want %q alone", target, got, want)
		}
	}
}

// TestAHarvestedS00TitleOnARegularEpisodeIsWithheld: a harvested title that
// places season 0 on an identity whose scope is a positive season is not
// served; the item keeps its own title.
func TestAHarvestedS00TitleOnARegularEpisodeIsWithheld(t *testing.T) {
	const own = "Show S01E05 1080p [G]"
	cur, info := specialHolders(filesTorrent("Show - S01E05 (1080p) [G].mkv"), s0Series(routedTvdbID))
	if got := servedOver(t, cur, info, own, "Show S00E05 1080p [G]"); got != own {
		t.Errorf("served %q, want %q kept", got, own)
	}
}

// TestPlacesSeasonZeroReadsEveryForm: a title that names season 0 by any
// season number, a part of S00 or a multi-season S00 among them, places
// season 0; an absolute number, whose season 0 is Sonarr's default, and a
// marker word with no number do not.
func TestPlacesSeasonZeroReadsEveryForm(t *testing.T) {
	check := testCheck(t)
	for title, want := range map[string]bool{
		"Show S00E05 1080p":         true,
		"Show S00 1080p":            true,
		"Show Season 0 1080p":       true,
		"Show S00 Part 1 1080p [G]": true,
		"Show S00-S01 1080p [G]":    true,
		"Show S00 - 05 1080p":       true,
		"Show - 05 1080p":           false,
		"Show OVA 1080p":            false,
		"Show S01E05 1080p":         false,
	} {
		if r := check.read(title); r.outcome != titleOK || r.placesSeasonZero() != want {
			t.Errorf("%q: read %+v, placesSeasonZero %v, want %v", title, r.outcome, r.placesSeasonZero(), want)
		}
	}
}

// TestATrackerTitleNamingSeasonZeroInAnotherFormIsGated: a tracker title
// that names season 0 as a part of S00 or as S00-S01, on an identity no
// season-0 decision lets place a special, is not served to a TV search;
// the holders' agreed swap stands in.
func TestATrackerTitleNamingSeasonZeroInAnotherFormIsGated(t *testing.T) {
	for i, tracker := range []string{"Show S00 Part 1 1080p [G]", "Show S00-S01 1080p [G]"} {
		page := fmt.Sprintf("https://nyaa.si/view/12%02d", i)
		tor := s0Torrent(page, s0HashB, "G", "Show - S01E03 (1080p) [G].mkv")
		ix := twinIndexer(t, s0Entries(tor), s0Infos(s0Series(routedTvdbID)), s0Upstream(s0Item(tracker, page, s0HashB)), Config{NyaaTorznabURL: "set"})
		got := serveWire(t, ix, "/nyaa?t=tvsearch&q=Show&cat=5070&apikey=k")
		if len(got) != 1 || got[0].title != "Show S01E03 1080p [G]" {
			t.Errorf("%q: serve = %+v, want only the agreed swap Show S01E03 1080p [G]", tracker, got)
		}
	}
}

// TestACatalogueAnswerLeavesOutARowOfAProxiedRelease: two keys of one hash
// are one release, so a special search whose proxied result reaches it by
// one key gets no catalogue twin of the other: one twin answers.
func TestACatalogueAnswerLeavesOutARowOfAProxiedRelease(t *testing.T) {
	const pageA, pageB = "https://nyaa.si/view/1400", "https://nyaa.si/view/1401"
	a := s0Torrent(pageA, s0HashE, "G", "Show OVA - 01 (1080p) [G].mkv")
	b := s0Torrent(pageB, s0HashE, "G", "Show OVA - 01 (1080p) [G].mkv")
	ix := twinIndexer(t, s0Entries(a, b), s0Infos(offeredSpecial(true, 1, 5), offeredSpecial(true, 1, 5)),
		s0Upstream(s0Item("Show OVA 1080p [G]", pageA, "")), Config{NyaaTorznabURL: "set"})
	got := serveWire(t, ix, "/nyaa?t=tvsearch&q=Show&season=0&ep=5&cat=5070&apikey=k")
	if len(got) != 1 || !got[0].twin || got[0].guid != pageA+"#sonarr" {
		t.Errorf("special search = %+v, want the one proxied twin on %s", got, pageA)
	}
}

// TestTiedHoldersGiveOneTwin: holders that tie on every catalogue fact give
// one twin whatever their order, though their file-derived flags differ.
func TestTiedHoldersGiveOneTwin(t *testing.T) {
	listing := func(file string) curatedRef {
		e := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{s0Torrent("https://nyaa.si/view/1500", s0HashA, "G", file)}}
		return curatedRef{entry: e, torrent: &e.Torrents[0]}
	}
	a, b := listing("Show OVA - 01 (1080p) [G].mkv"), listing("Show OVA - 01 (720p) [G].mkv")
	run := wanted{kind: wantEpisodes, first: 5, last: 5}
	if ab, ba := canonicalTwin([]curatedRef{a, b}, "Show", run), canonicalTwin([]curatedRef{b, a}, "Show", run); ab != ba {
		t.Errorf("twin %q in one order, %q in the other", ab, ba)
	}
}

// TestASpecialThatPlacesNothingHasNoSwapTitle: a specials identity its
// decision does not agree on (no series title heads its twin) places
// nothing, so its records carry no swap title though its listing builds one.
func TestASpecialThatPlacesNothingHasNoSwapTitle(t *testing.T) {
	tor := s0Torrent("https://nyaa.si/view/1700", s0HashB, "G", "Show OVA - 01 (1080p) [G].mkv")
	info := offeredSpecial(true, 1, 5)
	info.SeriesTitle = ""
	if got := swapTitle(&tor, &info); got != "Show S00E05 1080p [G]" {
		t.Fatalf("fixture: the listing builds swap title %q, want one", got)
	}
	rs := ownershipOf(s0Entries(tor), s0Infos(info))[ownerKey(1)]
	if len(rs) != 1 || rs[0].Title != "" || rs[0].SonarrTitle != "" {
		t.Errorf("records %+v, want one with no swap title and no twin", rs)
	}
}

// TestAHarvestedRegularEpisodeOnASpecialIsWithheld: over a specials census a
// harvested title that places the release on a positive season is not
// served; the item keeps its own title.
func TestAHarvestedRegularEpisodeOnASpecialIsWithheld(t *testing.T) {
	const own = "Show S00E05 1080p [G]"
	cur, info := specialHolders(filesTorrent("Show OVA - 01 (1080p) [G].mkv"), offeredSpecial(true, 1, 5))
	if got := servedOver(t, cur, info, own, "Show S01E05 1080p [G]"); got != own {
		t.Errorf("served %q, want %q kept", got, own)
	}
}

// TestABoxOfFilmsIsServed: through a rebuild and a reload, a box of films
// reaches Sonarr with its specials on RSS and on a search for one of them the
// tracker answers with nothing, and Radarr under the film's title, though the
// title harvested for it names the specials.
func TestABoxOfFilmsIsServed(t *testing.T) {
	const box = "Show S00E13-E15 1080p [G]"
	tor := filesTorrent("Film A (1080p) [G].mkv", "Film B (1080p) [G].mkv", "Film C (1080p) [G].mkv")
	tor.Tracker, tor.URL = "Nyaa", "https://nyaa.si/view/77"
	var entries []seadex.Entry
	for i := range 3 {
		entries = append(entries, seadex.Entry{AniListID: i + 1, Torrents: []seadex.Torrent{tor}})
	}
	info := func(id int) EntryInfo {
		return EntryInfo{
			Title: "Film " + string(rune('@'+id)), Year: 2019, Kind: KindMovie, TvdbID: routedTvdbID, SeriesTitle: "Show", SeasonKnown: true,
			TwinEpisodes: []int{12 + id}, TwinEntryEpisodes: 1,
		}
	}
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := newTestWriter(path, "", false)
	rebuildWith(t, w, testReads, time.Now().UTC(), entries, info, QuickPass)
	snap := readSnapshotFile(t, path)
	snap.Titles = map[string]string{"nyaa:77": box}
	writeSnapshotFile(t, path, &snap)
	rebuildWith(t, w, testReads, time.Now().UTC(), entries, info, QuickPass)

	if got := titlesOf(served(t, path, requesterTV)); !slices.Equal(got, []string{box}) {
		t.Errorf("Sonarr's RSS = %q, want %q", got, box)
	}
	if got := titlesOf(served(t, path, requesterMovies)); !slices.Equal(got, []string{"Film A (2019) 1080p [G]"}) {
		t.Errorf("Radarr's RSS = %q, want the film's title", got)
	}
	ix := twinIndexer(t, entries, info, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, emptyUpstreamFeed) }, Config{NyaaTorznabURL: "set"})
	if got, body := serveTitles(t, ix, "/nyaa?t=tvsearch&q=Show&season=00&ep=14&cat=5070&apikey=k"); !slices.Equal(got, []string{box}) {
		t.Errorf("a search for special 14 = %q, want %q:\n%s", got, box, body)
	}
}

// TestABoxOfSpecialsCarriesTheirRun: a release several entries hold, one
// special each, is their run when its files are as many, for every holder; not
// over a gap, another file, a shared special, another series, a film beside it
// with no special, one entry alone or an entry of more episodes than specials.
func TestABoxOfSpecialsCarriesTheirRun(t *testing.T) {
	box := func(n int) seadex.Torrent {
		var names []string
		for i := range n {
			names = append(names, "Show Film "+string(rune('A'+i))+" (1080p) [G].mkv")
		}
		return filesTorrent(names...)
	}
	film := func(eps ...int) EntryInfo {
		return EntryInfo{Title: "Film", Kind: KindMovie, TvdbID: routedTvdbID, SeriesTitle: "Show", SeasonKnown: true, TwinEpisodes: eps, TwinEntryEpisodes: len(eps)}
	}
	other, uncounted, manyEpisodes := film(4), film(4), film(4)
	other.TvdbID, uncounted.TwinEntryEpisodes, manyEpisodes.TwinEntryEpisodes = routedTvdbID+1, 0, 3
	ova := uncounted
	ova.Kind = KindSeries
	const run = "Show S00E03-E05 1080p [G]"
	for name, tc := range map[string]struct {
		tor     seadex.Torrent
		want    string
		holders []EntryInfo
	}{
		"three films":                      {tor: box(3), holders: []EntryInfo{film(5), film(3), film(4)}, want: run},
		"a film of two parts":              {tor: box(3), holders: []EntryInfo{film(3, 4), film(5)}, want: run},
		"a film of unknown count":          {tor: box(3), holders: []EntryInfo{film(3), uncounted, film(5)}, want: run},
		"files numbered as the run":        {tor: filesTorrent("Show S00E03 (1080p).mkv", "Show S00E04 (1080p).mkv", "Show S00E05 (1080p).mkv"), holders: []EntryInfo{film(3), film(4), film(5)}, want: run},
		"files numbered from 1":            {tor: filesTorrent("Show Film - 01 (1080p).mkv", "Show Film - 02 (1080p).mkv", "Show Film - 03 (1080p).mkv"), holders: []EntryInfo{film(3), film(4), film(5)}, want: run},
		"a file that is another special":   {tor: filesTorrent("Show S00E03 (1080p).mkv", "Show S00E04 (1080p).mkv", "Show S00E07 (1080p).mkv"), holders: []EntryInfo{film(3), film(4), film(5)}},
		"an OVA of unknown count":          {tor: box(3), holders: []EntryInfo{film(3), ova, film(5)}},
		"a gap":                            {tor: box(2), holders: []EntryInfo{film(3), film(5)}},
		"one more file":                    {tor: box(4), holders: []EntryInfo{film(3), film(4), film(5)}},
		"a special two entries are":        {tor: box(3), holders: []EntryInfo{film(3, 4), film(4, 5)}},
		"a special of another series":      {tor: box(3), holders: []EntryInfo{film(3), other, film(5)}},
		"an entry with no special":         {tor: box(3), holders: []EntryInfo{film(3), film(), film(5)}},
		"an entry of more episodes":        {tor: box(3), holders: []EntryInfo{film(3), manyEpisodes, film(5)}},
		"one entry, one file of its three": {tor: box(1), holders: []EntryInfo{manyEpisodes}},
	} {
		t.Run(name, func(t *testing.T) {
			cur, info := specialHolders(tc.tor, tc.holders...)
			if got := decideSeasonZero(cur["k"], false, info).twin; got != tc.want {
				t.Errorf("Sonarr title = %q, want %q", got, tc.want)
			}
			if got := decideSeasonZero(cur["k"], true, info).twin; got != "" {
				t.Errorf("Sonarr title over two payloads = %q, want none", got)
			}
		})
	}
}

// TestAFilmWithNoTitleNamesNoEpisode: the title a film with no title gives
// Sonarr is its file's without the file's number, which counts the film's
// parts.
func TestAFilmWithNoTitleNamesNoEpisode(t *testing.T) {
	cur, info := specialHolders(filesTorrent("Film - 02 [BD].mkv"), EntryInfo{Kind: KindMovie, TvdbID: routedTvdbID, TwinEpisodes: []int{4, 6}})
	if got := filmForSonarr(cur["k"], info, true); got != "Film [BD]" {
		t.Errorf("filmForSonarr = %q, want %q", got, "Film [BD]")
	}
}
