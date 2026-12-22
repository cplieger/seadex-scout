package indexer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

func episodeFiles(format string, n int) []seadex.File {
	files := make([]seadex.File, 0, n)
	for i := 1; i <= n; i++ {
		files = append(files, seadex.File{Name: fmt.Sprintf(format, i), Length: 1 << 30})
	}
	return files
}

// mixedPackFiles is a 12-episode season pack whose group reissued one episode:
// eleven untokened files and S01E07 as v2.
func mixedPackFiles() []seadex.File {
	files := episodeFiles("[Grp] Show - S01E%02d (BD 1080p).mkv", 12)
	files[6].Name = "[Grp] Show - S01E07v2 (BD 1080p).mkv"
	return files
}

func TestSynthesizeTitleCarriesPayloadRevision(t *testing.T) {
	mixed := mixedPackFiles()
	tests := []struct {
		desc string
		tor  seadex.Torrent
		meta EntryInfo
		want string
	}{
		{
			"repack pack",
			seadex.Torrent{ReleaseGroup: "koala", DualAudio: true, Files: episodeFiles("86.Eighty.Six.S01E%02d.REPACK.1080p.Blu-ray.Opus2.0.x265-koala.mkv", 3)},
			EntryInfo{TvdbID: routedTvdbID, Title: "86 Eighty Six", Season: 1, SeasonKnown: true},
			"86 Eighty Six S01 REPACK 1080p BluRay Dual Audio [koala]",
		},
		{
			"v2 pack",
			seadex.Torrent{ReleaseGroup: "Grp", Files: episodeFiles("[Grp] Show - S01E%02dv2 (BD 1080p).mkv", 12)},
			EntryInfo{TvdbID: routedTvdbID, Title: "Show", Season: 1, SeasonKnown: true},
			"Show S01 [v2] 1080p BluRay [Grp]",
		},
		{
			"pack whose one reissued episode is v2",
			seadex.Torrent{ReleaseGroup: "Grp", Files: mixed},
			EntryInfo{TvdbID: routedTvdbID, Title: "Show", Season: 1, SeasonKnown: true},
			"Show S01 [v2] 1080p BluRay [Grp]",
		},
		{
			"pack with no reissued episode",
			seadex.Torrent{ReleaseGroup: "Grp", Files: episodeFiles("[Grp] Show - S01E%02d (BD 1080p).mkv", 12)},
			EntryInfo{TvdbID: routedTvdbID, Title: "Show", Season: 1, SeasonKnown: true},
			"Show S01 1080p BluRay [Grp]",
		},
		{
			"single v2 episode: the token is written without the version, which the revision token carries",
			seadex.Torrent{ReleaseGroup: "Grp", Files: []seadex.File{{Name: "[Grp] Show - S01E05v2 (BD 1080p).mkv", Length: 1 << 30}}},
			EntryInfo{TvdbID: routedTvdbID, Title: "Show", Season: 1, SeasonKnown: true},
			"Show S01E05 [v2] 1080p BluRay [Grp]",
		},
		{
			"repack film",
			seadex.Torrent{ReleaseGroup: "PTP", Files: []seadex.File{{Name: "Given.2020.REPACK.1080p.BluRay.REMUX.DTS-HD.MA.5.1.AVC-PTP.mkv", Length: 1 << 30}}},
			EntryInfo{Title: "Given", Year: 2020, Kind: KindMovie},
			"Given (2020) REPACK 1080p BluRay Remux [PTP]",
		},
		{
			"pack beside a full-size versioned bonus",
			seadex.Torrent{ReleaseGroup: "Grp", Files: append(episodeFiles("[Grp] Show - S01E%02d (BD 1080p).mkv", 2), seadex.File{Name: "[Grp] Making Of [v2] (BD 1080p).mkv", Length: 1 << 30})},
			EntryInfo{TvdbID: routedTvdbID, Title: "Show", Season: 1, SeasonKnown: true},
			"Show S01 1080p BluRay [Grp]",
		},
		{
			"no flag to sit before",
			seadex.Torrent{Files: []seadex.File{{Name: "Show.S01E01.REPACK.mkv", Length: 1 << 30}, {Name: "Show.S01E02.REPACK.mkv", Length: 1 << 30}}},
			EntryInfo{TvdbID: routedTvdbID, Title: "Show", Season: 1, SeasonKnown: true},
			"Show S01",
		},
		{
			"show title already reads higher",
			seadex.Torrent{ReleaseGroup: "Grp", Files: episodeFiles("[Grp] Proper Show - S01E%02dv2 (BD 1080p).mkv", 2)},
			EntryInfo{TvdbID: routedTvdbID, Title: "The Proper Show", Season: 1, SeasonKnown: true},
			"The Proper Show S01 1080p BluRay [Grp]",
		},
	}
	for _, tc := range tests {
		got := synthesizeTitle(&tc.tor, &tc.meta)
		if got != tc.want {
			t.Errorf("synthesizeTitle(%s) = %q, want %q", tc.desc, got, tc.want)
			continue
		}
		payloadRev := classify.PayloadRevision(tc.tor.Files)
		if read := release.ParseTitleRevision(got); payloadRev.Explicit() && strings.Contains(got, payloadRev.Token()) && read.Version != payloadRev.Version {
			t.Errorf("synthesizeTitle(%s) = %q reads version %d, want the payload's %d", tc.desc, got, read.Version, payloadRev.Version)
		}
	}
}

