package indexer

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestASeasonByTheEntrysCount: a pack whose names carry no number this app reads
// is the entry's season when its videos are as many as the entry's episodes,
// and the entry's part of a season it shares.
func TestASeasonByTheEntrysCount(t *testing.T) {
	files := func(n int) seadex.Torrent {
		var names []string
		for i := range n {
			names = append(names, fmt.Sprintf("Show Title %c.mkv", 'A'+i))
		}
		return filesTorrent(names...)
	}
	entry := func(ranges ...SeasonRange) EntryInfo {
		return EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Season: 1, SeasonKnown: true, Seasons: ranges}
	}
	whole := entry(SeasonRange{Season: 1, First: 1, Last: 12, Episode: 1})
	half := entry(SeasonRange{Season: 1, First: 1, Last: 12, Episode: 13, Part: true})
	unresolved := whole
	unresolved.SeasonKnown = false
	for name, tc := range map[string]struct {
		want  string
		info  EntryInfo
		files int
	}{
		"as many":              {info: whole, files: 12, want: "Show S01 [G]"},
		"as many, a part":      {info: half, files: 12, want: "Show S01E13-E24 [G]"},
		"one missing":          {info: whole, files: 11, want: "Show [G]"},
		"with extras":          {info: whole, files: 23, want: "Show S01 [G]"},
		"twice as many":        {info: whole, files: 24, want: "Show [G]"},
		"no season resolved":   {info: unresolved, files: 12, want: "Show [G]"},
		"an entry of one":      {info: entry(SeasonRange{Season: 1, First: 1, Last: 1, Episode: 1}), files: 1, want: "Show [G]"},
		"no ranges in the map": {info: entry(), files: 12, want: "Show [G]"},
	} {
		t.Run(name, func(t *testing.T) {
			tor := files(tc.files)
			if got := synthesizeTitle(&tor, &tc.info, true); got != tc.want {
				t.Errorf("RSS title = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestAPartOfASeasonNeedsItsEpisodes: a pack of an entry that shares its season
// is labeled with the episodes its files are, wherever they count from, with the
// season when it holds more than the entry, and with nothing when its numbers do
// not tell.
func TestAPartOfASeasonNeedsItsEpisodes(t *testing.T) {
	info := EntryInfo{
		Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Season: 1, SeasonKnown: true,
		Seasons: []SeasonRange{{Season: 1, First: 1, Last: 2, Episode: 15, Part: true}, {Season: 1, First: 3, Last: 4, Episode: 13, Part: true}},
	}
	for name, tc := range map[string]struct {
		want  string
		files []string
	}{
		"the entry's numbers":          {files: []string{"Show - 01.mkv", "Show - 02.mkv", "Show - 03.mkv", "Show - 04.mkv"}, want: "Show S01E13-E16 [G]"},
		"TVDB's numbers":               {files: []string{"Show S01E13.mkv", "Show S01E14.mkv", "Show S01E15.mkv", "Show S01E16.mkv"}, want: "Show S01E13-E16 [G]"},
		"numbers of the whole series":  {files: []string{"Show - 51.mkv", "Show - 52.mkv", "Show - 53.mkv", "Show - 54.mkv"}, want: "Show S01E13-E16 [G]"},
		"a file of two episodes":       {files: []string{"Show S01E13-E14.mkv", "Show S01E15-E16.mkv"}, want: "Show S01E13-E16 [G]"},
		"as many files, more episodes": {files: []string{"Show S01E13-E14.mkv", "Show S01E15.mkv", "Show S01E16.mkv", "Show S01E17.mkv"}, want: "Show S01 [G]"},
		"a part of the part":           {files: []string{"Show S01E14.mkv", "Show S01E15.mkv"}, want: "Show S01E14-E15 [G]"},
		"the whole season and more":    {files: []string{"Show S01E12.mkv", "Show S01E13.mkv", "Show S01E14.mkv", "Show S01E15.mkv", "Show S01E16.mkv"}, want: "Show S01 [G]"},
		"numbers that count two ways":  {files: []string{"Show S01E13.mkv", "Show - 03.mkv"}, want: "Show [G]"},
		"two seasons named":            {files: []string{"Show S02E01.mkv", "Show - 02.mkv"}, want: "Show [G]"},
		"beside the part":              {files: []string{"Show S01E14.mkv", "Show S01E15.mkv", "Show S01E16.mkv", "Show S01E17.mkv"}, want: "Show [G]"},
		"a gap":                        {files: []string{"Show - 01.mkv", "Show - 02.mkv", "Show - 03.mkv", "Show - 05.mkv"}, want: "Show [G]"},
	} {
		t.Run(name, func(t *testing.T) {
			tor := filesTorrent(tc.files...)
			if got := synthesizeTitle(&tor, &info, true); got != tc.want {
				t.Errorf("RSS title = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestAnEpisodeKeepsTheSeasonThatIsResolved: an owner's own mapping that puts an
// entry on another season than the map's ranges keeps the file's episode.
func TestAnEpisodeKeepsTheSeasonThatIsResolved(t *testing.T) {
	info := EntryInfo{
		Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Season: 3, SeasonKnown: true,
		Seasons: []SeasonRange{{Season: 2, First: 1, Last: 12, Episode: 13}},
	}
	for file, want := range map[string]string{"Show S01E04.mkv": "Show S03E04 [G]", "Show - 04.mkv": "Show [G]"} {
		tor := filesTorrent(file)
		if got := synthesizeTitle(&tor, &info, true); got != want {
			t.Errorf("RSS title of %q = %q, want %q", file, got, want)
		}
	}
	// With no season resolved, a number that is TVDB's already stays.
	long := EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 2, First: 9, Last: 30, Episode: 1}, {Season: 16, First: 579, Last: 628, Episode: 1}}}
	tor := filesTorrent("Show S16E12.mkv")
	if got, want := synthesizeTitle(&tor, &long, true), "Show S16E12 [G]"; got != want {
		t.Errorf("RSS title = %q, want %q", got, want)
	}
}

// TestAPartOfAWholeSeasonIsItsEpisodes: a pack of some of a season's episodes,
// one run, is offered as those; with a gap, or with files that do not tell, as
// the season.
func TestAPartOfAWholeSeasonIsItsEpisodes(t *testing.T) {
	info := EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Season: 4, SeasonKnown: true, Seasons: []SeasonRange{{Season: 4, First: 1, Last: 4, Episode: 1}}}
	unnumbered := info
	unnumbered.Seasons = nil
	for name, tc := range map[string]struct {
		want  string
		info  EntryInfo
		files []string
	}{
		"the end of it":         {info: info, files: []string{"Show S04E03.mkv", "Show S04E04.mkv"}, want: "Show S04E03-E04 [G]"},
		"the entry's numbers":   {info: info, files: []string{"Show - 01.mkv", "Show - 02.mkv", "Show - 03.mkv"}, want: "Show S04E01-E03 [G]"},
		"all of it":             {info: info, files: []string{"Show S04E01.mkv", "Show S04E02.mkv", "Show S04E03.mkv", "Show S04E04.mkv"}, want: "Show S04 [G]"},
		"more than the map":     {info: info, files: []string{"Show S04E01.mkv", "Show S04E02.mkv", "Show S04E03.mkv", "Show S04E04.mkv", "Show S04E05.mkv"}, want: "Show S04 [G]"},
		"a gap":                 {info: info, files: []string{"Show S04E01.mkv", "Show S04E03.mkv"}, want: "Show S04 [G]"},
		"a file with no token":  {info: info, files: []string{"Show S04E01.mkv", "Show S04E02.mkv", "Show Finale.mkv"}, want: "Show S04 [G]"},
		"no numbers in the map": {info: unnumbered, files: []string{"Show S04E03.mkv", "Show S04E04.mkv"}, want: "Show S04 [G]"},
	} {
		t.Run(name, func(t *testing.T) {
			tor := filesTorrent(tc.files...)
			if got := synthesizeTitle(&tor, &tc.info, true); got != tc.want {
				t.Errorf("RSS title = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestABareNumberCanBeTVDBs: a number above the entry's own count that is one of
// its TVDB episodes is that episode; one above both counts the whole series.
func TestABareNumberCanBeTVDBs(t *testing.T) {
	info := EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Season: 2, SeasonKnown: true, Seasons: []SeasonRange{{Season: 2, First: 1, Last: 12, Episode: 13, Part: true}}}
	for file, want := range map[string]string{"[G] Show S2 - 13.mkv": "Show S02E13 [G]", "Show - 24.mkv": "Show S02E24 [G]", "Show - 12.mkv": "Show S02E24 [G]", "Show - 25.mkv": "Show - 25 [G]"} {
		tor := filesTorrent(file)
		if got := synthesizeTitle(&tor, &info, true); got != want {
			t.Errorf("RSS title of %q = %q, want %q", file, got, want)
		}
	}
}

// TestANumberInAGapHasNoPlace: an entry episode the map puts nowhere is not
// TVDB's episode of that number.
func TestANumberInAGapHasNoPlace(t *testing.T) {
	info := EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Season: 2, SeasonKnown: true, Seasons: []SeasonRange{{Season: 2, First: 1, Last: 1, Episode: 2}, {Season: 2, First: 3, Last: 3, Episode: 4}}}
	tor := filesTorrent("Show - 02.mkv")
	if got, want := synthesizeTitle(&tor, &info, true), "Show [G]"; got != want {
		t.Errorf("RSS title = %q, want %q", got, want)
	}
}

// TestAPartWithTwoEpisodesInOne: two entry episodes on one TVDB episode count
// it once when the pack is the whole entry; a missing half, and a missing
// episode, leave no place.
func TestAPartWithTwoEpisodesInOne(t *testing.T) {
	half := EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Season: 1, SeasonKnown: true, Seasons: []SeasonRange{
		{Season: 1, First: 1, Last: 1, Episode: 13, Part: true}, {Season: 1, First: 2, Last: 2, Episode: 13, Part: true}, {Season: 1, First: 3, Last: 3, Episode: 14, Part: true}, {Season: 1, First: 4, Last: 4, Episode: 14, Part: true},
	}}
	pack := filesTorrent("Show - 01.mkv", "Show - 02.mkv", "Show - 04.mkv")
	if got, want := synthesizeTitle(&pack, &half, true), "Show [G]"; got != want {
		t.Errorf("without a half: RSS title = %q, want %q", got, want)
	}
	for next, want := range map[int]string{14: "Show S01E13-E15 [G]", 15: "Show [G]"} {
		info := EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Season: 1, SeasonKnown: true, Seasons: []SeasonRange{
			{Season: 1, First: 1, Last: 1, Episode: 13, Part: true}, {Season: 1, First: 2, Last: 2, Episode: 13, Part: true}, {Season: 1, First: 3, Last: 4 - (next - 14), Episode: next, Part: true},
		}}
		files := []string{"Show - 01.mkv", "Show - 02.mkv", "Show - 03.mkv", "Show - 04.mkv"}[:4-(next-14)]
		tor := filesTorrent(files...)
		if got := synthesizeTitle(&tor, &info, true); got != want {
			t.Errorf("next %d: RSS title = %q, want %q", next, got, want)
		}
	}
}

// TestABareNumberOfTwoSeasonsHasNoPlace: an entry episode the map puts on two
// seasons is on neither for certain.
func TestABareNumberOfTwoSeasonsHasNoPlace(t *testing.T) {
	info := EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 6, Episode: 1}, {Season: 2, First: 3, Last: 6, Episode: 5}}}
	for file, want := range map[string]string{"Show - 02.mkv": "Show S01E02 [G]", "Show - 03.mkv": "Show [G]", "Show S02E05.mkv": "Show S02E05 [G]"} {
		tor := filesTorrent(file)
		if got := synthesizeTitle(&tor, &info, true); got != want {
			t.Errorf("RSS title of %q = %q, want %q", file, got, want)
		}
	}
}

// TestAFileNameGetsTheMapsEpisode: with no title known, the file's name carries
// the map's episode in place of its own.
func TestAFileNameGetsTheMapsEpisode(t *testing.T) {
	info := EntryInfo{TvdbID: routedTvdbID, Season: 1, SeasonKnown: true, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12, Episode: 13, Part: true}}}
	for file, want := range map[string]string{
		"[G] Show - 03 (1080p).mkv": "[G] Show S01E15 (1080p)", "Show S01E03 (1080p) [G].mkv": "Show S01E15 (1080p) [G]",
	} {
		tor := filesTorrent(file)
		if got := derivedTitle(&tor, &info, true); got != want {
			t.Errorf("derivedTitle(%q) = %q, want %q", file, got, want)
		}
	}
}

// TestASeasonWithItsSpecialIsTheSeason: a pack that SeaDex lists under a season
// and under a special of the same series is offered as the season, in RSS and to
// every owner in a search, whichever entry comes first; a film's own item keeps
// the film's title.
func TestASeasonWithItsSpecialIsTheSeason(t *testing.T) {
	season := EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}
	ova := offeredSpecial(true, 1, 5)
	ova.Title = "Show OVA"
	film := ova
	film.Title, film.Year, film.Kind = "Show the Movie", 2014, KindMovie
	other := ova
	other.TvdbID++
	seasonFilm := film
	seasonFilm.Season, seasonFilm.TwinEpisodes, seasonFilm.TwinEntryEpisodes = 1, nil, 0
	long := season
	long.Seasons = []SeasonRange{{Season: 1, First: 1, Last: 12, Episode: 1}}
	short := season
	short.Seasons = []SeasonRange{{Season: 1, First: 1, Last: 2, Episode: 1}}
	pack := []string{"Show - 01 (1080p).mkv", "Show - 02 (1080p).mkv", "Show OVA (1080p).mkv"}
	for name, tc := range map[string]struct {
		rss, movies, search string
		files               []string
		infos               []EntryInfo
	}{
		"the special first":        {files: pack, infos: []EntryInfo{ova, season}, rss: "Show S01 1080p [G]", search: "Show S01 1080p [G]"},
		"the season first":         {files: pack, infos: []EntryInfo{season, ova}, rss: "Show S01 1080p [G]", search: "Show S01 1080p [G]"},
		"a film first":             {files: pack, infos: []EntryInfo{film, season}, rss: "Show S01 1080p [G]", movies: "Show the Movie (2014) 1080p [G]", search: "Show S01 1080p [G]"},
		"a film last":              {files: pack, infos: []EntryInfo{season, film}, rss: "Show S01 1080p [G]", movies: "Show the Movie (2014) 1080p [G]", search: "Show S01 1080p [G]"},
		"as many specials":         {files: []string{"Show EP01 (1080p).mkv", "Show EP02 (1080p).mkv", "Show OVA (1080p).mkv"}, infos: []EntryInfo{short, offeredSpecial(true, 3, 5, 6, 7)}, rss: "Show S01 1080p [G]", search: "Show S01 1080p [G]"},
		"a film on the season":     {files: pack, infos: []EntryInfo{seasonFilm, ova, season}, rss: "Show S01 1080p [G]", movies: "Show the Movie (2014) 1080p [G]", search: "Show S01 1080p [G]"},
		"the special alone":        {files: []string{"Show OVA - 01 (1080p).mkv", "Show OVA - 02 (1080p).mkv"}, infos: []EntryInfo{long, offeredSpecial(true, 2, 5, 6)}, rss: "Show 1080p [G]"},
		"a special as long":        {files: []string{"Show - 01 (1080p).mkv", "Show - 02 (1080p).mkv"}, infos: []EntryInfo{short, offeredSpecial(true, 2, 5, 6)}, rss: "Show S01 1080p [G]", search: "Show S01 1080p [G]"},
		"a special of another one": {files: pack, infos: []EntryInfo{other, season}, rss: "Show OVA 1080p [G]"},
		"two seasons":              {files: pack, infos: []EntryInfo{ova, season, {Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Season: 2, SeasonKnown: true}}, rss: "Show OVA 1080p [G]"},
		"one file":                 {files: []string{"Show - 05 (1080p).mkv"}, infos: []EntryInfo{season, ova}, rss: "Show 1080p [G]"},
	} {
		t.Run(name, func(t *testing.T) {
			tor := filesTorrent(tc.files...)
			tor.Tracker, tor.URL = "Nyaa", "https://nyaa.si/view/5"
			var entries []seadex.Entry
			for i := range tc.infos {
				entries = append(entries, seadex.Entry{AniListID: i + 1, Torrents: []seadex.Torrent{tor}})
			}
			infoFor := func(id int) EntryInfo { return tc.infos[id-1] }
			path := filepath.Join(t.TempDir(), "feed.json")
			seedEmptyFeed(t, path)
			rebuildWith(t, newTestWriter(t, path, "", false), time.Now().UTC(), entries, infoFor)
			if got := titlesOf(served(t, path, requesterTV)); !slices.Equal(got, []string{tc.rss}) {
				t.Errorf("RSS for Sonarr = %q, want %q", got, tc.rss)
			}
			if got := titlesOf(served(t, path, requesterMovies)); tc.movies != "" && !slices.Equal(got, []string{tc.movies}) {
				t.Errorf("RSS for Radarr = %q, want %q", got, tc.movies)
			}
			owners := ownershipOf(entries, infoFor)
			if len(owners) != len(tc.infos) {
				t.Errorf("%d owners, want %d", len(owners), len(tc.infos))
			}
			for owner, releases := range owners {
				if got := releases[0].Title; got != tc.search {
					t.Errorf("owner %s: search title = %q, want %q", owner, got, tc.search)
				}
			}
		})
	}
}

// TestTwoEntriesDisagreeOnAnEpisode: a release two entries place on different
// episodes is titled with neither's; two whole seasons are no conflict.
func TestTwoEntriesDisagreeOnAnEpisode(t *testing.T) {
	half := func(episode int) EntryInfo {
		return EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Season: 1, SeasonKnown: true, Seasons: []SeasonRange{{Season: 1, First: 1, Last: 12, Episode: episode, Part: true}}}
	}
	season := func(n int) EntryInfo {
		return EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Season: n, SeasonKnown: true}
	}
	for name, tc := range map[string]struct {
		files []string
		infos []EntryInfo
		want  string
	}{
		"two episodes": {files: []string{"Show - 03 (1080p).mkv"}, infos: []EntryInfo{half(1), half(13)}, want: "Show 1080p [G]"},
		"one episode":  {files: []string{"Show - 03 (1080p).mkv"}, infos: []EntryInfo{half(13), half(13)}, want: "Show S01E15 1080p [G]"},
		"two seasons":  {files: []string{"Show - 01 (1080p).mkv", "Show - 02 (1080p).mkv"}, infos: []EntryInfo{season(1), season(2)}, want: "Show S01 1080p [G]"},
	} {
		t.Run(name, func(t *testing.T) {
			tor := filesTorrent(tc.files...)
			tor.Tracker, tor.URL = "Nyaa", "https://nyaa.si/view/5"
			var entries []seadex.Entry
			for i := range tc.infos {
				entries = append(entries, seadex.Entry{AniListID: i + 1, Torrents: []seadex.Torrent{tor}})
			}
			path := filepath.Join(t.TempDir(), "feed.json")
			seedEmptyFeed(t, path)
			rebuildWith(t, newTestWriter(t, path, "", false), time.Now().UTC(), entries, func(id int) EntryInfo { return tc.infos[id-1] })
			if got := titlesOf(served(t, path, requesterTV)); !slices.Equal(got, []string{tc.want}) {
				t.Errorf("RSS = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestACompleteTitleTakesNothingFromTheTracker: a full pass asks no tracker about a row
// whose own title is complete, and a tracker title an earlier pass cached does
// not change it; a row without a quality is asked about and takes that alone.
func TestACompleteTitleTakesNothingFromTheTracker(t *testing.T) {
	const cached, asked = "[G] Show S02 [BD 720p]", "[G] Show S09 (BD 1080p)"
	mock, srv := newHarvestMock(func(int) string { return torznabBody(torznabItem(asked, "https://nyaa.si/view/2")) })
	defer srv.Close()
	entries := []seadex.Entry{
		nyaaEntry(1, 1, true, "Show - S01E01 (WEB-DL 1080p) [G].mkv"),
		nyaaEntry(2, 2, true, "Show - S01E02 [G].mkv"),
	}
	path := filepath.Join(t.TempDir(), "feed.json")
	writeSnapshotFile(t, path, &snapshot{Owners: owns(), Published: map[string]bool{}, Titles: map[string]string{"nyaa:1": cached}})
	w := NewFeedWriter(onStore(t, path, &FeedWriterConfig{Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "k"})}), nil, srv.Client())
	info := FeedInfo{Entry: func(int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID, Title: "Show"} }}
	if err := w.rebuild(t.Context(), entries, info); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	feed := readSnapshotFile(t, path).NyaaFeed
	if got, want := journalItemForKey(t, feed, "nyaa:1").Title, "Show S01E01 1080p WEB-DL"; got != want {
		t.Errorf("the complete title = %q, want %q", got, want)
	}
	if got, want := journalItemForKey(t, feed, "nyaa:2").Title, "Show S01E02 1080p BluRay"; got != want {
		t.Errorf("the title without a quality = %q, want %q", got, want)
	}
	if n := mock.calls(); n != 1 {
		t.Errorf("the pass sent %d queries, want 1: none for the complete title", n)
	}
}

// TestCompleted: a title of this app takes from the tracker's title the
// resolution, source and Remux it lacks and nothing else, beside its placement,
// or before the group where it has none.
func TestCompleted(t *testing.T) {
	for name, tc := range map[string]struct{ own, tracker, want string }{
		"a source":                           {"Show S01 1080p FLAC [G]", "[G] Show 2 (BD 1080p HEVC FLAC)", "Show S01 BluRay 1080p FLAC [G]"},
		"AnimeBytes' web field":              {"Show S01 1080p [G]", "[G] Show S01 [Web][MKV][h265 10-bit][1080p]", "Show S01 WEB-DL 1080p [G]"},
		"a source and Remux":                 {"Show S01E05 1080p [G]", "[G] Show - 05 [BD Remux 1080p]", "Show S01E05 BluRay Remux 1080p [G]"},
		"the whole quality":                  {"Show S02 [G]", "Show Season 3 720p WEB-DL-G", "Show S02 720p WEB-DL [G]"},
		"a DVD":                              {"Show S01 [G]", "[G] Show (DVD)", "Show S01 DVD [G]"},
		"beside a bare number":               {"Show - 05 [G]", "[G] Show - 05 (WEB 1080p)", "Show - 05 1080p WEB-DL [G]"},
		"past a number of the show's name":   {"Show - 100 Years Quest S02 [G]", "[G] Show (BD 1080p)", "Show - 100 Years Quest S02 1080p BluRay [G]"},
		"beside a run of specials":           {"Show S00E13-E15 [G]", "[G] Show Movies (BD 1080p)", "Show S00E13-E15 1080p BluRay [G]"},
		"a name with dots":                   {"Show.S01E15.1080p", "Show.S01E03.1080p.BluRay-G", "Show.S01E15 BluRay.1080p"},
		"a film":                             {"Film (2014) [G]", "[G] Film (2014) (BD Remux 1080p)", "Film (2014) 1080p BluRay Remux [G]"},
		"a film with no group":               {"Film (2014)", "Film 1080p BluRay-G", "Film (2014) 1080p BluRay"},
		"beside the files' own Remux":        {"Redline (2009) Remux Dual Audio [hydes]", "[hydes] Redline (BD 1080p) [Dual Audio]", "Redline (2009) Remux Dual Audio 1080p BluRay [hydes]"},
		"a source with no resolution":        {"Show S01 [G]", "[G] Show (BD)", "Show S01 [G]"},
		"another resolution":                 {"Show S01 1080p [G]", "[G] Show (BD 720p)", "Show S01 1080p [G]"},
		"nothing the tracker's title states": {"Show S01 1080p [G]", "[G] Show - 01~12", "Show S01 1080p [G]"},
		"Remux beside the same source":       {"Show S01 1080p BluRay [G]", "[G] Show (BD Remux 1080p)", "Show S01 Remux 1080p BluRay [G]"},
		"a complete title":                   {"Show S01 1080p WEB-DL [G]", "[G] Show S04 (BD Remux 1080p)", "Show S01 1080p WEB-DL [G]"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := completed(tc.own, tc.tracker, false); got != tc.want {
				t.Errorf("completed(%q, %q) = %q, want %q", tc.own, tc.tracker, got, tc.want)
			}
		})
	}
	long := "Show S01 " + strings.Repeat("x", maxPersistedFieldBytes-9)
	if got := completed(long, "[G] Show (BD 1080p)", false); got != long {
		t.Errorf("a title at the field cap grew to %d bytes, want it unchanged", len(got))
	}
}

// TestCompleteTitle: a resolution and a source, or a DVD, is a quality; a
// resolution alone reads as HDTV and a source alone as nothing.
func TestCompleteTitle(t *testing.T) {
	for title, want := range map[string]bool{
		"Show S01 1080p BluRay [G]": true, "Show S01 DVD [G]": true, "Show S01 1080p [G]": false, "Show S01 BluRay [G]": false, "Show S01 [G]": false,
	} {
		if got := completeTitle(title, false); got != want {
			t.Errorf("completeTitle(%q) = %v, want %v", title, got, want)
		}
	}
}

// TestSearchServesTheAgreedTitle: Sonarr gets the title the holders agree on
// with the tracker's quality, whatever the tracker's title reads as, else the
// tracker's; Radarr always the tracker's.
func TestSearchServesTheAgreedTitle(t *testing.T) {
	const tracker = "[X] Mob Psycho - 100 (BD 1080p)"
	for name, tc := range map[string]struct {
		agreed, want string
		class        requester
	}{
		"Sonarr":                      {agreed: "Mob Psycho 100 S03 x265 [X]", class: requesterTV, want: "Mob Psycho 100 S03 1080p BluRay x265 [X]"},
		"a request that names no app": {agreed: "Mob Psycho 100 S03 x265 [X]", class: requesterAny, want: "Mob Psycho 100 S03 1080p BluRay x265 [X]"},
		"no agreed title":             {class: requesterTV, want: tracker},
		"Radarr":                      {agreed: "Mob Psycho 100 S03 x265 [X]", class: requesterMovies, want: tracker},
	} {
		t.Run(name, func(t *testing.T) {
			got := titlesOf(servedResults([]searchResult{{Title: tracker, agreed: tc.agreed, original: true}}, tc.class))
			if !slices.Equal(got, []string{tc.want}) {
				t.Errorf("served %q, want %q", got, tc.want)
			}
		})
	}
}

// TestTakeTracker: a row completes its own titles, the twin's too; a series row
// that places nothing is served under the tracker's title, a film's never.
func TestTakeTracker(t *testing.T) {
	const raw = "[G] Show Season 2 (BD 1080p)"
	for name, tc := range map[string]struct{ row, want journalItem }{
		"a series with a place":    {row: journalItem{item: item{Title: "Show S03 [G]"}, NonFilm: true}, want: journalItem{item: item{Title: "Show S03 1080p BluRay [G]"}, NonFilm: true}},
		"a place before a bracket": {row: journalItem{item: item{Title: "[G] Show S01E05[1080p]"}, NonFilm: true}, want: journalItem{item: item{Title: "[G] Show S01E05 BluRay[1080p]"}, NonFilm: true}},
		"a place in the group":     {row: journalItem{item: item{Title: "Show [G S02]"}, NonFilm: true}, want: journalItem{item: item{Title: raw}, NonFilm: true}},
		"a place in brackets":      {row: journalItem{item: item{Title: "Show (S01) [G]"}, NonFilm: true}, want: journalItem{item: item{Title: "Show (S01 1080p BluRay) [G]"}, NonFilm: true}},
		"a series with none":       {row: journalItem{item: item{Title: "Show [G]"}, NonFilm: true}, want: journalItem{item: item{Title: raw}, NonFilm: true}},
		"a film with Sonarr's own": {row: journalItem{item: item{Title: "Film (2014) [G]", GUID: "g", SonarrTitle: "Show S00E05 [G]", SonarrGUID: "g#sonarr"}}, want: journalItem{item: item{Title: "Film (2014) 1080p BluRay [G]", GUID: "g", SonarrTitle: "Show S00E05 1080p BluRay [G]", SonarrGUID: "g#sonarr"}}},
	} {
		t.Run(name, func(t *testing.T) {
			got := tc.row
			got.takeTracker(raw, &seadex.Torrent{})
			if got.Title != tc.want.Title || got.SonarrTitle != tc.want.SonarrTitle || got.SonarrGUID != tc.want.SonarrGUID {
				t.Errorf("row = (%q, %q, %q), want (%q, %q, %q)", got.Title, got.SonarrTitle, got.SonarrGUID, tc.want.Title, tc.want.SonarrTitle, tc.want.SonarrGUID)
			}
		})
	}
}
