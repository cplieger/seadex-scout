package scout

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

const seasonEntryID = 20

// seasonSonarr serves series 7 with two season-1 episodes on files 90 and 91,
// beside a healthy series 8, so a failed file read on 7 leaves a partial walk.
type seasonSonarr struct {
	filesErr error
	fakeSonarr
}

func (f *seasonSonarr) EpisodeFiles(ctx context.Context, seriesID int) ([]sonarr.EpisodeFile, error) {
	if seriesID == 7 && f.filesErr != nil {
		return nil, f.filesErr
	}
	return f.fakeSonarr.EpisodeFiles(ctx, seriesID)
}

func (*seasonSonarr) Episodes(_ context.Context, seriesID int) ([]sonarr.Episode, error) {
	if seriesID != 7 {
		return nil, nil
	}
	return []sonarr.Episode{
		{Season: 1, Number: 1, HasFile: true, FileID: 90},
		{Season: 1, Number: 2, HasFile: true, FileID: 91},
	}, nil
}

func newSeasonSonarr() *seasonSonarr {
	return &seasonSonarr{
		series: []sonarr.Series{
			{ID: 7, Title: "Oz Show", IDs: sonarr.ExternalIDs{TVDB: 500}, Year: 2020},
			{ID: 8, Title: "Other Show", IDs: sonarr.ExternalIDs{TVDB: 800}},
		},
		files: map[int][]sonarr.EpisodeFile{7: {
			{ID: 90, Season: 1, ReleaseGroup: "oz"},
			{ID: 91, Season: 1, ReleaseGroup: "oz"},
		}},
	}
}

// seasonCache maps entry 20 to TVDB season 1 of series 500; placed adds the
// map's placement of it on episode 1 alone, a proper part of the season.
func seasonCache(placed bool) mapping.Cache {
	c := mapping.Cache{
		FetchedAt: time.Now(),
		Records: []mapping.Record{{
			AniListID: seasonEntryID, AniDBID: 71, TvdbID: 500, SeasonTvdb: 1, SeasonKind: mapping.SeasonPresent,
		}},
	}
	if placed {
		c.Mappings = map[int]mapping.Mapping{71: {Episodes: []int{1}, EpisodesTvdb: 500, EpisodesSeason: 1}}
	}
	return c
}

func seasonEntry() seadex.Entry {
	return seadex.Entry{
		AniListID: seasonEntryID,
		Torrents: []seadex.Torrent{{
			ReleaseGroup: "MTBB", Tracker: "Nyaa", InfoHash: "s01", URL: "https://nyaa.si/view/1", IsBest: true,
			Files: []seadex.File{{Name: "Oz Show S01E01 1080p.mkv", Length: 1}},
		}},
	}
}

// TestCycleResolvesAnAniListExcludedFindingWhileFilesAreUnread pins that the
// AniList guard needs no file evidence: once Sonarr's AniList ids for a series
// exclude a season entry, its standing finding resolves even when that pass's
// file read failed, as a non-aired order's does, and the walk still reports
// the failed series. An entry the map places on part of the season keeps its
// finding instead, because the episode listing the failed read lacks decides
// whether the guard applies to it.
func TestCycleResolvesAnAniListExcludedFindingWhileFilesAreUnread(t *testing.T) {
	const withheldMsg = "comparison withheld: Sonarr's AniList ids exclude this entry"
	for _, tc := range []struct {
		name            string
		placed          bool
		withheldRecords int
	}{
		{name: "season entry", withheldRecords: 1},
		{name: "entry placed on part of the season", placed: true, withheldRecords: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logger, recorder := capture.New()
			fs := newSeasonSonarr()
			store := &fakeStore{st: State{Mapping: seasonCache(tc.placed)}}
			s := newScout(&Deps{
				Logger:       logger,
				Store:        store,
				Library:      arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{fs}, Logger: scoutTestLogger()}),
				Mapping:      placedMapping{},
				SeaDex:       &fakeSeaDex{entries: []seadex.Entry{seasonEntry()}},
				Matcher:      match.New(match.Config{AniList: notFoundAniList{}, Logger: scoutTestLogger()}),
				PollInterval: pollIntervalForEvery(1),
			})

			timerPass(t.Context(), s)
			first := judgedFindings(store.st.Judgement)
			if len(first) != 1 {
				t.Fatalf("Cycle(no AniList ids) findings = %v, want 1 (the fixture must raise the finding first)", first)
			}

			// Code Geass's AniList ids on Sonarr 5, none of them entry 20.
			fs.series[0].IDs.AniList = []int{1575, 2904, 12685, 97880}
			fs.filesErr = errors.New("episode file read failed")
			timerPass(t.Context(), s)
			for k := range first {
				if got := keeps(store.st.Judgement, k); got != tc.placed {
					t.Errorf("Cycle(ids exclude the entry, files unread) keeps %v = %v, want %v", k, got, tc.placed)
				}
			}
			if got := judgedFindings(store.st.Judgement); !tc.placed && len(got) != 0 {
				t.Errorf("Cycle(ids exclude the entry, files unread) findings = %v, want none: the finding resolves", got)
			}
			if got := recorder.CountExact(withheldMsg); got != tc.withheldRecords {
				t.Errorf("%q records = %d, want %d", withheldMsg, got, tc.withheldRecords)
			}
			if got := lastReport(t, s).Degraded; got != reasonPartialWalk {
				t.Errorf("Report.Degraded = %q, want %q: the failed read is still reported", got, reasonPartialWalk)
			}
			if got, want := store.st.Finish.Partial, map[string]int{library.ArrSonarr: 1}; !maps.Equal(got, want) {
				t.Errorf("finish Partial = %v, want %v", got, want)
			}
		})
	}
}
