package indexer

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// decuratedHolder is a live listing under nyaa:41 carrying hash h, a single
// episode ep of season 1.
func decuratedHolder(h, ep string) seadex.Torrent {
	return seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/41", InfoHash: h, IsBest: true, ReleaseGroup: "G",
		Files: []seadex.File{{Length: 1 << 30, Name: "Show - S01E" + ep + " (1080p) [G].mkv"}},
	}
}

// decuratedItem writes a snapshot whose nyaa:42 item left the curation set
// with proof hash h: title (edited from raw), tvdb id and twin as given.
func decuratedItem(t *testing.T, path, h, title, raw, twin string, tvdb int) {
	t.Helper()
	first := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	it := journalItem{
		Title: title, GUID: "https://nyaa.si/view/42", PubDate: first, Key: "nyaa:42", AniListID: 7,
		FirstSeen: first, Proof: h, NonFilm: true, TvdbID: tvdb,
	}
	it.setTwin(twin)
	writeSnapshotFile(t, path, &snapshot{
		Published: map[string]bool{"nyaa:42": true, "nyaa:h:" + h: true},
		Titles:    map[string]string{"nyaa:42": raw},
		NyaaFeed:  []journalItem{it},
	})
}

// TestADecuratedItemsHoldersOnlyRemove (STORE-DESIGN 6.3; section 8 test
// 8): the live listings that carry a de-curated item's proof hash under
// another key vote on it as on a live item, and only remove: a second
// positive tvdb id removes the id, a different or missing twin removes the
// twin, a holder whose files contradict the stored edit serves the raw
// title, and an agreeing holder keeps everything, across a reload too.
func TestADecuratedItemsHoldersOnlyRemove(t *testing.T) {
	h := strings.Repeat("a", 40)
	const (
		raw    = "Show - S01 (1080p) [G]"
		edited = "Show - S01E05 (1080p) [G]"
	)
	holderInfo := func(tvdb, twinEp int) EntryInfoFunc {
		return func(alID int) EntryInfo {
			info := deferralInfo(alID)
			info.TvdbID = tvdb
			if twinEp > 0 {
				info.SeriesTitle, info.TwinEpisodes, info.TwinEntryEpisodes = "Code Geass", []int{twinEp}, 1
			}
			return info
		}
	}
	twinOf := func(ep int) string {
		tor := decuratedHolder(h, "05")
		info := holderInfo(79525, ep)(8)
		cand, _, _, ok := twinCandidate(&tor, &info)
		if !ok {
			t.Fatalf("no twin candidate for episode %d", ep)
		}
		return cand.title
	}
	ample := readBudget{reads: 1 << 20, within: time.Hour}
	for _, tc := range []struct {
		name      string
		holders   []seadex.Torrent
		info      EntryInfoFunc
		reads     readBudget
		wantTitle string
		wantTvdb  int
		wantTwin  bool
	}{
		{name: "an agreeing holder keeps everything", holders: []seadex.Torrent{decuratedHolder(h, "05")}, info: holderInfo(79525, 4), reads: ample, wantTitle: edited, wantTvdb: 79525, wantTwin: true},
		{name: "another positive tvdb id removes the id", holders: []seadex.Torrent{decuratedHolder(h, "05")}, info: holderInfo(102261, 4), reads: ample, wantTitle: edited, wantTwin: true},
		{name: "a holder with no id abstains", holders: []seadex.Torrent{decuratedHolder(h, "05")}, info: holderInfo(0, 4), reads: ample, wantTitle: edited, wantTvdb: 79525, wantTwin: true},
		{name: "a different twin removes the twin", holders: []seadex.Torrent{decuratedHolder(h, "05")}, info: holderInfo(79525, 5), reads: ample, wantTitle: edited, wantTvdb: 79525},
		{name: "a missing twin removes the twin", holders: []seadex.Torrent{decuratedHolder(h, "05")}, info: holderInfo(79525, 0), reads: ample, wantTitle: edited, wantTvdb: 79525},
		{name: "a holder of another episode removes the edit", holders: []seadex.Torrent{decuratedHolder(h, "06")}, info: holderInfo(79525, 4), reads: ample, wantTitle: raw, wantTvdb: 79525, wantTwin: true},
		{name: "holders contradicting each other remove the edit with no read", holders: []seadex.Torrent{decuratedHolder(h, "05"), decuratedHolder(h, "06")}, info: holderInfo(79525, 0), reads: noReads, wantTitle: raw, wantTvdb: 79525},
		{name: "a deferred read removes nothing a read must decide", holders: []seadex.Torrent{decuratedHolder(h, "06")}, info: holderInfo(79525, 4), reads: noReads, wantTitle: edited, wantTvdb: 79525, wantTwin: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "feed.json")
			decuratedItem(t, path, h, edited, raw, twinOf(4), 79525)
			w := newTestWriter(path, "", false)
			rebuildWith(t, w, tc.reads, time.Now().UTC(), []seadex.Entry{{AniListID: 8, Torrents: tc.holders}}, tc.info, QuickPass)
			it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:42")
			if it.Title != tc.wantTitle || it.TvdbID != tc.wantTvdb || (it.SonarrTitle != "") != tc.wantTwin {
				t.Errorf("(Title, TvdbID, twin) = (%q, %d, %q), want (%q, %d, twin %v)", it.Title, it.TvdbID, it.SonarrTitle, tc.wantTitle, tc.wantTvdb, tc.wantTwin)
			}
			// A reload and an agreeing holder add nothing back (the deviation of 6.3).
			w = newTestWriter(path, "", false)
			rebuildWith(t, w, ample, time.Now().UTC(), []seadex.Entry{{AniListID: 8, Torrents: []seadex.Torrent{decuratedHolder(h, "05")}}}, holderInfo(79525, 4), QuickPass)
			again := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:42")
			if again.Title != it.Title || again.TvdbID != it.TvdbID || again.SonarrTitle != it.SonarrTitle {
				t.Errorf("after an agreeing reload (Title, TvdbID, twin) = (%q, %d, %q), want what the first pass left (%q, %d, %q)", again.Title, again.TvdbID, again.SonarrTitle, it.Title, it.TvdbID, it.SonarrTitle)
			}
		})
	}
}