func TestTwinTitleCarriesPayloadRevision(t *testing.T) {
	tor := seadex.Torrent{ReleaseGroup: "Grp", Files: []seadex.File{{Name: "[Grp] Show Movie 01v2 [BD 1080p].mkv", Length: 1 << 30}}}
	info := EntryInfo{TvdbID: routedTvdbID, Title: "Show Movie", SeriesTitle: "Show", TwinEpisodes: []int{3}, TwinEntryEpisodes: 1, SeasonKnown: true}
	if got, want := twinTitle(testCheck(t), &tor, &info), "Show S00E03 [v2] 1080p BluRay [Grp]"; got != want {
		t.Errorf("twinTitle(v2 film) = %q, want %q", got, want)
	}
}

// TestTitleAuditRevisesAfterThePlacementToken: a harvested title reading an
// older revision than the payload gets the payload's token right after its
// placement token, when both lines read it plainly and the result reads as
// the same placement at the payload's revision; a pack's revision goes only
// onto a title that names the whole season, since it may be another episode's.
func TestTitleAuditRevisesAfterThePlacementToken(t *testing.T) {
	v2 := release.Revision{Version: 2, Marker: release.RevisionVersion}
	repack := release.Revision{Version: 2, Marker: release.RevisionRepack}
	long := "Show S01 " + strings.Repeat("x", maxPersistedFieldBytes) + " [Blu-ray / MKV / 1080p]"
	pack := func(rev release.Revision) fileFacts { return fileFacts{Grade: packEvidencePack, Revision: rev} }
	single := func(rev release.Revision, span payload.EpisodeSpan) fileFacts {
		return fileFacts{Grade: packEvidenceSingle, Revision: rev, Span: span, Spanned: true}
	}
	tests := []struct {
		desc  string
		title string
		files fileFacts
		want  string
	}{
		{"season pack", "Show S01 [Blu-ray / MKV / 1080p]", pack(v2), "Show S01 [v2] [Blu-ray / MKV / 1080p]"},
		{"episode", "Show - S01E05 [1080p][Grp]", single(repack, payload.EpisodeSpan{Season: 1, First: 5, Last: 5}), "Show - S01E05 REPACK [1080p][Grp]"},
		{"absolute episode", "[Grp] Show - 07 [1080p]", single(v2, payload.EpisodeSpan{Season: payload.AbsoluteSeason, First: 7, Last: 7}), "[Grp] Show - 07 [v2] [1080p]"},
		{"an episode over a pack", "Show - S01E05 [1080p][Grp]", pack(repack), "Show - S01E05 [1080p][Grp]"},
		{"an absolute episode over a pack", "[Grp] Show - 07 [1080p]", pack(v2), "[Grp] Show - 07 [1080p]"},
		{"season extras would read as the season", "Show - S01 EXTRAS [1080p]", pack(v2), "Show - S01 EXTRAS [1080p]"},
		{"already v2", "Show S01 [v2] [Blu-ray / MKV / 1080p]", pack(v2), "Show S01 [v2] [Blu-ray / MKV / 1080p]"},
		{"no season token", "Show [Blu-ray / MKV / 1080p]", pack(v2), "Show [Blu-ray / MKV / 1080p]"},
		{"token would end the title", "Show S01", pack(v2), "Show S01"},
		{"original payload", "Show S01 [Blu-ray]", pack(release.Revision{Version: 1, Marker: release.RevisionNone}), "Show S01 [Blu-ray]"},
		{"unknown payload", "Show S01 [Blu-ray]", pack(release.Revision{}), "Show S01 [Blu-ray]"},
		{"over the persisted cap, which no read proves", long, pack(v2), ""},
	}
	for _, tc := range tests {
		audit := titleAudit{census: map[string]packCensus{"k": factsCensus(tc.files)}, check: testCheck(t)}
		if got, _ := audit.served("k", tc.title); got != tc.want {
			t.Errorf("served(%s, %+v) = %q, want %q", tc.desc, tc.files, got, tc.want)
		}
	}
}

