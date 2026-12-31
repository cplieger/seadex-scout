package compare

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/filter"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

func seasonCopy(alID int, held []string, entry seadex.Entry) match.Match {
	entry.AniListID = alID
	item := &library.Item{Title: "Show", Arr: library.ArrSonarr, HasFile: true, Groups: held, SeasonGroups: map[int][]string{1: held}}
	return match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
}

func nyaaBest(group, url string) seadex.Torrent {
	return seadex.Torrent{IsBest: true, ReleaseGroup: group, Tracker: "Nyaa", URL: url}
}

// TestCompareActionCodes drives one copy into each of the ten action codes,
// with the filter or the reason the code names.
func TestCompareActionCodes(t *testing.T) {
	subsPlease := seadex.Entry{Torrents: []seadex.Torrent{nyaaBest("SubsPlease", "https://nyaa.si/view/1")}}
	incomplete := subsPlease
	incomplete.Incomplete = true
	withheld := seasonCopy(20, []string{"erai-raws"}, subsPlease)
	withheld.Item.AniListIDs = []int{1575, 2904}
	offered := seasonCopy(30, []string{"erai-raws"}, subsPlease)
	offered.Item.SeasonGroups = map[int][]string{0: {"erai-raws"}, 1: {"subsplease"}}
	offered.Record = mapping.Record{SeasonKind: mapping.SeasonPresent}
	theoretical := seasonCopy(40, []string{"whatever"}, seadex.Entry{TheoreticalBest: "a stated remux"})
	theoretical.Record = mapping.Record{}
	remux := seadex.Entry{Notes: "BD remux", Torrents: []seadex.Torrent{nyaaBest("RemuxGrp", "https://nyaa.si/view/2")}}
	broken := seadex.Entry{Torrents: []seadex.Torrent{{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/3", Tags: []string{"Broken"}}}}
	animeBytes := seadex.Entry{Torrents: []seadex.Torrent{{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "AnimeBytes", URL: "https://animebytes.tv/torrents.php?id=9&torrentid=10"}}}
	unknownTracker := seadex.Entry{Torrents: []seadex.Torrent{{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "SomePrivateTracker", URL: "https://tracker.example/view/1"}}}
	noBest := seadex.Entry{Torrents: []seadex.Torrent{{ReleaseGroup: "AltGrp", Tracker: "Nyaa", URL: "https://nyaa.si/view/4"}}}
	excludeBroken := tagfilter.New(map[string][]tagfilter.Surface{"Broken": {tagfilter.SurfaceFindings}})
	remuxUnknownTracker := seadex.Entry{Notes: "BD remux", Torrents: []seadex.Torrent{{IsBest: true, ReleaseGroup: "RemuxGrp", Tracker: "SomePrivateTracker", URL: "https://tracker.example/view/2"}}}
	unknownAndRemux := seadex.Entry{Notes: "BD remux", Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "SomePrivateTracker", URL: "https://tracker.example/view/3"},
		nyaaBest("RemuxGrp", "https://nyaa.si/view/5"),
	}}
	udfRemux := udfEntry("v2")
	for i := range udfRemux.Torrents {
		for j := range udfRemux.Torrents[i].Files {
			f := &udfRemux.Torrents[i].Files[j]
			f.Name = strings.Replace(f.Name, "(BD", "(BD Remux ", 1)
		}
	}
	udfBroken := udfEntry("v2")
	for i := range udfBroken.Torrents {
		udfBroken.Torrents[i].Tags = []string{"Broken"}
	}
	excludeRemux := Config{Filter: filter.Options{ExcludeRemux: true}}

	for _, tc := range []struct {
		cfg       Config
		name      string
		code      string
		filter    Filter
		notJudged NotJudged
		m         match.Match
	}{
		{name: "a better release", code: "better_release", m: seasonCopy(1, []string{"erai-raws"}, subsPlease)},
		{name: "a newer revision", code: "newer_revision", m: udfSeasonMatch(revOriginal, udfEntry("v2"))},
		{name: "several groups", code: "mixed_group_manual", m: seasonCopy(3, []string{"a", "b"}, subsPlease)},
		{name: "an untagged release", code: "unverifiable", m: seasonCopy(4, []string{"nogrp"}, subsPlease)},
		{name: "an incomplete entry", code: "incomplete", m: seasonCopy(5, []string{"erai-raws"}, incomplete)},
		{name: "a theoretical best only", code: "theoretical_best", m: theoretical},
		{name: "on the best", code: "none_at_best", m: seasonCopy(7, []string{"subsplease"}, subsPlease)},
		{name: "on a best a filter hides", code: "none_at_best", cfg: Config{Filter: filter.Options{ExcludeRemux: true}}, m: seasonCopy(8, []string{"remuxgrp"}, remux)},
		{name: "a remux best filtered", code: "none_filtered", filter: FilterRemux, cfg: Config{Filter: filter.Options{ExcludeRemux: true}}, m: seasonCopy(9, []string{"erai-raws"}, remux)},
		{name: "a single-audio best filtered", code: "none_filtered", filter: FilterDualAudio, cfg: Config{Filter: filter.Options{RequireDualAudio: true}}, m: seasonCopy(10, []string{"erai-raws"}, subsPlease)},
		{name: "a tagged best filtered", code: "none_filtered", filter: FilterTag, cfg: Config{TagFilter: excludeBroken}, m: seasonCopy(11, []string{"erai-raws"}, broken)},
		{name: "an AnimeBytes best with AnimeBytes off", code: "none_filtered", filter: FilterAnimeBytes, m: seasonCopy(12, []string{"erai-raws"}, animeBytes)},
		{name: "a best on no usable tracker", code: "none_unobtainable", cfg: Config{AnimeBytes: true}, m: seasonCopy(13, []string{"erai-raws"}, unknownTracker)},
		{name: "an entry listing no best", code: "none_at_best", m: seasonCopy(14, []string{"erai-raws"}, noBest)},
		{name: "a remux best on no usable tracker, remux excluded", code: "none_unobtainable", cfg: excludeRemux, m: seasonCopy(16, []string{"erai-raws"}, remuxUnknownTracker)},
		{name: "a filtered best beside a best on no usable tracker", code: "none_filtered", filter: FilterRemux, cfg: Config{Filter: filter.Options{ExcludeRemux: true}, AnimeBytes: true}, m: seasonCopy(19, []string{"erai-raws"}, unknownAndRemux)},
		{name: "on a best on no usable tracker", code: "none_at_best", cfg: Config{AnimeBytes: true}, m: seasonCopy(17, []string{"subsplease"}, unknownTracker)},
		{name: "on a remux best on no usable tracker, remux excluded", code: "none_at_best", cfg: excludeRemux, m: seasonCopy(18, []string{"remuxgrp"}, remuxUnknownTracker)},
		{name: "an older revision of a remux best filtered", code: "none_filtered", filter: FilterRemux, cfg: excludeRemux, m: udfSeasonMatch(revOriginal, udfRemux)},
		{name: "an older revision of a tagged best filtered", code: "none_filtered", filter: FilterTag, cfg: Config{TagFilter: excludeBroken}, m: udfSeasonMatch(revOriginal, udfBroken)},
		{name: "the listed revision of a remux best filtered", code: "none_at_best", cfg: excludeRemux, m: udfSeasonMatch(revV2, udfRemux)},
		{name: "no file in the scope", code: "none_not_judged", notJudged: NotJudgedNoFile, m: func() match.Match {
			m := seasonCopy(15, []string{"a"}, subsPlease)
			m.Record.SeasonTvdb = 3
			return m
		}()},
		{name: "withheld for AniList", code: "none_not_judged", notJudged: NotJudgedWithheld, m: withheld},
		{name: "not placed on the entry's episodes", code: "none_not_judged", notJudged: NotJudgedNotPlaced, m: offered},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := New(tc.cfg).Compare([]match.Match{tc.m})
			if len(got) != 1 {
				t.Fatalf("Compare = %d outcomes, want one: %+v", len(got), got)
			}
			o := got[0]
			if o.Code() != tc.code || o.Filter != tc.filter || o.NotJudged != tc.notJudged {
				t.Errorf("outcome = code %q filter %q not judged %q, want %q %q %q", o.Code(), o.Filter, o.NotJudged, tc.code, tc.filter, tc.notJudged)
			}
			if (o.Finding != nil) != (o.NoAction == "") {
				t.Errorf("outcome finding %+v with no-action code %q: exactly one must be set", o.Finding, o.NoAction)
			}
			if o.AniListID != tc.m.Entry.AniListID || o.Arr != tc.m.Arr {
				t.Errorf("outcome copy = (%d, %q), want (%d, %q)", o.AniListID, o.Arr, tc.m.Entry.AniListID, tc.m.Arr)
			}
		})
	}
}

