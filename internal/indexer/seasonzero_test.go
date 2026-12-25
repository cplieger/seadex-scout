package indexer

import (
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// TestASpecialWhoseHoldersDisagreeIsNotServedItsTrackerNumber: two entries
// hold one release on two special runs, so its season-0 decision places
// nothing: no request but Radarr's gets the tracker's own S00E01, which
// names neither run, and no twin stands in.
func TestASpecialWhoseHoldersDisagreeIsNotServedItsTrackerNumber(t *testing.T) {
	const page, tracker = "https://nyaa.si/view/100", "Show S00E01 1080p [G]"
	tor := s0Torrent(page, s0HashA, "G", "Show OVA - 01 (1080p) [G].mkv")
	ix := twinIndexer(t, s0Entries(tor, tor), s0Infos(offeredSpecial(true, 1, 5), offeredSpecial(true, 1, 6)),
		s0Upstream(s0Item(tracker, page, s0HashA)), Config{NyaaTorznabURL: "set"})
	for _, target := range []string{"/nyaa?t=tvsearch&q=Show&cat=5070&apikey=k", "/nyaa?t=search&q=Show&apikey=k"} {
		if got := serveWire(t, ix, target); len(got) != 0 {
			t.Errorf("serve(%s) = %+v, want nothing: the holders' runs disagree", target, got)
		}
	}
	if got := serveWire(t, ix, "/nyaa?t=search&q=Show&cat=2000&apikey=k"); len(got) != 1 || got[0].title != tracker {
		t.Errorf("Radarr's search = %+v, want the tracker's own item", got)
	}
}

// TestACarriedRowWhoseListingMovedIsNotServedItsOldRun: once SeaDex drops a
// release's key while another listing of its hash stays, now on another
// run, the stored row's S00E05 is one the release's decision no longer
// authorizes, so the row is withheld, after the pass and after a reload; it
// serves again once its key is listed and its holders agree.
func TestACarriedRowWhoseListingMovedIsNotServedItsOldRun(t *testing.T) {
	const page = "https://nyaa.si/view/400"
	nyaa := s0Torrent(page, s0HashD, "G", "Show OVA - 01 (1080p) [G].mkv")
	ab := nyaa
	ab.Tracker, ab.URL = "AB", "https://animebytes.tv/torrents.php?id=1&torrentid=500"
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := newTestWriter(path, "", false)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	onFive := s0Infos(offeredSpecial(true, 1, 5), offeredSpecial(true, 1, 5))
	placedOnFive := func(items []item) bool {
		return slices.ContainsFunc(items, func(it item) bool { return strings.Contains(it.Title, "S00E05") })
	}
	rebuildWith(t, w, testReads, now, s0Entries(nyaa, ab), onFive, FullPass)
	if before := served(t, path, requesterTV); !placedOnFive(before) {
		t.Fatalf("pass 1 served %+v, want the S00E05 render", before)
	}
	moved := []seadex.Entry{{AniListID: 2, Torrents: []seadex.Torrent{ab}}}
	rebuildWith(t, w, testReads, now.Add(time.Hour), moved, s0Infos(offeredSpecial(true, 1, 5), offeredSpecial(true, 1, 6)), FullPass)
	if it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:400"); it.TitlePolicy != 0 {
		t.Errorf("after the key left the row is %+v, want it kept withheld (policy 0)", it)
	}
	if after := served(t, path, requesterTV); placedOnFive(after) {
		t.Errorf("after the key left a reload serves %+v: its stale run", after)
	}
	rebuildWith(t, w, testReads, now.Add(2*time.Hour), s0Entries(nyaa, ab), onFive, FullPass)
	if again := served(t, path, requesterTV); !placedOnFive(again) {
		t.Errorf("with the key listed again and the holders agreeing, served %+v, want the S00E05 render", again)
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
		if got := canonicalTwin(tc.holders, "Show", run).title; got != tc.want {
			t.Errorf("%s: twin %q, want %q", name, got, tc.want)
		}
	}
}

