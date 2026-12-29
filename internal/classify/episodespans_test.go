package classify

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestEpisodeSpans: a torrent whose files do not surely state their episodes gives
// none.
func TestEpisodeSpans(t *testing.T) {
	torrent := func(names ...string) seadex.Torrent {
		var tor seadex.Torrent
		for _, name := range names {
			tor.Files = append(tor.Files, seadex.File{Name: name, Length: 1000})
		}
		return tor
	}
	span := func(season, episode int) payload.EpisodeSpan {
		return payload.EpisodeSpan{Season: season, First: episode, Last: episode}
	}
	for name, tc := range map[string]struct {
		torrent seadex.Torrent
		want    []payload.EpisodeSpan
	}{
		"a season with its special":   {torrent("Show - S02E01 [G].mkv", "Show - S02E02 [G].mkv", "Show - S00E03 [G].mkv"), []payload.EpisodeSpan{span(2, 1), span(2, 2), span(0, 3)}},
		"numbered through the series": {torrent("[G] Show - 51.mkv", "[G] Show - 52v2.mkv"), []payload.EpisodeSpan{span(payload.AbsoluteSeason, 51), span(payload.AbsoluteSeason, 52)}},
		"two numberings":              {torrent("Show - S02E01 [G].mkv", "[G] Show - 14.mkv"), nil},
		"names without numbers":       {torrent("Show Part A [G].mkv", "Show Part B [G].mkv"), nil},
		"one name without a number":   {torrent("Show - S01E01 [G].mkv", "Show Finale [G].mkv"), nil},
		"numbers that restart":        {torrent("One/Show - 01 [G].mkv", "One/Show - 02 [G].mkv", "Two/Show - 01 [G].mkv"), nil},
		"an episode in two cuts":      {torrent("Show - S01E01 [G].mkv", "Show - S01E01 (Extended) [G].mkv"), nil},
		"several seasons":             {torrent("Show - S01E01 [G].mkv", "Show - S02E01 [G].mkv"), []payload.EpisodeSpan{span(1, 1), span(2, 1)}},
		"seasons in folders":          {torrent("Season 1/Show - 01 [G].mkv", "Season 2/Show - 01 [G].mkv"), nil},
		"marked broken":               {seadex.Torrent{Tags: []string{"Broken"}, Files: torrent("Show - S01E01 [G].mkv").Files}, nil},
		"no files":                    {seadex.Torrent{}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			if got := EpisodeSpans(&tc.torrent); !slices.Equal(got, tc.want) {
				t.Errorf("EpisodeSpans = %v, want %v", got, tc.want)
			}
		})
	}
}