func TestCompareReturnsOneOutcomePerComparedCopy(t *testing.T) {
	subsPlease := seadex.Entry{Torrents: []seadex.Torrent{nyaaBest("SubsPlease", "https://nyaa.si/view/1")}}
	batch := []match.Match{
		seasonCopy(1, []string{"erai-raws"}, subsPlease),
		{Arr: library.ArrSonarr, Entry: seadex.Entry{AniListID: 2}},
		seasonCopy(3, []string{"subsplease"}, subsPlease),
	}
	got := comparer(filter.Options{}).Compare(batch)
	if len(got) != 2 || got[0].AniListID != 1 || got[1].AniListID != 3 {
		t.Fatalf("Compare = %+v, want outcomes for AniList 1 and 3 in match order, none for the copy not in the library", got)
	}
	if f := Findings(got); len(f) != 1 || f[0].AniListID != 1 {
		t.Errorf("Findings = %+v, want the one better_release of AniList 1", f)
	}
}

// TestCompareOptionSizes pins the size of every best and alt SeaDex lists and
// the bytes of the library files each would replace, a size unknown staying 0.
func TestCompareOptionSizes(t *testing.T) {
	const gib = int64(1) << 30
	item := &library.Item{Title: "Film", Arr: library.ArrRadarr, HasFile: true, Groups: []string{"erai-raws"}, FileBytes: map[int]int64{1: gib}}
	entry := seadex.Entry{AniListID: 50, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/1", Files: []seadex.File{{Name: "[SubsPlease] Film (1080p).mkv", Length: 2 * gib}}},
		{ReleaseGroup: "Beta", Tracker: "Nyaa", URL: "https://nyaa.si/view/2", Files: []seadex.File{{Name: "[Beta] Film (1080p).mkv", Length: 3 * gib}}},
		{ReleaseGroup: "Gamma", Tracker: "Nyaa", URL: "https://nyaa.si/view/3"},
		{ReleaseGroup: "Delta", Tracker: "AnimeBytes", URL: "https://animebytes.tv/torrents.php?id=9&torrentid=10", Files: []seadex.File{{Name: "[Delta] Film.mkv", Length: gib}}},
	}}
	m := match.Match{Item: item, Arr: library.ArrRadarr, Entry: entry, Record: mapping.Record{TmdbMovies: []int{42}}}
	got := comparer(filter.Options{}).Compare([]match.Match{m})
	if len(got) != 1 {
		t.Fatalf("Compare = %d outcomes, want 1", len(got))
	}
	want := []Option{
		{Torrent: &entry.Torrents[0], Obtainable: true, Group: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/1", Best: true, Bytes: 2 * gib, CurrentBytes: gib},
		{Torrent: &entry.Torrents[1], Obtainable: true, Group: "Beta", Tracker: "Nyaa", URL: "https://nyaa.si/view/2", Bytes: 3 * gib, CurrentBytes: gib},
		{Torrent: &entry.Torrents[2], Obtainable: true, Group: "Gamma", Tracker: "Nyaa", URL: "https://nyaa.si/view/3", CurrentBytes: gib},
	}
	if !reflect.DeepEqual(got[0].Options, want) {
		t.Errorf("Options =\n%+v\nwant (the AnimeBytes alt hidden with AnimeBytes off)\n%+v", got[0].Options, want)
	}
}

