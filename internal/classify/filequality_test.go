package classify

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestFilesQuality pins the shared per-torrent quality classifier the
// indexer's RSS title synthesis consumes: every field comes from the file
// names alone over the payload.Names eligibility rule (a small sidecar-sized
// extra or a creditless clip does not vote), an empty or nameless file list
// yields nothing rather than a fabricated value, and the source is the one most
// names state.
func TestFilesQuality(t *testing.T) {
	tests := []struct {
		name  string
		files []seadex.File
		want  release.Release
	}{
		{"empty file list", nil, release.Release{}},
		{"nameless files only", []seadex.File{{Length: 100}}, release.Release{}},
		{"resolution from the primary payload", []seadex.File{
			{Name: "Show - 01 [1080p][HEVC].mkv", Length: 1_400_000_000},
		}, release.Release{Resolution: "1080p", Words: release.Words{Video: "x265"}}},
		// One excluded name of two would leave neither a resolution nor a source.
		{"small extra does not vote", []seadex.File{
			{Name: "Special - 01 [WEB 480p].mkv", Length: 200_000_000},
			{Name: "Show - 01 [BD 1080p].mkv", Length: 1_400_000_000},
		}, release.Release{Resolution: "1080p", Source: release.SourceBluray}},
		{"creditless extra excluded by the type gate", []seadex.File{
			{Name: "Show - NCED01 [WEB 1080p].mkv", Length: 1000},
			{Name: "Show - 01 [BD 720p].mkv", Length: 1000},
		}, release.Release{Resolution: "720p", Source: release.SourceBluray}},
		{"no marker classifies empty", []seadex.File{
			{Name: "Show - 01.mkv", Length: 1000},
		}, release.Release{}},
		{"Blu-ray Remux", []seadex.File{
			{Name: "[Grp] Show - 01 [BD Remux 1080p].mkv", Length: 1000},
		}, release.Release{Resolution: "1080p", Source: release.SourceBluray, Kind: release.KindRemux}},
		{"Remux with no source word", []seadex.File{
			{Name: "Show.S01E01.1080p.FLAC.2.0.AVC.REMUX-FraMeSToR.mkv", Length: 1000},
		}, release.Release{Resolution: "1080p", Words: release.Words{Video: "x264", Audio: "FLAC"}, Kind: release.KindRemux}},
		{"a sourceless name abstains", []seadex.File{
			{Name: "Show - 01 (1080p).mkv", Length: 1000},
			{Name: "Show - 02 (BD 1080p).mkv", Length: 1000},
		}, release.Release{Resolution: "1080p", Source: release.SourceBluray}},
		{"stage events larger than the episodes", []seadex.File{
			{Name: "Horimiya - The Missing Pieces - Episode 01 - Class Trip 1080p BDRip x265 FLAC 2.0 Kira [SEV].mkv", Length: 3_300_000_000},
			{Name: "Horimiya - The Missing Pieces - Episode 02 - School Tour 1080p BDRip x265 FLAC 2.0 Kira [SEV].mkv", Length: 3_300_000_000},
			{Name: "[Special Event  - Halloween Party - Evening Performance] Horimiya - The Missing Pieces.mkv", Length: 10_600_000_000},
			{Name: "[Special Event  - Halloween Party - Afternoon Performance] Horimiya - The Missing Pieces.mkv", Length: 10_600_000_000},
		}, release.Release{Resolution: "1080p", Source: release.SourceBluray, Words: release.Words{Video: "x265", Audio: "FLAC"}}},
		{"a live event of another height", []seadex.File{
			{Name: "[Commie] Yowamushi Pedal - 01 [BD 720p AAC] [AE9A33C9].mkv", Length: 797_000_000},
			{Name: "[Commie] Yowamushi Pedal - 38 [BD 720p AAC] [5BC05535].mkv", Length: 797_000_000},
			{Name: "[CommieRaws] Yowamushi Pedal - Pre-air Live Event [BD 1080p AAC] [642FA55A].mkv", Length: 2_241_000_000},
		}, release.Release{Resolution: "720p", Source: release.SourceBluray, Words: release.Words{Audio: "AAC"}}},
		{"disagreeing names leave the source unset", []seadex.File{
			{Name: "Show - 01 (BD 1080p).mkv", Length: 1000},
			{Name: "Show - 02 (WEB 1080p).mkv", Length: 1000},
		}, release.Release{Resolution: "1080p"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Files(&seadex.Torrent{Files: tt.files}, false)
			if got.Resolution != tt.want.Resolution || got.Source != tt.want.Source || got.Words != tt.want.Words ||
				(got.Kind == release.KindRemux) != (tt.want.Kind == release.KindRemux) {
				t.Errorf("Files(%+v) = %+v, want %+v", tt.files, got, tt.want)
			}
		})
	}
}
