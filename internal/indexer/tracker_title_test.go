package indexer

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestATrackersSeasonTitleTellsTheReissue: under a tracker's title of a whole
// season, Sonarr still sees that the files are a reissue.
func TestATrackersSeasonTitleTellsTheReissue(t *testing.T) {
	file := func(name string) *seadex.Torrent {
		return &seadex.Torrent{Files: []seadex.File{{Name: name, Length: 1 << 30}}}
	}
	v2, repack := file("Show - 07v2.mkv"), file("Show.S01E07.REPACK.mkv")
	long := "Show S01 [Blu-ray] "
	long += strings.Repeat("x", maxPersistedFieldBytes-2-len(long))
	for name, tc := range map[string]struct {
		title, want string
		files       *seadex.Torrent
	}{
		"a reissued episode in the pack": {"[WOR] Noragami S01 [Blu-ray][MKV][h265 10-bit][1080p]", "[WOR] Noragami S01 [v2] [Blu-ray][MKV][h265 10-bit][1080p]", v2},
		"a repack":                       {"[WOR] Noragami S01 [Blu-ray][1080p]", "[WOR] Noragami S01 REPACK [Blu-ray][1080p]", repack},
		"round brackets":                 {"[FLE] Solo Leveling - S02 (BD 1080p) [Dual Audio]", "[FLE] Solo Leveling - S02 [v2] (BD 1080p) [Dual Audio]", v2},
		"extras stay extras":             {"Show S01 EXTRAS [1080p]", "Show S01 EXTRAS [v2] [1080p]", v2},
		"already told":                   {"Show S01 v2 [1080p]", "Show S01 v2 [1080p]", v2},
		"an original":                    {"Show S01 [1080p]", "Show S01 [1080p]", file("Show - 07.mkv")},
		"one episode, maybe another":     {"Show - S01E05 [1080p]", "Show - S01E05 [1080p]", v2},
		"a season and one episode":       {"[WOR] Noragami S01 - 05 [1080p]", "[WOR] Noragami S01 - 05 [1080p]", v2},
		"one absolute episode":           {"[G] Show - 07 [1080p]", "[G] Show - 07 [1080p]", v2},
		"no season":                      {"[A&C] Dragon Ball Super [BDRip 1080p]", "[A&C] Dragon Ball Super [BDRip 1080p]", v2},
		"nothing behind the season":      {"Show S01", "Show S01", v2},
		"over the length a row may have": {long, long, v2},
	} {
		t.Run(name, func(t *testing.T) {
			if got := seasonRevised(tc.title, tc.files); got != tc.want {
				t.Errorf("seasonRevised(%q) = %q, want %q", tc.title, got, tc.want)
			}
		})
	}
}

// TestRSSKeepsTheReissueUnderATrackersTitle: a pack the ID map does not place is
// served under its tracker's title, with the v2 of its one reissued episode, and
// the next pass serves the same.
func TestRSSKeepsTheReissueUnderATrackersTitle(t *testing.T) {
	const raw, want = "[G] Show S01 [Web][MKV][1080p]", "[G] Show S01 [v2] [Web][MKV][1080p]"
	_, srv := newHarvestMock(func(int) string {
		return torznabBody(torznabItem(raw, "https://nyaa.si/view/500"))
	})
	defer srv.Close()
	entry := nyaaEntry(1000, 500, true, "[G] Show - 01.mkv")
	entry.Torrents[0].Files = nil
	for _, name := range []string{"[G] Show - 01.mkv", "[G] Show - 02v2.mkv", "[G] Show - 03.mkv"} {
		entry.Torrents[0].Files = append(entry.Torrents[0].Files, seadex.File{Name: name, Length: 1 << 30})
	}
	info := FeedInfo{Entry: func(int) EntryInfo { return EntryInfo{Title: "Show", Kind: KindSeries} }}
	path := filepath.Join(t.TempDir(), "feed.json")
	seedLedgerWithCursor(t, path, "")
	w := NewFeedWriter(onStore(t, path, &FeedWriterConfig{Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "k"})}), nil, srv.Client())
	for i := range 2 {
		if err := w.rebuild(t.Context(), []seadex.Entry{entry}, info); err != nil {
			t.Fatalf("pass %d: %v", i+1, err)
		}
		if got := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:500").Title; got != want {
			t.Errorf("after pass %d the title is %q, want %q", i+1, got, want)
		}
	}
}