// TestCompareMatchesTheV2Corpus checks the v2 equivalence over the recorded
// corpus: the outcomes that carry a finding are, in full, the findings the base
// commit's Compare returned, and every other compared copy carries a no-action
// code. Where a pack's files state several qualities, the findings are today's:
// version 2 read the largest file and the first resolution.
func TestCompareMatchesTheV2Corpus(t *testing.T) {
	raw, err := os.ReadFile("testdata/v2-compare.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus v2Corpus
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatal(err)
	}
	if len(corpus.Cases) != 500 {
		t.Fatalf("corpus holds %d cases, want 500", len(corpus.Cases))
	}
	for i := range corpus.Cases {
		c := &corpus.Cases[i]
		matches := c.matches()
		outcomes := c.Config.comparer().Compare(matches)
		var inLibrary []match.Match
		for j := range matches {
			if matches[j].InLibrary() {
				inLibrary = append(inLibrary, matches[j])
			}
		}
		if len(outcomes) != len(inLibrary) {
			t.Errorf("case %d: %d outcomes for %d in-library copies", i, len(outcomes), len(inLibrary))
			continue
		}
		var got []v2Finding
		for j := range outcomes {
			o := &outcomes[j]
			if o.AniListID != inLibrary[j].Entry.AniListID || o.Arr != inLibrary[j].Arr {
				t.Errorf("case %d outcome %d copy = (%d, %q), want (%d, %q)", i, j, o.AniListID, o.Arr, inLibrary[j].Entry.AniListID, inLibrary[j].Arr)
			}
			if (o.Finding != nil) == (o.NoAction != "") {
				t.Errorf("case %d outcome %d: finding %v with no-action code %q", i, j, o.Finding != nil, o.NoAction)
			}
			if o.Finding != nil {
				got = append(got, recordFinding(o.Finding))
			}
		}
		for k := range c.Findings {
			c.Findings[k].Links = sourceURLSet(c.Findings[k].Links)
		}
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(c.Findings)
		if !bytes.Equal(gotJSON, wantJSON) {
			t.Errorf("case %d findings differ from v2:\ngot  %s\nwant %s", i, gotJSON, wantJSON)
		}
	}
}
