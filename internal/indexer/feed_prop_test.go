package indexer

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"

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
		if got, want := derivedTitle(single, &EntryInfo{TvdbID: routedTvdbID}, true), firstName[:len(firstName)-len(".mkv")]; got != want {
			t.Fatalf("derivedTitle(single episode) = %q, want %q", got, want)
		}

		pack := &seadex.Torrent{Files: []seadex.File{{Name: firstName}, {Name: secondName}}}
		if got := coveredEpisodes(pack.Files); got != 2 {
			t.Fatalf("coveredEpisodes(pack) = %d, want 2", got)
		}
		if got, want := derivedTitle(pack, &EntryInfo{TvdbID: routedTvdbID}, true), fmt.Sprintf("%s - S%02d [Grp]", title, season); got != want {
			t.Fatalf("derivedTitle(pack) = %q, want %q", got, want)
		}
	})
}

// TestTitleAuditServed_splicesTheEpisodeIntoAWholeSeasonTitleProperty pins the
// success side of the journal's season correction with expectations built
// apart from the reader: every generated title is one Sonarr's v4 and v5
// parsers read as a whole season, and every corrected title one they read as
// exactly the census's episode. A one-episode file list of any episode of the
// title's season (with no resolved season, the files' own season is the
// title's check: TestAnEditNeverKeepsASeasonTheFilesContradict) must turn the
// season token into that episode and leave every other byte as it was.
func TestTitleAuditServed_splicesTheEpisodeIntoAWholeSeasonTitleProperty(t *testing.T) {
	// The reader's set budget runs on time.Now, which a synctest bubble moves
	// only while every goroutine in it waits, so the box's load cuts no draw's
	// reads; regexp2's clock is started outside the bubbles first, and rapid
	// draws outside them (it reads the test's deadline).
	readTitle(context.Background(), "Show S01E01")
	rapid.Check(t, func(rt *rapid.T) {
		season := rapid.IntRange(1, 99).Draw(rt, "season")
		episode := rapid.IntRange(1, 999).Draw(rt, "episode")
		var head, tail string
		if rapid.Bool().Draw(rt, "dotted") {
			head = "Show.Name."
			tail = rapid.SampledFrom([]string{"", ".1080p.BluRay.x264-GRP", ".1080p.WEB-DL.AAC2.0.H.264-VARYG"}).Draw(rt, "tail")
		} else {
			head = rapid.SampledFrom([]string{"", "[Grp] "}).Draw(rt, "group") +
				rapid.SampledFrom([]string{"Show", "Michiko and Hatchin", "Attack on Titan", "\u9032\u6483\u306e\u5de8\u4eba", "Re:Zero kara Hajimeru Isekai Seikatsu"}).Draw(rt, "show") +
				rapid.SampledFrom([]string{" ", " - "}).Draw(rt, "separator")
			tail = rapid.SampledFrom([]string{"", " [1080p]", " 1080p BluRay Dual Audio [hchcsen]", " (BD 1080p x265 FLAC)", " [1080p][x265]-GRP"}).Draw(rt, "tail")
		}
		title := fmt.Sprintf("%sS%02d%s", head, season, tail)
		file := fmt.Sprintf("Show - S%02dE%02d.mkv", season, episode)
		e := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{Files: []seadex.File{{Name: file, Length: 1 << 30}}}}}
		var got string
		var r titleRead
		synctest.Test(t, func(t *testing.T) {
			check := testCheck(t)
			audit := titleAudit{census: censusOver(map[string][]curatedRef{"k": {{entry: e, torrent: &e.Torrents[0]}}}, routedInfo), check: check}
			got, _ = audit.served("k", title)
			r = check.read(got)
		})
		if want := fmt.Sprintf("%sS%02dE%02d%s", head, season, episode, tail); got != want {
			rt.Fatalf("served(%q) over %q = %q, want %q", title, file, got, want)
		}
		if p, ok := r.plain(); !ok || p.kind != placeEpisodes || p.season != season || p.first != episode || p.last != episode {
			rt.Fatalf("read(%q) = %+v (plain %v), want episode %d of season %d", got, p, ok, episode, season)
		}
	})
}
