package indexer

import (
	"fmt"
	"path/filepath"
	"slices"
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
			names = append(names, fmt.Sprintf("Show EP%02d.mkv", i+1))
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
		"one more":             {info: whole, files: 13, want: "Show [G]"},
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

// TestAPartOfASeasonNeedsItsEpisodes: a pack is labeled with the entry's part of
// a season only when its files are that many episodes in one run, wherever they
// count from; any other pack gets the season.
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
		"a gap":                        {files: []string{"Show - 01.mkv", "Show - 02.mkv", "Show - 03.mkv", "Show - 05.mkv"}, want: "Show S01 [G]"},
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
			rebuildWith(t, newTestWriter(path, "", false), testReads, time.Now().UTC(), entries, func(id int) EntryInfo { return tc.infos[id-1] }, QuickPass)
			if got := titlesOf(served(t, path, requesterTV)); !slices.Equal(got, []string{tc.want}) {
				t.Errorf("RSS = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestStands: an own title says all Sonarr needs with a season or episode and a
// quality; a bare number, which may count the series, is no place.
func TestStands(t *testing.T) {
	for title, want := range map[string]bool{
		"Show S01 1080p BluRay [G]": true, "Show S01E05 1080p [G]": true, "Show S01E13-E24 720p [G]": true, "Show S00E03 DVD [G]": true, "Show S01E100 1080p [G]": true,
		"Show S01 [G]": false, "Show S01 BluRay [G]": false, "Show 1080p [G]": false, "Show - 05 1080p [G]": false, "S01 1080p": false, "": false,
	} {
		if got := stands(title); got != want {
			t.Errorf("stands(%q) = %v, want %v", title, got, want)
		}
	}
}

// TestAStandingTitleTakesNoTrackerTitle: a full pass asks no tracker about a row
// whose own title stands, and a tracker title an earlier pass cached does not
// replace it; a row without a quality is asked about and takes the answer.
func TestAStandingTitleTakesNoTrackerTitle(t *testing.T) {
	const cached, asked = "[G] Show S02 [1080p]", "[G] Show - S01E02 (1080p)"
	mock, srv := newHarvestMock(func(int) string { return torznabBody(torznabItem(asked, "https://nyaa.si/view/2")) })
	defer srv.Close()
	entries := []seadex.Entry{
		nyaaEntry(1, 1, true, "Show - S01E01 (1080p) [G].mkv"),
		nyaaEntry(2, 2, true, "Show - S01E02 [G].mkv"),
	}
	path := filepath.Join(t.TempDir(), "feed.json")
	writeSnapshotFile(t, path, &snapshot{Owners: owns(), Published: map[string]bool{}, Titles: map[string]string{"nyaa:1": cached}})
	w := NewFeedWriter(&FeedWriterConfig{Path: path, NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "k"}, nil, srv.Client())
	info := FeedInfo{Entry: func(int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID, Title: "Show"} }}
	if err := w.Rebuild(t.Context(), entries, info, FullPass); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	feed := readSnapshotFile(t, path).NyaaFeed
	if got, want := journalItemForKey(t, feed, "nyaa:1").Title, "Show S01E01 1080p"; got != want {
		t.Errorf("the standing title = %q, want its own %q", got, want)
	}
	if got := journalItemForKey(t, feed, "nyaa:2").Title; got != asked {
		t.Errorf("the title without a quality = %q, want the tracker's %q", got, asked)
	}
	if n := mock.calls(); n != 1 {
		t.Errorf("the pass sent %d queries, want 1: none for the standing title", n)
	}
}
