package main

import (
	"reflect"
	"testing"
	"time"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestWhatACopySaysOfItsReleases reads from GET /api/library what a full check noted of
// four copies: what is wrong with each release SeaDex lists and how many are hidden, the
// newest revision of a group held at an older one, the episode without a file, and the
// entries Sonarr links a withheld series to.
func TestWhatACopySaysOfItsReleases(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	p.saveSettings(t, &settings.Filters{ExcludeTags: map[settings.Tag][]settings.Surface{"dub": {"report"}}})
	owner := p.ownerSession(t, time.Now())
	at := p.clock.now()
	serveFactsLibrary(t, up, at, false)

	noted := fixtureEntry(1, gib)
	file := noted.Torrents[0].Files
	noted.Torrents = append(noted.Torrents,
		seadex.Torrent{ReleaseGroup: "Cut", Tracker: "Nyaa", URL: "https://nyaa.si/view/11", IsBest: true, Tags: []string{" Incomplete", "BROKEN", "Dub"}, Files: file},
		seadex.Torrent{ReleaseGroup: "Wrong", Tracker: "Nyaa", URL: "nyaa.si:view/12", IsBest: true, Files: file},
		seadex.Torrent{ReleaseGroup: "Where", Tracker: "MadeUpTracker", URL: "https://made-up.example/13", Files: file},
		seadex.Torrent{ReleaseGroup: "Hidden", Tracker: "AB", URL: "/torrents.php?id=1&torrentid=14", IsBest: true, Files: file},
		seadex.Torrent{ReleaseGroup: "HiddenAlt", Tracker: "AB", URL: "/torrents.php?id=1&torrentid=15", Files: file},
	)
	newer := fixtureEntry(2, gib)
	newer.Torrents[0].Files = []seadex.File{{Name: "[" + bestGroup + "] Series 2 - 01v2 (BD Remux 1080p).mkv", Length: gib + gib/2}}
	up.setCatalogue(at, noted, newer, fixtureEntry(3, gib), fixtureEntry(4, gib))

	doc := fixtureDocument([]int{1, 2, 3, 4, factsMovie})
	doc.Anime[2].Last.Regular = 2
	doc.Anime[2].Episodes = []mapread.Run{{Kind: mapread.Regular, Start: 1, End: 2, TVDB: &[]mapread.Target{{Season: 0, Episode: 1}}}}
	up.setMapping(t, doc)
	held := func(id int) fakeSeries {
		c := fixtureCopy{ID: id, Group: bestGroup, Size: gib}
		return fakeSeries{Title: c.title(), Files: []fakeFile{c.file()}, ID: id, TVDBID: id * 100}
	}
	special := fakeFile{ID: 31, Path: "Series 3 - S00E01 [A].mkv", Group: "A", Size: gib}
	linked := held(4)
	linked.AniListIDs = []int{997, 998}
	up.setSeries(held(1), held(2), fakeSeries{Title: "Series 3", ID: 3, TVDBID: 300, Files: []fakeFile{special}, Episodes: []fakeEpisode{
		{ID: 301, Number: 1, FileID: 31}, {ID: 302, Number: 2}, {ID: 303, Season: 1, Number: 1},
	}}, linked)
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed {
		t.Fatalf("the full check failed: %+v", rep)
	}

	copies := copyByEntry(p.libraryCopies(t, owner))
	got := copies["1 sonarr"]
	notes := map[string][]wire.ReleaseNote{}
	for _, r := range got.SeaDex {
		notes[r.Group] = r.Notes
	}
	if want := map[string][]wire.ReleaseNote{
		bestGroup: nil,
		"Cut":     {wire.NoteBroken, wire.NoteIncomplete, wire.NoteFiltered},
		"Wrong":   {wire.NoteURLError, wire.NoteUnobtainable},
		"Where":   {wire.NoteUnknownTracker, wire.NoteUnobtainable},
	}; !reflect.DeepEqual(notes, want) {
		t.Errorf("notes = %v, want %v", notes, want)
	}
	if got.HiddenAnimeBytes != 1 || copies["2 sonarr"].HiddenAnimeBytes != 0 {
		t.Errorf("hidden AnimeBytes bests = %d and %d, want 1 and 0", got.HiddenAnimeBytes, copies["2 sonarr"].HiddenAnimeBytes)
	}
	if h := copies["2 sonarr"].Holds; h.Revision != "v1" || h.NewestRevision != "v2" {
		t.Errorf("entry 2 = %+v, want v1 held of the newest v2", copies["2 sonarr"])
	}
	if h := got.Holds; h.NewestRevision != "" {
		t.Errorf("a copy at the best revision names the newest %q, want none", h.NewestRevision)
	}
	if s := copies["3 sonarr"].Scope; s.Kind != "episodes" || !reflect.DeepEqual(s.Missing, []wire.EpisodeRef{{Season: 0, Episode: 2}}) {
		t.Errorf("entry 3's scope = %+v, want its episodes with S00E02 missing", s)
	}
	if c := copies["4 sonarr"]; c.Verdict != wire.VerdictWithheld || !reflect.DeepEqual(c.SeriesAniListIDs, []wire.SafeInt{997, 998}) {
		t.Errorf("entry 4 = %s with %v, want withheld with Sonarr's two entries", c.Verdict, c.SeriesAniListIDs)
	}
}
