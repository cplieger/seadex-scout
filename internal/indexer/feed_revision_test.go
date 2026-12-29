package indexer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/classify"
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
			"86 Eighty Six S01 REPACK 1080p BluRay x265 Opus Dual Audio [koala]",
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
			"Given (2020) REPACK 1080p BluRay Remux DTS [PTP]",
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
		got := synthesizeTitle(&tc.tor, &tc.meta, true)
		if got != tc.want {
			t.Errorf("synthesizeTitle(%s) = %q, want %q", tc.desc, got, tc.want)
			continue
		}
		payloadRev := classify.Files(&tc.tor, false).Revision
		if read := release.ParseTitleRevision(got, false); payloadRev.Explicit() && strings.Contains(got, payloadRev.Token()) && read.Version != payloadRev.Version {
			t.Errorf("synthesizeTitle(%s) = %q reads version %d, want the payload's %d", tc.desc, got, read.Version, payloadRev.Version)
		}
	}
}

func TestTwinTitleCarriesPayloadRevision(t *testing.T) {
	tor := seadex.Torrent{ReleaseGroup: "Grp", Files: []seadex.File{{Name: "[Grp] Show Movie 01v2 [BD 1080p].mkv", Length: 1 << 30}}}
	info := EntryInfo{TvdbID: routedTvdbID, Title: "Show Movie", SeriesTitle: "Show", TwinEpisodes: []int{3}, TwinEntryEpisodes: 1, SeasonKnown: true}
	if got, want := twinTitle(&tor, &info), "Show S00E03 [v2] 1080p BluRay [Grp]"; got != want {
		t.Errorf("twinTitle(v2 film) = %q, want %q", got, want)
	}
}
