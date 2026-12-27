package audit

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// seasonMatch links one season-scoped SeaDex entry to item: best is the group
// SeaDex marks best for that season, alt the group it lists beside it.
func seasonMatch(item *library.Item, alID, season int, best, alt string) match.Match {
	torrents := []seadex.Torrent{{Tracker: "Nyaa", ReleaseGroup: best, IsBest: true, URL: "https://nyaa.si/view/1"}}
	if alt != "" {
		torrents = append(torrents, seadex.Torrent{Tracker: "Nyaa", ReleaseGroup: alt, URL: "https://nyaa.si/view/2"})
	}
	return match.Match{
		Item: item, Arr: item.Arr, Source: match.SourceID,
		Entry:  seadex.Entry{AniListID: alID, Torrents: torrents},
		Record: mapping.Record{TvdbID: item.TvdbID, SeasonTvdb: season},
	}
}

// TestVerdictsPerLibraryItem pins one verdict per (item, entry): a series with
// several entries gets one per entry, an offered-only item is both
// unattributed and not_on_seadex, and an item no entry matches is only
// not_on_seadex.
func TestVerdictsPerLibraryItem(t *testing.T) {
	snap := &library.Snapshot{Items: []library.Item{
		{
			Arr: library.ArrSonarr, ArrID: 1, Title: "AllBest", TvdbID: 100, HasFile: true,
			Groups: []string{"good"}, SeasonGroups: map[int][]string{1: {"good"}, 2: {"good"}},
		},
		{
			Arr: library.ArrSonarr, ArrID: 2, Title: "HalfAlt", TvdbID: 200, HasFile: true,
			Groups: []string{"good", "meh"}, SeasonGroups: map[int][]string{1: {"good"}, 2: {"meh"}},
		},
		{
			Arr: library.ArrSonarr, ArrID: 3, Title: "OnlyNoFile", TvdbID: 300, HasFile: true,
			Groups: []string{"x"}, SeasonGroups: map[int][]string{1: {"x"}},
		},
		{
			Arr: library.ArrSonarr, ArrID: 4, Title: "Uncovered", TvdbID: 400, HasFile: true,
			Groups: []string{"y"}, SeasonGroups: map[int][]string{1: {"y"}},
		},
		{
			Arr: library.ArrSonarr, ArrID: 5, Title: "OfferedOnly", TvdbID: 500, HasFile: true,
			Groups: []string{"erai"}, SeasonGroups: map[int][]string{0: {"erai"}},
		},
		{
			Arr: library.ArrSonarr, ArrID: 6, Title: "AltUnlisted", TvdbID: 600, HasFile: true,
			Groups: []string{"meh", "zzz"}, SeasonGroups: map[int][]string{1: {"meh"}, 2: {"zzz"}},
		},
	}}
	idx := mapping.NewIndex(mapping.Source{Records: []mapping.Record{
		{AniListID: 1, TvdbID: 100},
		{AniListID: 4, TvdbID: 200},
		{AniListID: 6, TvdbID: 300},
		{AniListID: 7, TvdbID: 400},
		{AniListID: 9, TvdbID: 500},
		{AniListID: 10, TvdbID: 600},
	}})
	offered := seasonMatch(&snap.Items[4], 8, 0, "best", "")
	offered.Record = mapping.Record{TvdbID: 500, SeasonKind: mapping.SeasonPresent}
	matches := []match.Match{
		seasonMatch(&snap.Items[0], 1, 1, "good", ""),
		seasonMatch(&snap.Items[0], 2, 2, "good", ""),
		seasonMatch(&snap.Items[0], 3, 3, "good", ""),
		seasonMatch(&snap.Items[1], 4, 1, "good", ""),
		seasonMatch(&snap.Items[1], 5, 2, "great", "meh"),
		seasonMatch(&snap.Items[2], 6, 2, "good", ""),
		offered,
		seasonMatch(&snap.Items[5], 10, 1, "great", "meh"),
		seasonMatch(&snap.Items[5], 11, 2, "good", ""),
	}

	verdicts := map[string][]Verdict{}
	for _, v := range New(Config{}).Verdicts(matches, snap, idx) {
		verdicts[v.Item.Title] = append(verdicts[v.Item.Title], v.Verdict)
	}
	for title, want := range map[string][]Verdict{
		"AllBest":     {VerdictBest, VerdictBest, VerdictNoFile},
		"HalfAlt":     {VerdictBest, verdictAlt},
		"OnlyNoFile":  {VerdictNoFile},
		"Uncovered":   {VerdictNotOnSeaDex},
		"OfferedOnly": {VerdictUnattributed, VerdictNotOnSeaDex},
		"AltUnlisted": {verdictAlt, VerdictUnlisted},
	} {
		if got := verdicts[title]; !slices.Equal(got, want) {
			t.Errorf("%s verdicts = %v, want %v", title, got, want)
		}
	}
}
