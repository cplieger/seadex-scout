package compare

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/filter"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

var (
	nyaaBestTorrent    = seadex.Torrent{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"}
	abBestTorrent      = seadex.Torrent{IsBest: true, ReleaseGroup: "PMR", Tracker: "AB", URL: "/torrents.php?id=1&torrentid=2"}
	unknownBestTorrent = seadex.Torrent{IsBest: true, ReleaseGroup: "PMR", Tracker: "SomePrivateTracker", URL: "https://private.example/t/3"}
)

func trackerMatch(held string, entry seadex.Entry) match.Match {
	item := &library.Item{Title: "Frieren", Arr: library.ArrSonarr, HasFile: true, Groups: []string{held}, SeasonGroups: map[int][]string{1: {held}}}
	return match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
}

// TestCompareTrackerRule pins that a held SeaDex best counts whatever its
// tracker: the AnimeBytes switch and a missing link decide only what is
// announced, never whether the copy is at best.
func TestCompareTrackerRule(t *testing.T) {
	tests := []struct {
		name       string
		held       string
		entry      seadex.Entry
		animeBytes bool
		wantStatus Status // "" = no finding
		wantGroup  string
	}{
		{
			name: "held AnimeBytes best with AnimeBytes off beside a Nyaa best is at best", held: "pmr",
			entry: seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{nyaaBestTorrent, abBestTorrent}},
		},
		{
			name: "held unknown-tracker best beside a Nyaa best is at best", held: "pmr",
			entry: seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{nyaaBestTorrent, unknownBestTorrent}},
		},
		{
			name: "held unknown-tracker best is at best with no theoretical_best note", held: "pmr",
			entry: seadex.Entry{AniListID: 1, TheoreticalBest: "a stated remux", Torrents: []seadex.Torrent{unknownBestTorrent}},
		},
		{
			name: "unheld AnimeBytes-only best is not announced with AnimeBytes off", held: "erai-raws",
			entry: seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{abBestTorrent}},
		},
		{
			name: "unheld AnimeBytes-only best is announced with AnimeBytes on", held: "erai-raws", animeBytes: true,
			entry:      seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{abBestTorrent}},
			wantStatus: StatusBetter, wantGroup: "PMR",
		},
		{
			name: "unheld Nyaa best beside an AnimeBytes best is announced with AnimeBytes off", held: "erai-raws",
			entry:      seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{nyaaBestTorrent, abBestTorrent}},
			wantStatus: StatusBetter, wantGroup: "SubsPlease",
		},
		{
			name: "copy that may hold an untagged AnimeBytes best is unverifiable against the Nyaa best", held: "erai-raws",
			entry: seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{
				nyaaBestTorrent,
				{IsBest: true, Tracker: "AB", URL: "/torrents.php?id=1&torrentid=4"},
			}},
			wantStatus: StatusUnverifiable, wantGroup: "SubsPlease",
		},
		{
			name: "copy that may hold an untagged unknown-tracker best is unverifiable against the Nyaa best", held: "erai-raws",
			entry: seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{
				nyaaBestTorrent,
				{IsBest: true, Tracker: "SomePrivateTracker", URL: "https://private.example/t/5"},
			}},
			wantStatus: StatusUnverifiable, wantGroup: "SubsPlease",
		},
		{
			name: "copy that may hold only an untagged AnimeBytes best takes no finding with AnimeBytes off", held: "erai-raws",
			entry: seadex.Entry{AniListID: 1, TheoreticalBest: "a stated remux", Torrents: []seadex.Torrent{
				{IsBest: true, Tracker: "AB", URL: "/torrents.php?id=1&torrentid=4"},
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := comparer(filter.Options{}, false)
			if tt.animeBytes {
				c = abComparer()
			}
			got := c.Compare([]match.Match{trackerMatch(tt.held, tt.entry)})
			if tt.wantStatus == "" {
				if len(got) != 0 {
					t.Fatalf("Compare = %+v, want no finding", got)
				}
				return
			}
			if len(got) != 1 || got[0].Status != tt.wantStatus || got[0].RecommendedGroup != tt.wantGroup {
				t.Fatalf("Compare = %+v, want one %s finding recommending %s", got, tt.wantStatus, tt.wantGroup)
			}
			for _, l := range got[0].Links {
				if l.Tracker != "Nyaa" && !tt.animeBytes {
					t.Errorf("Compare links = %+v, want only the announceable Nyaa link", got[0].Links)
				}
			}
		})
	}
}

// TestCompareTrackerRuleOlderRevision pins that an older revision of a best no
// one can be told about stays silent, and that a held older revision of an
// AnimeBytes best does not hide the announceable Nyaa best.
func TestCompareTrackerRuleOlderRevision(t *testing.T) {
	abUDF := func(theoretical string) seadex.Entry {
		return seadex.Entry{AniListID: 21711, TheoreticalBest: theoretical, Torrents: []seadex.Torrent{
			{IsBest: true, ReleaseGroup: "UDF", Tracker: "AB", URL: "/torrents.php?id=1&torrentid=6", Files: udfFiles("v2")},
		}}
	}
	if got := comparer(filter.Options{}, false).Compare([]match.Match{udfSeasonMatch(revOriginal, abUDF("a stated remux"))}); len(got) != 0 {
		t.Errorf("older revision of an AnimeBytes-only best on a theoretical entry, AnimeBytes off = %+v, want no finding", got)
	}
	got := abComparer().Compare([]match.Match{udfSeasonMatch(revOriginal, abUDF(""))})
	if len(got) != 1 || got[0].Status != StatusNewerRevision {
		t.Errorf("older revision of an AnimeBytes-only best, AnimeBytes on = %+v, want one newer_revision", got)
	}
	withNyaa := abUDF("")
	withNyaa.Torrents = append(withNyaa.Torrents, nyaaBestTorrent)
	got = comparer(filter.Options{}, false).Compare([]match.Match{udfSeasonMatch(revOriginal, withNyaa)})
	if len(got) != 1 || got[0].Status != StatusBetter || got[0].RecommendedGroup != "SubsPlease" {
		t.Errorf("held older revision of an AnimeBytes best beside a Nyaa best = %+v, want better_release recommending SubsPlease", got)
	}
}
