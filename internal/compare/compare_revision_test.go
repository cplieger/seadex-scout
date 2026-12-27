package compare

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/audit"
	"github.com/cplieger/seadex-scout/internal/filter"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

var (
	revOriginal = release.ArrRevision(1, false)
	revV2       = release.ArrRevision(2, false)
)

func udfFiles(token string) []seadex.File {
	return []seadex.File{
		{Name: "[UDF] 91 Days - 04" + token + " (BDRip 1080p x264 FLACx2).mkv", Length: 1 << 30},
		{Name: "[UDF] 91 Days - 05" + token + " (BDRip 1080p x264 FLACx2).mkv", Length: 1 << 30},
	}
}

// udfEntry lists UDF as best at the given token on Nyaa, beside a higher-resolution
// best from another group that a divergence would headline instead.
func udfEntry(token string) seadex.Entry {
	return seadex.Entry{AniListID: 21711, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "UDF", Tracker: "Nyaa", URL: "https://nyaa.si/view/1", Files: udfFiles(token)},
		{IsBest: true, ReleaseGroup: "K", Tracker: "Nyaa", URL: "https://nyaa.si/view/2", Files: []seadex.File{
			{Name: "[K] 91 Days - 04 (BD 2160p HEVC).mkv", Length: 1 << 30},
		}},
	}}
}

func udfSeasonMatch(held release.Revision, entry seadex.Entry) match.Match {
	item := &library.Item{
		Title: "91 Days", Arr: library.ArrSonarr, HasFile: true,
		Groups:          []string{"udf"},
		SeasonGroups:    map[int][]string{1: {"udf"}},
		SeasonRevisions: map[int]map[string]release.Revision{1: {"udf": held}},
	}
	return match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
}

func TestCompareOlderRevisionOfBestGroupIsNewerRevision(t *testing.T) {
	got := Findings(comparer(filter.Options{}).Compare([]match.Match{udfSeasonMatch(revOriginal, udfEntry("v2"))}))
	if len(got) != 1 {
		t.Fatalf("Compare(held UDF v1, listed UDF v2) = %d findings, want 1: %+v", len(got), got)
	}
	f := got[0]
	if f.Status != StatusNewerRevision {
		t.Errorf("status = %q, want %q", f.Status, StatusNewerRevision)
	}
	if f.RecommendedGroup != "UDF" || len(f.RecommendedGroups) != 1 || f.RecommendedGroups[0] != "udf" {
		t.Errorf("recommended = %q / %v, want UDF alone (the group already held), not the higher-resolution K", f.RecommendedGroup, f.RecommendedGroups)
	}
	if f.HeadlineRevision != revV2 {
		t.Errorf("headline revision = %+v, want %+v", f.HeadlineRevision, revV2)
	}
	if len(f.Links) != 1 || f.Links[0] != "https://nyaa.si/view/1" {
		t.Errorf("links = %+v, want only the UDF release", f.Links)
	}
}

// TestCompareOlderRevisionOfDecoratedSeaDexLabel pins that the revision rule
// keys the listed and the held revisions on one group identity when SeaDex
// decorates the label, while the finding still names the group as SeaDex
// writes it.
func TestCompareOlderRevisionOfDecoratedSeaDexLabel(t *testing.T) {
	held := release.NormalizeGroup("ZR")
	item := &library.Item{
		Title: "BLUE LOCK", Arr: library.ArrSonarr, HasFile: true,
		Groups:          []string{held},
		SeasonGroups:    map[int][]string{1: {held}},
		SeasonRevisions: map[int]map[string]release.Revision{1: {held: revOriginal}},
	}
	entry := seadex.Entry{AniListID: 137822, Torrents: []seadex.Torrent{{
		IsBest: true, ReleaseGroup: "-ZR-", Tracker: "Nyaa", URL: "https://nyaa.si/view/1",
		Files: []seadex.File{{Name: "[-ZR-] BLUE LOCK - S01E03v2 [1080p].mkv", Length: 1 << 30}},
	}}}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
	got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
	if len(got) != 1 || got[0].Status != StatusNewerRevision {
		t.Fatalf("Compare(held ZR v1, SeaDex best -ZR- v2) = %+v, want one %q finding", got, StatusNewerRevision)
	}
	if f := got[0]; f.RecommendedGroup != "-ZR-" || len(f.RecommendedGroups) != 1 || f.RecommendedGroups[0] != "zr" {
		t.Errorf("recommended = %q / %v, want the SeaDex label -ZR- over the identity [zr]", f.RecommendedGroup, f.RecommendedGroups)
	}
}