// TestListingTwinIsAPositiveSeasonsOnly: a listing's own twin candidate is
// one on a positive season, for an entry with a Sonarr route of its own; on
// season 0 the twin is its release's season-0 decision's (canonicalTwin),
// never one listing's.
func TestListingTwinIsAPositiveSeasonsOnly(t *testing.T) {
	tor := s0Torrent("https://nyaa.si/view/720", "", "G", "Show OVA - 01 (1080p) [G].mkv")
	info := EntryInfo{Kind: KindMovie, TvdbID: routedTvdbID, TwinEpisodes: []int{5}, TwinEntryEpisodes: 1, SeriesTitle: "Show"}
	if cand, ok := listingTwin(&tor, &info); ok || cand.title != "" {
		t.Errorf("on season 0: (%q, %v), want no candidate", cand.title, ok)
	}
	info.TwinSeason, info.Season, info.SeasonKnown = 3, 3, true
	if cand, ok := listingTwin(&tor, &info); !ok || cand.title != "Show S03E05 1080p [G]" {
		t.Errorf("on season 3: (%q, %v), want Show S03E05 1080p [G]", cand.title, ok)
	}
	info.TvdbID = 0
	if cand, ok := listingTwin(&tor, &info); ok || cand.title != "" {
		t.Errorf("on season 3 with no Sonarr route: (%q, %v), want no candidate", cand.title, ok)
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
	items := []journalItem{{Key: "k", Title: own, TitlePolicy: titlePolicyVersion}}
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

// TestASnapshotOfAnOlderTitlePolicyPlacesNoSeasonZero: a snapshot an earlier
// title policy wrote authorizes no season-0 placement: from a cold start
// until the first pass of this build no request gets the special's twin, its
// catalogue answer or its tracker title on the run; the first pass makes the
// decision again and serves them. A snapshot of this build's policy serves
// what it stamped (TestAPublishAndAReloadServeOneSpecial).
func TestASnapshotOfAnOlderTitlePolicyPlacesNoSeasonZero(t *testing.T) {
	srv, tracker := specialFeedServer(t)
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	entries := []seadex.Entry{{AniListID: 21519, Torrents: []seadex.Torrent{twinTorrent()}}}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rebuildWith(t, newTestWriter(path, "", false), testReads, start, entries, twinFilmInfo, FullPass)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	older := strconv.Itoa(titlePolicyVersion - 1)
	doc := string(data)
	for _, field := range []string{`"title_policy":`, `"TitlePolicy":`} {
		if !strings.Contains(doc, field+stampJSON) {
			t.Fatalf("fixture: the snapshot holds no %s%s", field, stampJSON)
		}
		doc = strings.ReplaceAll(doc, field+stampJSON, field+older)
	}
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	cfg := Config{APIKey: "k", SnapshotPath: path, ProwlarrAPIKey: "pk", NyaaTorznabURL: srv.URL}
	ix := warmedIndexer(&cfg, nil, srv.Client())
	placed := func(items []wireItem) bool {
		return slices.ContainsFunc(items, func(it wireItem) bool { return it.twin || it.title == tracker })
	}
	for _, target := range specialFeedTargets {
		if got := serveWire(t, ix, target); placed(got) {
			t.Errorf("cold start: serve(%s) = %+v, want no twin and no tracker title on the run", target, got)
		}
	}
	w := NewFeedWriter(&FeedWriterConfig{Path: path, NyaaTorznabURL: srv.URL, Server: ix}, nil, nil)
	rebuildWith(t, w, testReads, start.Add(time.Hour), entries, twinFilmInfo, FullPass)
	for _, target := range specialFeedTargets {
		if got := serveWire(t, ix, target); !placed(got) {
			t.Errorf("after the first pass: serve(%s) = %+v, want the special served", target, got)
		}
	}
}

// TestAFileS00NumberOutsideASpecialIsNoPlacement: an entry whose Sonarr
// scope is not the specials season places nothing on season 0 from its
// files' own S00 numbers: neither its RSS item nor a search swap writes
// one, and a TV search leaves out the tracker's own S00 title, which no
// season-0 decision authorized.
func TestAFileS00NumberOutsideASpecialIsNoPlacement(t *testing.T) {
	const page = "https://nyaa.si/view/1100"
	tor := s0Torrent(page, s0HashA, "G", "Show - S00E07 (1080p) [G].mkv")
	whole := EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID}
	if w, ok := wantedPlacement(&tor, &whole); ok {
		t.Errorf("wantedPlacement = %+v, want none outside a resolved season 0", w)
	}
	ix := twinIndexer(t, s0Entries(tor), s0Infos(whole), s0Upstream(s0Item("Show - S00E07 [G]", page, s0HashA)), Config{NyaaTorznabURL: "set"})
	for _, target := range []string{"/nyaa?t=search&cat=5070,5000&apikey=k", "/nyaa?t=tvsearch&q=Show&cat=5070&apikey=k"} {
		for _, it := range serveWire(t, ix, target) {
			if strings.Contains(it.title, "S00E07") {
				t.Errorf("serve(%s) gives %+v: a season-0 placement no decision authorized", target, it)
			}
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

// TestAMovedRowOnAnAuthorizedPlacementIsCarried: once SeaDex drops a
// release's key while another listing of its hash stays, a stored row whose
// titles place season 0 only as the release's decision still authorizes is
// carried as stored: on its unchanged special run, and on a positive season.
func TestAMovedRowOnAnAuthorizedPlacementIsCarried(t *testing.T) {
	for name, tc := range map[string]struct {
		file string
		info EntryInfo
		want string
	}{
		"unchanged run":   {"Show OVA - 01 (1080p) [G].mkv", offeredSpecial(true, 1, 5), "S00E05"},
		"positive season": {"Show - S01E03 (1080p) [G].mkv", s0Series(routedTvdbID), "S01E03"},
	} {
		nyaa := s0Torrent("https://nyaa.si/view/1300", s0HashD, "G", tc.file)
		ab := nyaa
		ab.Tracker, ab.URL = "AB", "https://animebytes.tv/torrents.php?id=1&torrentid=1301"
		path := filepath.Join(t.TempDir(), "feed.json")
		seedEmptyFeed(t, path)
		w := newTestWriter(path, "", false)
		now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		infos := s0Infos(tc.info, tc.info)
		has := func(items []item) bool {
			return slices.ContainsFunc(items, func(it item) bool { return strings.Contains(it.Title, tc.want) })
		}
		rebuildWith(t, w, testReads, now, s0Entries(nyaa, ab), infos, FullPass)
		if before := served(t, path, requesterTV); !has(before) {
			t.Fatalf("%s: pass 1 served %+v, want %s", name, before, tc.want)
		}
		rebuildWith(t, w, testReads, now.Add(time.Hour), []seadex.Entry{{AniListID: 2, Torrents: []seadex.Torrent{ab}}}, infos, FullPass)
		if after := served(t, path, requesterTV); !has(after) {
			t.Errorf("%s: after the key left, served %+v, want the stored %s carried", name, after, tc.want)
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
	if ab, ba := canonicalTwin([]curatedRef{a, b}, "Show", run).title, canonicalTwin([]curatedRef{b, a}, "Show", run).title; ab != ba {
		t.Errorf("twin %q in one order, %q in the other", ab, ba)
	}
}

// TestAnUnreadyTwinIsRefusedBeforeTheMemo: a twin not ready for the wire is
// refused with no read, whatever the memo of earlier passes holds for its
// title.
func TestAnUnreadyTwinIsRefusedBeforeTheMemo(t *testing.T) {
	tor := s0Torrent("https://nyaa.si/view/1600", s0HashA, "G", "Show OVA - 01 (1080p) [G].mkv")
	cur, info := specialHolders(tor, offeredSpecial(true, 1, 5))
	d := decideSeasonZero(cur["k"], false, info)
	if !d.agreed {
		t.Fatalf("fixture: the decision does not agree: %+v", d)
	}
	d.twin.ready = false
	if title, o := d.twinOf(nil, map[string]titleOutcome{d.memoKey(): titleOK}); o != titleRefused || title != "" {
		t.Errorf("twinOf = (%q, %d), want a refusal with no read", title, o)
	}
}

// TestASpecialThatPlacesNothingHasNoSwapTitle: a specials identity its
// decision does not agree on (no series title heads its twin) places
// nothing, so its records carry no swap title though its listing builds one.
func TestASpecialThatPlacesNothingHasNoSwapTitle(t *testing.T) {
	tor := s0Torrent("https://nyaa.si/view/1700", s0HashB, "G", "Show OVA - 01 (1080p) [G].mkv")
	info := offeredSpecial(true, 1, 5)
	info.SeriesTitle = ""
	entries := s0Entries(tor)
	if cand := swapCandidate(&entries[0].Torrents[0], &info); cand.title == "" {
		t.Fatal("fixture: the listing builds no swap candidate")
	}
	ev := newEvidence(entries, tagfilter.New(nil))
	for _, r := range (&ownershipMemo{}).ownership(testCheck(t), ev, s0Infos(info))[ownerKey(1)] {
		if r.Title != "" {
			t.Errorf("record %+v carries a swap title", r)
		}
	}
}

// TestAMovedRowUnderAnotherParentIsWithheld: once SeaDex drops a release's
// key while another listing of its hash stays, on the same special run under
// another TVDB parent, the stored S00 row's parent is no longer the release's,
// so the row is withheld.
func TestAMovedRowUnderAnotherParentIsWithheld(t *testing.T) {
	nyaa := s0Torrent("https://nyaa.si/view/1800", s0HashC, "G", "Show OVA - 01 (1080p) [G].mkv")
	ab := nyaa
	ab.Tracker, ab.URL = "AB", "https://animebytes.tv/torrents.php?id=1&torrentid=1801"
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := newTestWriter(path, "", false)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	placed := func(items []item) bool {
		return slices.ContainsFunc(items, func(it item) bool { return strings.Contains(it.Title, "S00E05") })
	}
	rebuildWith(t, w, testReads, now, s0Entries(nyaa, ab), s0Infos(offeredSpecial(true, 1, 5), offeredSpecial(true, 1, 5)), FullPass)
	if before := served(t, path, requesterTV); !placed(before) {
		t.Fatalf("pass 1 served %+v, want the S00E05 render", before)
	}
	other := offeredSpecial(true, 1, 5)
	other.TvdbID = 5353
	rebuildWith(t, w, testReads, now.Add(time.Hour), []seadex.Entry{{AniListID: 2, Torrents: []seadex.Torrent{ab}}}, s0Infos(offeredSpecial(true, 1, 5), other), FullPass)
	if it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:1800"); it.TitlePolicy != 0 {
		t.Errorf("after the key left, the row is %+v, want it withheld: its parent is 4242, the release's now 5353", it)
	}
	if after := served(t, path, requesterTV); placed(after) {
		t.Errorf("after the key left a reload serves %+v under the old parent", after)
	}
}

// TestAMovedFilmTitleIsNotRead: a film-titled moved row's own title never
// reaches Sonarr, so it is not read, though the reader would refuse it: the
// row is carried for Radarr.
func TestAMovedFilmTitleIsNotRead(t *testing.T) {
	nyaa := s0Torrent("https://nyaa.si/view/1900", s0HashD, "G", "Movie (1080p) [G].mkv")
	ab := nyaa
	ab.Tracker, ab.URL = "AB", "https://animebytes.tv/torrents.php?id=1&torrentid=1901"
	film := EntryInfo{Title: "Movie \u0130", Kind: KindMovie, TvdbID: routedTvdbID}
	if r := testCheck(t).read(synthesizeTitle(&nyaa, &film)); r.outcome != titleRefused {
		t.Fatalf("fixture: the film title reads %+v, want a refusal", r)
	}
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := newTestWriter(path, "", false)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	rebuildWith(t, w, testReads, now, s0Entries(nyaa, ab), s0Infos(film, film), FullPass)
	has := func(items []item) bool {
		return slices.ContainsFunc(items, func(it item) bool { return strings.HasPrefix(it.Title, "Movie \u0130") })
	}
	if before := served(t, path, requesterMovies); !has(before) {
		t.Fatalf("pass 1 served Radarr %+v, want the film", before)
	}
	rebuildWith(t, w, testReads, now.Add(time.Hour), []seadex.Entry{{AniListID: 2, Torrents: []seadex.Torrent{ab}}}, s0Infos(film, film), FullPass)
	if after := served(t, path, requesterMovies); !has(after) {
		t.Errorf("after the key left, served Radarr %+v, want the film carried", after)
	}
}

// TestAMovedRowReadsOnlyWhatDecides: a moved row stamped with another policy
// is not served, so nothing is read for it; one stamped with this policy
// whose read is cut is carried as stored, and the next finished read decides:
// its S00E05 is not the release's run now, so it is withheld, keeping its GUID
// and first-seen time.
func TestAMovedRowReadsOnlyWhatDecides(t *testing.T) {
	nyaa := s0Torrent("https://nyaa.si/view/2000", s0HashE, "G", "Show OVA - 01 (1080p) [G].mkv")
	ab := nyaa
	ab.Tracker, ab.URL = "AB", "https://animebytes.tv/torrents.php?id=1&torrentid=2001"
	entries := []seadex.Entry{{AniListID: 2, Torrents: []seadex.Torrent{ab}}}
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	passWith := func(budget readBudget) *journalPass {
		return &journalPass{
			w: newTestWriter(filepath.Join(t.TempDir(), "feed.json"), "", false), check: newTitleCheck(t.Context(), budget),
			ev: newEvidence(entries, tagfilter.New(nil)), publish: map[string]bool{}, infoFor: s0Infos(offeredSpecial(true, 1, 6), offeredSpecial(true, 1, 6)),
			nonAired: func(int) bool { return false }, js: &journalStats{}, now: now,
		}
	}
	for stamp, asked := range map[int]int{titlePolicyVersion - 1: 0, titlePolicyVersion: 1} {
		pass := passWith(noCalls)
		stored := journalItem{Key: "nyaa:2000", AniListID: 1, FirstSeen: now.Add(-time.Hour), TitlePolicy: stamp, NonFilm: true}
		stored.Title, stored.GUID, stored.InfoHash = "Show S00E05 1080p [G]", nyaa.URL, s0HashE
		it, kept := pass.carryItem(&stored, upstreamNyaa)
		if !kept || it.TitlePolicy != stamp || pass.check.reads+pass.check.skipped != asked {
			t.Errorf("stamp %d: (kept %v, policy %d) after %d reads asked, want it carried as stored after %d", stamp, kept, it.TitlePolicy, pass.check.reads+pass.check.skipped, asked)
		}
		if stamp != titlePolicyVersion {
			continue
		}
		next, kept := passWith(testReads).carryItem(&it, upstreamNyaa)
		if !kept || next.TitlePolicy != 0 || next.GUID != stored.GUID || !next.FirstSeen.Equal(stored.FirstSeen) {
			t.Errorf("the next pass, its read finished: %+v, want it withheld under its GUID and first-seen time", next)
		}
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
