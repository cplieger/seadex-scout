package classify

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestFileQuality pins the shared per-torrent quality classifier the
// indexer's RSS title synthesis consumes: every field comes from the file
// names alone over the payload.Names eligibility rule (a small sidecar-sized
// extra or a creditless clip does not vote), an empty or nameless file list
// yields nothing rather than a fabricated value, and the source is read only
// when the names stating one agree.
func TestFileQuality(t *testing.T) {
	tests := []struct {
		name  string
		files []seadex.File
		want  Quality
	}{
		{"empty file list", nil, Quality{}},
		{"nameless files only", []seadex.File{{Length: 100}}, Quality{}},
		{"resolution from the primary payload", []seadex.File{
			{Name: "Show - 01 [1080p][HEVC].mkv", Length: 1_400_000_000},
		}, Quality{Resolution: "1080p", Words: release.Words{Video: "x265"}}},
		// The excluded file is listed FIRST in every eligibility case:
		// release.Classify keeps the first observed resolution and a disagreeing
		// family drops the source, so a regression that lets every raw name vote
		// would classify from the excluded file and fail the case.
		{"small extra does not vote", []seadex.File{
			{Name: "Special - 01 [WEB 480p].mkv", Length: 200_000_000},
			{Name: "Show - 01 [BD 1080p].mkv", Length: 1_400_000_000},
		}, Quality{Resolution: "1080p", Source: release.SourceBluray}},
		{"creditless extra excluded by the type gate", []seadex.File{
			{Name: "Show - NCED01 [WEB 1080p].mkv", Length: 1000},
			{Name: "Show - 01 [BD 720p].mkv", Length: 1000},
		}, Quality{Resolution: "720p", Source: release.SourceBluray}},
		{"no marker classifies empty", []seadex.File{
			{Name: "Show - 01.mkv", Length: 1000},
		}, Quality{}},
		{"Blu-ray Remux", []seadex.File{
			{Name: "[Grp] Show - 01 [BD Remux 1080p].mkv", Length: 1000},
		}, Quality{Resolution: "1080p", Source: release.SourceBluray, Remux: true}},
		{"Remux with no source word", []seadex.File{
			{Name: "Show.S01E01.1080p.FLAC.2.0.AVC.REMUX-FraMeSToR.mkv", Length: 1000},
		}, Quality{Resolution: "1080p", Words: release.Words{Video: "x264", Audio: "FLAC"}, Remux: true}},
		{"a sourceless name abstains", []seadex.File{
			{Name: "Show - 01 (1080p).mkv", Length: 1000},
			{Name: "Show - 02 (BD 1080p).mkv", Length: 1000},
		}, Quality{Resolution: "1080p", Source: release.SourceBluray}},
		{"disagreeing names leave the source unset", []seadex.File{
			{Name: "Show - 01 (BD 1080p).mkv", Length: 1000},
			{Name: "Show - 02 (WEB 1080p).mkv", Length: 1000},
		}, Quality{Resolution: "1080p"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FileQuality(tt.files); got != tt.want {
				t.Errorf("FileQuality(%+v) = %+v, want %+v", tt.files, got, tt.want)
			}
		})
	}
}