func TestCompareOlderRevisionOnIncompleteEntryIsIncomplete(t *testing.T) {
	entry := udfEntry("v2")
	entry.Incomplete = true
	got := Findings(comparer(filter.Options{}).Compare([]match.Match{udfSeasonMatch(revOriginal, entry)}))
	if len(got) != 1 || got[0].Status != StatusIncomplete {
		t.Fatalf("Compare(incomplete entry, held UDF v1, listed v2) = %+v, want one incomplete finding", got)
	}
	if got[0].RecommendedGroup != "UDF" || got[0].HeadlineRevision != revV2 {
		t.Errorf("finding = %+v, want UDF at v2", got[0])
	}
}

// mixedUDFEntry lists UDF's 12-episode pack after the group reissued one
// episode: eleven untokened files and episode 07 as v2.
func mixedUDFEntry() seadex.Entry {
	entry := udfEntry("")
	files := make([]seadex.File, 0, 12)
	for i := 1; i <= 12; i++ {
		token := ""
		if i == 7 {
			token = "v2"
		}
		files = append(files, seadex.File{Name: fmt.Sprintf("[UDF] 91 Days - %02d%s (BDRip 1080p x264 FLACx2).mkv", i, token), Length: 1 << 30})
	}
	entry.Torrents[0].Files = files
	return entry
}

// TestCompareMixedPackReadsItsNewestFile pins the newest-held against
// newest-listed rule on a pack whose only reissued file is one episode. The
// held reading is the newest revision the arr recorded across the season's UDF
// files, so a library holding every original (or holding the pack without the
// fixed episode at all) reads behind, and one holding the fixed episode does not.
func TestCompareMixedPackReadsItsNewestFile(t *testing.T) {
	tests := []struct {
		desc       string
		held       release.Revision
		wantStatus Status
	}{
		{desc: "every held file original", held: revOriginal, wantStatus: StatusNewerRevision},
		{desc: "held with the fixed episode at v2", held: revV2},
		{desc: "every held file unknown", held: release.Revision{}},
	}
	for _, tc := range tests {
		got := Findings(comparer(filter.Options{}).Compare([]match.Match{udfSeasonMatch(tc.held, mixedUDFEntry())}))
		var status Status
		if len(got) == 1 {
			status = got[0].Status
		}
		if len(got) > 1 || status != tc.wantStatus {
			t.Errorf("Compare(mixed pack, %s) = %+v, want status %q", tc.desc, got, tc.wantStatus)
			continue
		}
		if status == StatusNewerRevision && got[0].HeadlineRevision != revV2 {
			t.Errorf("Compare(mixed pack, %s) headline revision = %+v, want v2", tc.desc, got[0].HeadlineRevision)
		}
	}
}

func TestCompareGroupListsNewestAcrossItsBestTorrents(t *testing.T) {
	entry := udfEntry("")
	entry.Torrents = append(entry.Torrents, seadex.Torrent{
		IsBest: true, ReleaseGroup: "UDF", Tracker: "Nyaa", URL: "https://nyaa.si/view/4",
		Files: []seadex.File{{Name: "[UDF] 91 Days - 05v2 (BDRip 1080p x264 FLACx2).mkv", Length: 1 << 30}},
	})
	got := Findings(comparer(filter.Options{}).Compare([]match.Match{udfSeasonMatch(revOriginal, entry)}))
	if len(got) != 1 || got[0].Status != StatusNewerRevision || got[0].HeadlineRevision != revV2 {
		t.Fatalf("Compare(UDF v1 pack beside a UDF v2 single episode, held v1) = %+v, want one newer_revision at v2", got)
	}
	if f := got[0]; f.ReleaseURL != "https://nyaa.si/view/4" || f.ReleaseBytes != 1<<30 {
		t.Errorf("Compare(UDF v1 pack beside a UDF v2 single episode) recommends %q at %d bytes, want the v2 single at %d", f.ReleaseURL, f.ReleaseBytes, 1<<30)
	}
}