// TestADecuratedItemWhoseOrderIdIsRemovedStaysWithheld (6.3 with 6.4): a
// de-curated series item withheld for a non-aired order by its stored TVDB id
// loses that id to a conflicting holder and stays withheld, though nothing
// can tell its series' order any more.
func TestADecuratedItemWhoseOrderIdIsRemovedStaysWithheld(t *testing.T) {
	h := strings.Repeat("a", 40)
	path := filepath.Join(t.TempDir(), "feed.json")
	decuratedItem(t, path, h, "Show - S01E05 (1080p) [G]", "Show - S01 (1080p) [G]", "", 102261)
	pass := func(holders []seadex.Torrent) {
		t.Helper()
		w := newTestWriter(path, "", false)
		info := func(alID int) EntryInfo {
			if alID == 8 {
				return EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: 79525}
			}
			return EntryInfo{}
		}
		orders := FeedInfo{Entry: info, NonAiredOrder: func(id int) bool { return id == 102261 }}
		if err := w.Rebuild(t.Context(), []seadex.Entry{{AniListID: 8, Torrents: holders}}, orders, QuickPass); err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
	}
	pass([]seadex.Torrent{decuratedHolder(h, "05")})
	it := journalItemForKey(t, readSnapshotFile(t, path).NyaaFeed, "nyaa:42")
	if it.TvdbID != 0 || it.TitlePolicy != 0 {
		t.Errorf("(TvdbID, stamp) = (%d, %d), want the id removed and the item withheld", it.TvdbID, it.TitlePolicy)
	}
	pass(nil)
	if got := titlesOf(served(t, path, requesterAny)); len(got) != 0 {
		t.Errorf("served %q once the holder left, want nothing", got)
	}
}
