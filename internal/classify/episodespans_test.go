package classify

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestEpisodeSpans: a torrent whose files do not surely state their episodes gives
// none, and takes none from the torrents beside it.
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
		torrents []seadex.Torrent
		want     []payload.EpisodeSpan
	}{
		"a season with its special":   {[]seadex.Torrent{torrent("Show - S02E01 [G].mkv", "Show - S02E02 [G].mkv", "Show - S00E03 [G].mkv")}, []payload.EpisodeSpan{span(2, 1), span(2, 2), span(0, 3)}},
		"two releases":                {[]seadex.Torrent{torrent("[G] Show - 51.mkv"), torrent("[H] Show - 52v2.mkv")}, []payload.EpisodeSpan{span(payload.AbsoluteSeason, 51), span(payload.AbsoluteSeason, 52)}},
		"names without numbers":       {[]seadex.Torrent{torrent("Show EP01 [G].mkv", "Show EP02 [G].mkv")}, nil},
		"one name without a number":   {[]seadex.Torrent{torrent("Show - S01E01 [G].mkv", "Show Finale [G].mkv")}, nil},
		"numbers that restart":        {[]seadex.Torrent{torrent("One/Show - 01 [G].mkv", "One/Show - 02 [G].mkv", "Two/Show - 01 [G].mkv")}, nil},
		"an episode in two cuts":      {[]seadex.Torrent{torrent("Show - S01E01 [G].mkv", "Show - S01E01 (Extended) [G].mkv")}, nil},
		"several seasons":             {[]seadex.Torrent{torrent("Show - S01E01 [G].mkv", "Show - S02E01 [G].mkv")}, nil},
		"no files":                    {[]seadex.Torrent{{}}, nil},
		"a sure one and one in doubt": {[]seadex.Torrent{torrent("Show EP01 [G].mkv"), torrent("Show - S01E04 [H].mkv")}, []payload.EpisodeSpan{span(1, 4)}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := EpisodeSpans(tc.torrents); !slices.Equal(got, tc.want) {
				t.Errorf("EpisodeSpans = %v, want %v", got, tc.want)
			}
		})
	}
}