func TestCompareRevisionNeverClaimsWithoutProof(t *testing.T) {
	tests := []struct {
		desc  string
		held  release.Revision
		entry seadex.Entry
	}{
		{"held v2, listed v2", revV2, udfEntry("v2")},
		{"held v3, listed v2", release.ArrRevision(3, false), udfEntry("v2")},
		{"held unknown, listed v2", release.Revision{}, udfEntry("v2")},
		{"held v1, listed unversioned", revOriginal, udfEntry("")},
	}
	for _, tc := range tests {
		if got := Findings(comparer(filter.Options{}).Compare([]match.Match{udfSeasonMatch(tc.held, tc.entry)})); len(got) != 0 {
			t.Errorf("Compare(%s) = %+v, want no finding", tc.desc, got)
		}
	}
}

func TestCompareUnobtainableNewerRevisionKeepsDivergence(t *testing.T) {
	entry := udfEntry("v2")
	entry.Torrents[0].Tracker = "AB"
	entry.Torrents[0].URL = "/torrents.php?id=1&torrentid=2"
	got := Findings(comparer(filter.Options{}).Compare([]match.Match{udfSeasonMatch(revOriginal, entry)}))
	if len(got) != 1 || got[0].Status != StatusBetter || got[0].RecommendedGroup != "K" {
		t.Fatalf("Compare(UDF v2 only on AnimeBytes, toggle off) = %+v, want one better_release toward K", got)
	}
	if got[0].HeadlineRevision.Known() {
		t.Errorf("better_release finding carries revision %+v, want none", got[0].HeadlineRevision)
	}
}

func TestCompareWholeSeriesOlderRevisionIsNewerRevision(t *testing.T) {
	item := &library.Item{
		Title: "91 Days", Arr: library.ArrSonarr, HasFile: true,
		Groups:       []string{"udf"},
		SeasonGroups: map[int][]string{1: {"udf"}, 2: {"udf"}},
		SeasonRevisions: map[int]map[string]release.Revision{
			1: {"udf": revOriginal},
			2: {"udf": revOriginal},
		},
	}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: udfEntry("v2"), Record: mapping.Record{}}
	got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
	if len(got) != 1 {
		t.Fatalf("Compare(seasonless entry, UDF v1 in seasons 1-2, listed v2) = %d findings, want 1: %+v", len(got), got)
	}
	f := got[0]
	if f.Status != StatusNewerRevision {
		t.Errorf("status = %q, want %q", f.Status, StatusNewerRevision)
	}
	if f.RecommendedGroup != "UDF" || len(f.RecommendedGroups) != 1 || f.RecommendedGroups[0] != "udf" {
		t.Errorf("recommended = %q / %v, want UDF alone (the group already held), not the higher-resolution K", f.RecommendedGroup, f.RecommendedGroups)
	}
	if f.HeadlineRevision != revV2 {
		t.Errorf("headline revision = %+v, want %+v", f.HeadlineRevision, revV2)
	}
	if len(f.Links) != 1 || f.Links[0] != "https://nyaa.si/view/1" {
		t.Errorf("links = %+v, want only the UDF release", f.Links)
	}
}

func TestCompareMovieOlderRevisionIsNewerRevision(t *testing.T) {
	item := &library.Item{
		Title: "Given", Arr: library.ArrRadarr, HasFile: true,
		Groups:    []string{"ptp"},
		Revisions: map[string]release.Revision{"ptp": revOriginal},
	}
	entry := seadex.Entry{AniListID: 111734, Torrents: []seadex.Torrent{{
		IsBest: true, ReleaseGroup: "PTP", Tracker: "Nyaa", URL: "https://nyaa.si/view/3",
		Files: []seadex.File{{Name: "Given.2020.REPACK.1080p.BluRay.REMUX.DTS-HD.MA.5.1.AVC-PTP.mkv", Length: 1 << 30}},
	}}}
	m := match.Match{Item: item, Arr: library.ArrRadarr, Entry: entry, Record: mapping.Record{SeasonKind: mapping.SeasonPresent}}
	got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
	want := release.ArrRevision(2, true)
	if len(got) != 1 || got[0].Status != StatusNewerRevision || got[0].HeadlineRevision != want {
		t.Fatalf("Compare(movie held v1, listed REPACK) = %+v, want one newer_revision at %+v", got, want)
	}
}

