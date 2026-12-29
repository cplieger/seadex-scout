package indexer

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestSeasonCountsReadsEachFileOwnKey: a batch directory named for
// an SxxExx range does not speak for absolute-numbered files inside it, so
// the map's range labels the pack.
func TestSeasonCountsReadsEachFileOwnKey(t *testing.T) {
	tor := &seadex.Torrent{Files: []seadex.File{
		{Name: "Show S01E01-E12 [Grp]/Show - 13 (1080p).mkv"},
		{Name: "Show S01E01-E12 [Grp]/Show - 14 (1080p).mkv"},
	}}
	s, ok := packSeasonNumber(censusOf(tor.Files), &EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 2, First: 13, Last: 24}}})
	if !ok || s != 2 {
		t.Errorf("packSeasonNumber = %d, %v, want 2, true (the range, not the directory's S01)", s, ok)
	}
}

// TestRepresentativeFileReadsEachFileOwnKey: a batch directory named for an
// SxxExx range does not make a file numbered on its own an SxxExx file.
func TestRepresentativeFileReadsEachFileOwnKey(t *testing.T) {
	files := []seadex.File{
		{Name: "Show S01E01-E12 [Grp]/Show - 13 (1080p).mkv", Length: 1 << 30},
		{Name: "Show - S01E05 (1080p).mkv", Length: 1 << 30},
	}
	if got, want := representativeFile(files).Name, "Show - S01E05 (1080p).mkv"; got != want {
		t.Errorf("representativeFile = %q, want %q (the file with its own SxxExx token)", got, want)
	}
}