// TestApplyTitlesRevisesHarvestedTitleIdempotently: the revision edit is
// served on the item while the cache keeps the raw tracker title, so every
// pass decides again from what the tracker wrote and gets the same title; an
// item the audit holds no census for keeps the title it carries.
func TestApplyTitlesRevisesHarvestedTitleIdempotently(t *testing.T) {
	census := censusOver(map[string][]curatedRef{
		"ab:1": {{entry: &seadex.Entry{AniListID: 1}, torrent: &seadex.Torrent{Files: episodeFiles("[Grp] Show - S01E%02dv2 (BD 1080p).mkv", 3)}}},
	}, routedInfo)
	const raw = "Show S01 [Blu-ray / MKV / 1080p]"
	titles := map[string]string{"ab:1": raw}
	items := []journalItem{{Key: "ab:1"}}
	audit := titleAudit{census: census, check: testCheck(t)}
	want := "Show S01 [v2] [Blu-ray / MKV / 1080p]"
	applyTitles(approvedThisPass(items), titles, audit)
	if items[0].Title != want || titles["ab:1"] != raw {
		t.Fatalf("applyTitles first pass: item %q, cache %q; want item %q and the raw title cached", items[0].Title, titles["ab:1"], want)
	}
	again := []journalItem{{Key: "ab:1"}}
	applyTitles(approvedThisPass(again), titles, audit)
	if again[0].Title != want {
		t.Errorf("applyTitles second pass = %q, want the unchanged %q", again[0].Title, want)
	}
	mixed := censusOver(map[string][]curatedRef{
		"ab:2": {{entry: &seadex.Entry{AniListID: 2}, torrent: &seadex.Torrent{Files: mixedPackFiles()}}},
	}, routedInfo)
	mixedTitles := map[string]string{"ab:2": "Show S01 [Blu-ray / MKV / 1080p]"}
	mixedItems := []journalItem{{Key: "ab:2"}}
	applyTitles(approvedThisPass(mixedItems), mixedTitles, titleAudit{census: mixed, check: testCheck(t)})
	if mixedItems[0].Title != "Show S01 [v2] [Blu-ray / MKV / 1080p]" {
		t.Errorf("applyTitles(pack whose one reissued episode is v2) = %q, want the harvested title carrying [v2]", mixedItems[0].Title)
	}
	carried := []journalItem{{Key: "ab:1", Title: want}}
	applyTitles(approvedThisPass(carried), map[string]string{"ab:1": raw}, titleAudit{})
	if carried[0].Title != want {
		t.Errorf("applyTitles without census evidence = %q, want the title the item carries %q", carried[0].Title, want)
	}
}
