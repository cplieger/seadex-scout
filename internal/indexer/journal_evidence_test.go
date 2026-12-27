package indexer

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestASnapshotIsServedWhateverItsStamps: a snapshot is served as it was
// written, whichever stamps its rows and records carry: every row, and every
// record's swap title and twin. Titles under the "titles" key, which older
// builds edited, are not read as harvested ones.
func TestASnapshotIsServedWhateverItsStamps(t *testing.T) {
	seen := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	doc := `{"version":2,` +
		`"owners":{"1":[{"key":"nyaa:500","title":"Show S02E05 1080p","non_film":true}],` +
		`"2":[{"key":"nyaa:501","title":"Other S01E01 1080p","title_policy":` + stampJSON + `,"non_film":true}],` +
		`"3":[{"key":"nyaa:502","sonarr_title":"Initial D S03E01-E02 1080p [GrpA]","title_policy":9}]},` +
		`"published":{"nyaa:500":true},` +
		`"titles":{"nyaa:500":"Show S02E05 1080p","nyaa:501":"old"},"harvested_titles":{"nyaa:501":"Other S01 1080p"},` +
		`"nyaa_feed":[{"FirstSeen":"` + seen + `","Key":"nyaa:500","Title":"Show S02E05 1080p","GUID":"https://nyaa.si/view/500"},` +
		`{"FirstSeen":"` + seen + `","TitlePolicy":` + stampJSON + `,"Key":"nyaa:501","Title":"Other","GUID":"https://nyaa.si/view/501"},` +
		`{"FirstSeen":"` + seen + `","TitlePolicy":9,"Key":"nyaa:502","Title":"Initial D Third Stage (2001) 1080p [GrpA]","GUID":"https://nyaa.si/view/502"}],` +
		`"ab_feed":[]}`
	path := filepath.Join(t.TempDir(), "feed.json")
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
	snap := decodedSnapshot(t, path)
	if got := snap.Titles; len(got) != 1 || got["nyaa:501"] != "Other S01 1080p" {
		t.Errorf("harvested titles = %v, want only harvested_titles read", got)
	}
	set := projectCuration(snap.Owners)
	for page, want := range map[string][2]string{
		"https://nyaa.si/view/500": {"Show S02E05 1080p", ""},
		"https://nyaa.si/view/501": {"Other S01E01 1080p", ""},
		"https://nyaa.si/view/502": {"", "Initial D S03E01-E02 1080p [GrpA]"},
	} {
		if v := set.lookup(upstreamNyaa, "", page, page); !v.matched || v.title != want[0] || v.sonarrTitle != want[1] {
			t.Errorf("lookup(%s) = %+v, want a match with swap title %q and twin %q", page, v, want[0], want[1])
		}
	}
	got := titlesOf(served(t, path, requesterMovies))
	if want := []string{"Show S02E05 1080p", "Other", "Initial D Third Stage (2001) 1080p [GrpA]"}; !slices.Equal(got, want) {
		t.Errorf("RSS serves %q, want every row %q", got, want)
	}
}

// TestSeasonCountsReadsEachFileOwnKey: a batch directory named for
// an SxxExx range does not speak for absolute-numbered files inside it, so
// the map's range labels the pack.
func TestSeasonCountsReadsEachFileOwnKey(t *testing.T) {
	tor := &seadex.Torrent{Files: []seadex.File{
		{Name: "Show S01E01-E12 [Grp]/Show - 13 (1080p).mkv"},
		{Name: "Show S01E01-E12 [Grp]/Show - 14 (1080p).mkv"},
	}}
	s, ok := packSeasonNumber(tor, &EntryInfo{TvdbID: routedTvdbID, Seasons: []SeasonRange{{Season: 2, First: 13, Last: 24}}})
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
	if got, want := representativeFile(files), "Show - S01E05 (1080p).mkv"; got != want {
		t.Errorf("representativeFile = %q, want %q (the file with its own SxxExx token)", got, want)
	}
}
