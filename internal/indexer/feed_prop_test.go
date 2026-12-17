package indexer

import (
	"fmt"
	"testing"

	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"pgregory.net/rapid"
)

// TestDerivedTitle_preservesSingleEpisodesAndCollapsesPacksProperty is the
// every-PR randomized complement to the feed-title tables: for any generated
// title/season/episode pair, a single-episode torrent keeps its SxxExx title
// while a torrent spanning two distinct episodes is a real pack and collapses
// to the season.
func TestDerivedTitle_preservesSingleEpisodesAndCollapsesPacksProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		title := rapid.StringMatching(`[A-Za-z0-9]{1,24}`).
			Filter(func(s string) bool {
				// The title must not itself look like an episode marker or a
				// creditless-extra tag: derivedTitle/coveredEpisodes key on the
				// LAST matching token in a file name, and real fansub names put
				// the marker after the title, so a token-shaped title is outside
				// the domain this heuristic (documented best-effort) supports.
				return !payload.EpisodeToken.MatchString(s) && !payload.IsCreditlessExtra(s)
			}).
			Draw(t, "title")
		season := rapid.IntRange(1, 99).Draw(t, "season")
		first := rapid.IntRange(1, 8_000).Draw(t, "first_episode")
		second := first + rapid.IntRange(1, 1_000).Draw(t, "episode_gap")
		firstName := fmt.Sprintf("%s - S%02dE%02d [Grp].mkv", title, season, first)
		secondName := fmt.Sprintf("%s - S%02dE%02d [Grp].mkv", title, season, second)

		single := &seadex.Torrent{Files: []seadex.File{{Name: firstName}}}
		if got, want := derivedTitle(single, &EntryInfo{}), firstName[:len(firstName)-len(".mkv")]; got != want {
			t.Fatalf("derivedTitle(single episode) = %q, want %q", got, want)
		}

		pack := &seadex.Torrent{Files: []seadex.File{{Name: firstName}, {Name: secondName}}}
		if got := coveredEpisodes(pack.Files); got != 2 {
			t.Fatalf("coveredEpisodes(pack) = %d, want 2", got)
		}
		if got, want := derivedTitle(pack, &EntryInfo{}), fmt.Sprintf("%s - S%02d [Grp]", title, season); got != want {
			t.Fatalf("derivedTitle(pack) = %q, want %q", got, want)
		}
	})
}

// TestCorrectedTitle_splicesTheEpisodeIntoAWholeSeasonTitleProperty pins the
// success side of correctedTitle with expectations built apart from the
// reader: every generated title is one Sonarr's parser at 7ccafd3a reads as a
// whole season, and every corrected title one it reads as exactly the marker's
// episode (both domains checked against that parser for seasons 1 and 12 and
// episodes 7 and 123). A single-episode marker of the title's season must turn
// the season token into that episode token and leave every other byte as it was.
func TestCorrectedTitle_splicesTheEpisodeIntoAWholeSeasonTitleProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		season := rapid.IntRange(1, 99).Draw(t, "season")
		episode := rapid.IntRange(1, 999).Draw(t, "episode")
		var head, tail string
		if rapid.Bool().Draw(t, "dotted") {
			head = "Show.Name."
			tail = rapid.SampledFrom([]string{"", ".1080p.BluRay.x264-GRP", ".1080p.WEB-DL.AAC2.0.H.264-VARYG"}).Draw(t, "tail")
		} else {
			head = rapid.SampledFrom([]string{"", "[Grp] "}).Draw(t, "group") +
				rapid.SampledFrom([]string{"Show", "Michiko and Hatchin", "Attack on Titan", "\u9032\u6483\u306e\u5de8\u4eba", "Re:Zero kara Hajimeru Isekai Seikatsu"}).Draw(t, "show") +
				rapid.SampledFrom([]string{" ", " - "}).Draw(t, "separator")
			tail = rapid.SampledFrom([]string{"", " [1080p]", " 1080p BluRay Dual Audio [hchcsen]", " (BD 1080p x265 FLAC)", " [1080p][x265]-GRP"}).Draw(t, "tail")
		}
		title := fmt.Sprintf("%sS%02d%s", head, season, tail)
		marker := fmt.Sprintf("S%02dE%02d", season, episode)
		got, ok := correctedTitle(title, payload.ReadTitle(title), marker)
		if want := head + marker + tail; !ok || got != want {
			t.Fatalf("correctedTitle(%q, %q) = (%q, %v), want (%q, true)", title, marker, got, ok, want)
		}
		want := payload.Placement{Kind: payload.TitleEpisodes, Season: season, LastSeason: season, First: episode, Last: episode}
		if read := payload.ReadTitle(got).Placement; read != want {
			t.Fatalf("ReadTitle(%q) = %+v, want %+v", got, read, want)
		}
	})
}