// TestCompareAuditAgreeOnRevision runs the same superseded and aligned fixtures through
// the daemon and the audit's verdict, which must tell one story.
func TestCompareAuditAgreeOnRevision(t *testing.T) {
	tests := []struct {
		desc        string
		held        release.Revision
		entry       seadex.Entry
		wantStatus  Status
		wantVerdict audit.Verdict
	}{
		{"superseded", revOriginal, udfEntry("v2"), StatusNewerRevision, audit.VerdictOlderRevision},
		{"aligned at the listed revision", revV2, udfEntry("v2"), "", audit.VerdictBest},
		{"mixed pack superseded", revOriginal, mixedUDFEntry(), StatusNewerRevision, audit.VerdictOlderRevision},
		{"mixed pack aligned", revV2, mixedUDFEntry(), "", audit.VerdictBest},
	}
	for _, tc := range tests {
		m := udfSeasonMatch(tc.held, tc.entry)
		findings := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
		var status Status
		if len(findings) == 1 {
			status = findings[0].Status
		}
		if len(findings) > 1 || status != tc.wantStatus {
			t.Errorf("%s: daemon findings = %+v, want status %q", tc.desc, findings, tc.wantStatus)
		}
		verdicts := audit.New(audit.Config{}).Verdicts([]match.Match{m}, nil, nil)
		if len(verdicts) != 1 || verdicts[0].Verdict != tc.wantVerdict {
			t.Errorf("%s: audit verdicts = %+v, want one %q", tc.desc, verdicts, tc.wantVerdict)
		}
	}
}

// TestCompareHeadlineRevisionIsItsGroups pins that a newer-revision finding
// over two behind groups records the headline's own revision, not the newest
// SeaDex lists across both.
func TestCompareHeadlineRevisionIsItsGroups(t *testing.T) {
	revV3 := release.ArrRevision(3, false)
	entry := seadex.Entry{AniListID: 21711, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "K", Tracker: "Nyaa", URL: "https://nyaa.si/view/2", Files: []seadex.File{
			{Name: "[K] 91 Days - 04v3 (WEB 720p x264).mkv", Length: 1 << 30},
		}},
		{IsBest: true, ReleaseGroup: "G", Tracker: "Nyaa", URL: "https://nyaa.si/view/1", Files: []seadex.File{
			{Name: "[G] 91 Days - 04v2 (BD 1080p x264).mkv", Length: 1 << 30},
		}},
	}}
	item := &library.Item{
		Title: "91 Days", Arr: library.ArrSonarr, HasFile: true,
		Groups:          []string{"g", "k"},
		SeasonGroups:    map[int][]string{1: {"g", "k"}},
		SeasonRevisions: map[int]map[string]release.Revision{1: {"g": revOriginal, "k": revV2}},
	}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
	got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
	if len(got) != 1 || got[0].Status != StatusNewerRevision {
		t.Fatalf("Compare(G v1 under v2, K v2 under v3) = %+v, want one newer-revision finding", got)
	}
	f := got[0]
	if f.RecommendedGroup != "G" || f.ReleaseURL != "https://nyaa.si/view/1" {
		t.Errorf("headline = %q at %q, want the 1080p G release", f.RecommendedGroup, f.ReleaseURL)
	}
	if f.HeadlineRevision != revV2 {
		t.Errorf("headline revision = %+v, want G's listed %+v, not K's %+v", f.HeadlineRevision, revV2, revV3)
	}
}

// TestCompareNewerRevisionBehindAFilter pins that a newer revision is
// announced only from bests that pass the content filters and the
// AnimeBytes toggle: one only a filter hides is none_filtered naming that
// filter, a hidden best never blocks one that passes, a copy that can get
// no release of its group names the first filter hiding a better best, and a
// newer-revision finding's headline and revision are one torrent's.
func TestCompareNewerRevisionBehindAFilter(t *testing.T) {
	const abURL = "https://animebytes.tv/torrents.php?id=7&torrentid=70"
	g := func(tracker, url, name string) seadex.Torrent {
		return seadex.Torrent{IsBest: true, ReleaseGroup: "G", Tracker: tracker, URL: url, Files: []seadex.File{{Name: name, Length: 1 << 30}}}
	}
	encodeV1 := g("Nyaa", "https://nyaa.si/view/1", "[G] 91 Days - 04 (BD 1080p x264).mkv")
	remuxV2 := func(tracker, url string) seadex.Torrent {
		return g(tracker, url, "[G] 91 Days - 04v2 (BD Remux 1080p).mkv")
	}
	broken := seadex.Torrent{IsBest: true, ReleaseGroup: "G", Tracker: "Nyaa", URL: "https://nyaa.si/view/3", Tags: []string{"Broken"}}
	otherOnAB := seadex.Torrent{IsBest: true, ReleaseGroup: "K", Tracker: "AnimeBytes", URL: "https://animebytes.tv/torrents.php?id=8&torrentid=80", Files: []seadex.File{
		{Name: "[K] 91 Days - 04 (BD 1080p x264).mkv", Length: 1 << 30},
	}}
	encodeV2Unknown := g("SomePrivateTracker", "https://tracker.example/view/5", "[G] 91 Days - 04v2 (BD 1080p x264).mkv")
	otherRemux := seadex.Torrent{IsBest: true, ReleaseGroup: "K", Tracker: "Nyaa", URL: "https://nyaa.si/view/6", Files: []seadex.File{
		{Name: "[K] 91 Days - 04 (BD Remux 1080p).mkv", Length: 1 << 30},
	}}
	excludeRemux := Config{Filter: filter.Options{ExcludeRemux: true}}
	excludeBroken := tagfilter.New(map[string][]tagfilter.Surface{"broken": {tagfilter.SurfaceFindings}})
	tests := []struct {
		name         string
		cfg          Config
		torrents     []seadex.Torrent
		wantCode     string
		wantFilter   Filter
		wantURL      string
		wantKind     release.Kind
		wantRevision release.Revision
		wantTier     findingTier
	}{
		{
			name: "v2 only on AnimeBytes, AnimeBytes off", torrents: []seadex.Torrent{remuxV2("AnimeBytes", abURL), encodeV1},
			wantCode: "none_filtered", wantFilter: FilterAnimeBytes,
		},
		{
			name: "v2 only on AnimeBytes, AnimeBytes on", cfg: Config{AnimeBytes: true}, torrents: []seadex.Torrent{remuxV2("AnimeBytes", abURL), encodeV1},
			wantCode: "newer_revision", wantURL: abURL, wantKind: release.KindRemux, wantRevision: revV2,
		},
		{
			name: "v2 a remux, remux excluded", cfg: Config{Filter: filter.Options{ExcludeRemux: true}}, torrents: []seadex.Torrent{remuxV2("Nyaa", "https://nyaa.si/view/2"), encodeV1},
			wantCode: "none_filtered", wantFilter: FilterRemux,
		},
		{
			name: "v2 a remux, remux excluded, after another group's AnimeBytes best", cfg: Config{Filter: filter.Options{ExcludeRemux: true}},
			torrents: []seadex.Torrent{otherOnAB, remuxV2("Nyaa", "https://nyaa.si/view/2"), encodeV1},
			wantCode: "none_filtered", wantFilter: FilterRemux,
		},
		{
			name: "v2 only on AnimeBytes, after the group's v1 remux, remux excluded", cfg: Config{Filter: filter.Options{ExcludeRemux: true}},
			torrents: []seadex.Torrent{
				g("Nyaa", "https://nyaa.si/view/4", "[G] 91 Days - 04 (BD Remux 1080p).mkv"),
				g("AnimeBytes", abURL, "[G] 91 Days - 04v2 (BD 1080p x264).mkv"),
				encodeV1,
			},
			wantCode: "none_filtered", wantFilter: FilterAnimeBytes,
		},
		{
			name: "v2 a remux, remux kept", torrents: []seadex.Torrent{remuxV2("Nyaa", "https://nyaa.si/view/2"), encodeV1},
			wantCode: "newer_revision", wantURL: "https://nyaa.si/view/2", wantKind: release.KindRemux, wantRevision: revV2,
		},
		{
			name: "v2 only on a tracker the app does not know", cfg: Config{AnimeBytes: true}, torrents: []seadex.Torrent{remuxV2("SomePrivateTracker", "https://tracker.example/view/2"), encodeV1},
			wantCode: "none_unobtainable",
		},
		{
			name: "v2 beside an excluded best with no files", cfg: Config{TagFilter: excludeBroken},
			torrents: []seadex.Torrent{broken, g("Nyaa", "https://nyaa.si/view/2", "[G] 91 Days - 04v2 (BD 1080p x264).mkv"), encodeV1},
			wantCode: "newer_revision", wantURL: "https://nyaa.si/view/2", wantKind: release.KindEncode, wantRevision: revV2,
		},
		{
			name: "v2 on an unknown tracker, another group's best a remux, remux excluded", cfg: excludeRemux,
			torrents: []seadex.Torrent{otherRemux, encodeV2Unknown},
			wantCode: "none_filtered", wantFilter: FilterRemux,
		},
		{
			name:     "v2 on an unknown tracker, another group's best on AnimeBytes, AnimeBytes off",
			torrents: []seadex.Torrent{otherOnAB, encodeV2Unknown},
			wantCode: "none_filtered", wantFilter: FilterAnimeBytes,
		},
		{
			name: "v2 on an unknown tracker listed first, another group's best a remux, remux excluded", cfg: excludeRemux,
			torrents: []seadex.Torrent{encodeV2Unknown, otherRemux},
			wantCode: "none_filtered", wantFilter: FilterRemux,
		},
		{
			name: "held v1 only on an unknown tracker, v2 a remux, remux excluded, after another group's AnimeBytes best", cfg: excludeRemux,
			torrents: []seadex.Torrent{otherOnAB, remuxV2("Nyaa", "https://nyaa.si/view/2"), g("SomePrivateTracker", "https://tracker.example/view/1", "[G] 91 Days - 04 (BD 1080p x264).mkv")},
			wantCode: "none_filtered", wantFilter: FilterRemux,
		},
		{
			name:     "v2 on an unknown tracker, another group's best a remux, remux kept",
			torrents: []seadex.Torrent{otherRemux, encodeV2Unknown},
			wantCode: "better_release", wantURL: "https://nyaa.si/view/6", wantKind: release.KindRemux, wantTier: TierAlt,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			entry := seadex.Entry{AniListID: 21711, Torrents: tc.torrents}
			item := &library.Item{
				Title: "91 Days", Arr: library.ArrSonarr, HasFile: true,
				Groups:          []string{"g"},
				SeasonGroups:    map[int][]string{1: {"g"}},
				SeasonRevisions: map[int]map[string]release.Revision{1: {"g": revOriginal}},
			}
			m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
			got := New(tc.cfg).Compare([]match.Match{m})
			if len(got) != 1 {
				t.Fatalf("Compare = %d outcomes, want 1", len(got))
			}
			o := &got[0]
			if o.Code() != tc.wantCode || o.Filter != tc.wantFilter {
				t.Fatalf("outcome = %q filter %q, want %q filter %q", o.Code(), o.Filter, tc.wantCode, tc.wantFilter)
			}
			if f := o.Finding; f != nil {
				if f.ReleaseURL != tc.wantURL || f.HeadlineRevision != tc.wantRevision || f.Kind != string(tc.wantKind) {
					t.Errorf("headline %q at %+v, kind %q; want %q at %+v, kind %q", f.ReleaseURL, f.HeadlineRevision, f.Kind, tc.wantURL, tc.wantRevision, tc.wantKind)
				}
				if f.Tier != tc.wantTier {
					t.Errorf("tier = %q, want %q", f.Tier, tc.wantTier)
				}
			}
		})
	}
}

// TestCompareOlderRevisionSilentCode pins the older-revision codes for a copy
// holding G v1 whose newer revision cannot be announced: an announceable best
// is a better_release with the alt tier; otherwise none_at_best when the copy
// also holds a best the filters hide, none_filtered naming the first filter
// that hides a better best, or none_unobtainable. The held group's torrents at
// or below v1 are never a better best.
func TestCompareOlderRevisionSilentCode(t *testing.T) {
	const abURL = "https://animebytes.tv/torrents.php?id=7&torrentid=70"
	g := func(tracker, url, name string, tags ...string) seadex.Torrent {
		return seadex.Torrent{IsBest: true, ReleaseGroup: "G", Tracker: tracker, URL: url, Tags: tags, Files: []seadex.File{{Name: name, Length: 1 << 30}}}
	}
	gV1AB := g("AnimeBytes", abURL, "[G] 91 Days - 04 (BD 1080p x264).mkv")
	gV1Remux := g("Nyaa", "https://nyaa.si/view/1", "[G] 91 Days - 04 (BD Remux 1080p).mkv")
	gV2AB := g("AnimeBytes", "https://animebytes.tv/torrents.php?id=7&torrentid=71", "[G] 91 Days - 04v2 (BD 1080p x264).mkv")
	gV2Remux := g("Nyaa", "https://nyaa.si/view/2", "[G] 91 Days - 04v2 (BD Remux 1080p).mkv")
	gV2Broken := g("Nyaa", "https://nyaa.si/view/3", "[G] 91 Days - 04v2 (BD 1080p x264).mkv", "Broken")
	gV2Unknown := g("SomePrivateTracker", "https://tracker.example/view/5", "[G] 91 Days - 04v2 (BD 1080p x264).mkv")
	gV3Unknown := g("SomePrivateTracker", "https://tracker.example/view/6", "[G] 91 Days - 04v3 (BD 1080p x264).mkv")
	k := func(tracker, url string) seadex.Torrent {
		return seadex.Torrent{IsBest: true, ReleaseGroup: "K", Tracker: tracker, URL: url, Files: []seadex.File{
			{Name: "[K] 91 Days - 04 (BD Remux 1080p).mkv", Length: 1 << 30},
		}}
	}
	kNyaa := k("Nyaa", "https://nyaa.si/view/6")
	kAB := k("AnimeBytes", "https://animebytes.tv/torrents.php?id=8&torrentid=80")
	h := func(tracker, url, name string) seadex.Torrent {
		return seadex.Torrent{IsBest: true, ReleaseGroup: "H", Tracker: tracker, URL: url, Files: []seadex.File{{Name: name, Length: 1 << 30}}}
	}
	hV2AB := h("AnimeBytes", "https://animebytes.tv/torrents.php?id=9&torrentid=90", "[H] 91 Days - 04v2 (BD 1080p x264).mkv")
	hV2Unknown := h("SomePrivateTracker", "https://tracker.example/view/7", "[H] 91 Days - 04v2 (BD 1080p x264).mkv")
	hV3Unknown := h("SomePrivateTracker", "https://tracker.example/view/8", "[H] 91 Days - 04v3 (BD 1080p x264).mkv")
	excludeRemux := Config{Filter: filter.Options{ExcludeRemux: true}}
	excludeBroken := Config{TagFilter: tagfilter.New(map[string][]tagfilter.Surface{"broken": {tagfilter.SurfaceFindings}})}
	gOnly := map[string]release.Revision{"g": revOriginal}
	gAndK := map[string]release.Revision{"g": revOriginal, "k": revOriginal}
	gV1HV2 := map[string]release.Revision{"g": revOriginal, "h": revV2}
	gV2HV1 := map[string]release.Revision{"g": revV2, "h": revOriginal}
	tests := []struct {
		name        string
		cfg         Config
		held        map[string]release.Revision
		torrents    []seadex.Torrent
		wantCode    string
		wantFilter  Filter
		wantTier    findingTier
		wantVerdict audit.Verdict
	}{
		{
			name: "another group's best can be announced", held: gOnly, torrents: []seadex.Torrent{kNyaa, gV2Unknown},
			wantCode: "better_release", wantTier: TierAlt, wantVerdict: audit.VerdictOlderRevision,
		},
		{
			name: "also holds a best the remux filter hides", cfg: excludeRemux, held: gAndK, torrents: []seadex.Torrent{kNyaa, gV2Unknown},
			wantCode: "none_at_best", wantVerdict: audit.VerdictBest,
		},
		{
			name: "also holds a best on AnimeBytes, AnimeBytes off", held: gAndK, torrents: []seadex.Torrent{kAB, gV2Unknown},
			wantCode: "none_at_best", wantVerdict: audit.VerdictBest,
		},
		{
			name: "another group's best behind the remux filter", cfg: excludeRemux, held: gOnly, torrents: []seadex.Torrent{kNyaa, gV2Unknown},
			wantCode: "none_filtered", wantFilter: FilterRemux, wantVerdict: audit.VerdictOlderRevision,
		},
		{
			name: "another group's best on AnimeBytes, AnimeBytes off", held: gOnly, torrents: []seadex.Torrent{kAB, gV2Unknown},
			wantCode: "none_filtered", wantFilter: FilterAnimeBytes, wantVerdict: audit.VerdictOlderRevision,
		},
		{
			name: "newer revision on AnimeBytes, AnimeBytes off", held: gOnly, torrents: []seadex.Torrent{gV2AB, gV3Unknown},
			wantCode: "none_filtered", wantFilter: FilterAnimeBytes, wantVerdict: audit.VerdictOlderRevision,
		},
		{
			name: "newer revision on AnimeBytes, AnimeBytes off, after the held revision a remux, remux excluded", cfg: excludeRemux, held: gOnly,
			torrents: []seadex.Torrent{gV1Remux, gV2AB, gV3Unknown},
			wantCode: "none_filtered", wantFilter: FilterAnimeBytes, wantVerdict: audit.VerdictOlderRevision,
		},
		{
			name: "newer revision behind the remux filter, after the held revision on AnimeBytes, AnimeBytes off", cfg: excludeRemux, held: gOnly,
			torrents: []seadex.Torrent{gV1AB, gV2Remux, gV3Unknown},
			wantCode: "none_filtered", wantFilter: FilterRemux, wantVerdict: audit.VerdictOlderRevision,
		},
		{
			name: "newer revision behind the tag filter, after the held revision on AnimeBytes, AnimeBytes off", cfg: excludeBroken, held: gOnly,
			torrents: []seadex.Torrent{gV1AB, gV2Broken, gV3Unknown},
			wantCode: "none_filtered", wantFilter: FilterTag, wantVerdict: audit.VerdictOlderRevision,
		},
		{
			name: "the first of two filters hiding a better best", cfg: excludeRemux, held: gOnly, torrents: []seadex.Torrent{gV2AB, kNyaa, gV3Unknown},
			wantCode: "none_filtered", wantFilter: FilterAnimeBytes, wantVerdict: audit.VerdictOlderRevision,
		},
		{
			name: "no other best", held: gOnly, torrents: []seadex.Torrent{gV2Unknown},
			wantCode: "none_unobtainable", wantVerdict: audit.VerdictOlderRevision,
		},
		{
			name: "the held revision on AnimeBytes, AnimeBytes off", held: gOnly, torrents: []seadex.Torrent{gV1AB, gV2Unknown},
			wantCode: "none_unobtainable", wantVerdict: audit.VerdictOlderRevision,
		},
		{
			name: "the held revision a remux, remux excluded", cfg: excludeRemux, held: gOnly, torrents: []seadex.Torrent{gV1Remux, gV2Unknown},
			wantCode: "none_unobtainable", wantVerdict: audit.VerdictOlderRevision,
		},
		{
			name: "two groups held, the older one's newer revision on AnimeBytes, AnimeBytes off", held: gV1HV2, torrents: []seadex.Torrent{gV2AB, hV3Unknown},
			wantCode: "none_filtered", wantFilter: FilterAnimeBytes, wantVerdict: audit.VerdictOlderRevision,
		},
		{
			name: "two groups held, the older one's newer revision a remux, remux excluded", cfg: excludeRemux, held: gV1HV2, torrents: []seadex.Torrent{gV2Remux, hV3Unknown},
			wantCode: "none_filtered", wantFilter: FilterRemux, wantVerdict: audit.VerdictOlderRevision,
		},
		{
			name: "two groups held, the older second one's newer revision on AnimeBytes, AnimeBytes off", held: gV2HV1, torrents: []seadex.Torrent{hV2AB, gV3Unknown},
			wantCode: "none_filtered", wantFilter: FilterAnimeBytes, wantVerdict: audit.VerdictOlderRevision,
		},
		{
			name: "two groups held, the newer one's held revision on AnimeBytes, AnimeBytes off", held: gV2HV1, torrents: []seadex.Torrent{gV2AB, gV3Unknown, hV2Unknown},
			wantCode: "none_unobtainable", wantVerdict: audit.VerdictOlderRevision,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			groups := slices.Sorted(maps.Keys(tc.held))
			item := &library.Item{
				Title: "91 Days", Arr: library.ArrSonarr, HasFile: true,
				Groups:          groups,
				SeasonGroups:    map[int][]string{1: groups},
				SeasonRevisions: map[int]map[string]release.Revision{1: tc.held},
			}
			m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: seadex.Entry{AniListID: 21711, Torrents: tc.torrents}, Record: mapping.Record{SeasonTvdb: 1}}
			got := New(tc.cfg).Compare([]match.Match{m})
			if len(got) != 1 {
				t.Fatalf("Compare = %d outcomes, want 1", len(got))
			}
			o := &got[0]
			if o.Code() != tc.wantCode || o.Filter != tc.wantFilter {
				t.Errorf("outcome = %q filter %q, want %q filter %q", o.Code(), o.Filter, tc.wantCode, tc.wantFilter)
			}
			var tier findingTier
			if o.Finding != nil {
				tier = o.Finding.Tier
			}
			if tier != tc.wantTier {
				t.Errorf("tier = %q, want %q", tier, tc.wantTier)
			}
			verdicts := audit.New(audit.Config{TagFilter: tc.cfg.TagFilter, AnimeBytes: tc.cfg.AnimeBytes}).Verdicts([]match.Match{m}, nil, nil)
			if len(verdicts) != 1 || verdicts[0].Verdict != tc.wantVerdict {
				t.Errorf("audit verdicts = %+v, want one %q", verdicts, tc.wantVerdict)
			}
		})
	}
}
