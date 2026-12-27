package indexer

import (
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// noReads is a read budget that leaves every title read unmade.
var noReads = readBudget{}

// oneRead is a read budget that lets one title read through per unit.
var oneRead = readBudget{reads: 1, within: time.Hour}

// showTorrent is a single-episode release and showInfo the entry that places
// it as Show S01E01.
func showTorrent() seadex.Torrent {
	return seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/11", ReleaseGroup: "G",
		Files: []seadex.File{{Length: 1 << 30, Name: "Show - S01E01 (1080p) [G].mkv"}},
	}
}

// bareShowTorrent is showTorrent with no resolution in its file name, so the
// title built for it does not stand (stands) and a tracker's may be served.
func bareShowTorrent() seadex.Torrent {
	tor := showTorrent()
	tor.Files = []seadex.File{{Length: 1 << 30, Name: "Show - S01E01 [G].mkv"}}
	return tor
}

func showInfo(int) EntryInfo {
	return EntryInfo{TvdbID: routedTvdbID, Title: "Show", Kind: KindSeries, Season: 1, SeasonKnown: true}
}

// routedTvdbID is a fixture entry's Sonarr route, the TVDB series its
// mapping record names: an entry with none gets no app-made placement.
const routedTvdbID = 4242

// routedInfo gives every entry routedTvdbID and nothing else, and routedFeed
// is a pass's facts made of it.
func routedInfo(int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID} }

var routedFeed = FeedInfo{Entry: routedInfo}

// twinTorrent is a special whose own title places nothing and whose twin
// is the series' S00E04, under twinInfo.
func twinTorrent() seadex.Torrent {
	return seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/2133634", ReleaseGroup: "G",
		Files: []seadex.File{{Length: 7, Name: "Lelouch of the Resurrection (1080p) [G].mkv"}},
	}
}

func twinInfo(int) EntryInfo {
	return EntryInfo{Title: "Some OVA", TvdbID: 79525, TwinEpisodes: []int{4}, TwinEntryEpisodes: 1, SeriesTitle: "Code Geass", SeasonKnown: true}
}

// twinFilmInfo is twinInfo for a film.
func twinFilmInfo(id int) EntryInfo {
	info := twinInfo(id)
	info.Kind = KindMovie
	return info
}

// rebuildWith runs one pass of w over entries under info at now, with the
// read budget reads.
func rebuildWith(t *testing.T, w *FeedWriter, reads readBudget, now time.Time, entries []seadex.Entry, info EntryInfoFunc, kind Pass) {
	t.Helper()
	w.reads, w.now = reads, func() time.Time { return now }
	if err := w.Rebuild(t.Context(), entries, FeedInfo{Entry: info}, kind); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
}

// served is what the feed at path serves class on its Nyaa feed.
func served(t *testing.T, path string, class requester) []item {
	t.Helper()
	return warmedIndexer(&Config{SnapshotPath: path, NyaaTorznabURL: "http://prowlarr/1/api"}, nil, nil).feedFor(upstreamNyaa, class)
}

// titlesOf is the titles of items, in order.
func titlesOf(items []item) []string {
	out := make([]string, 0, len(items))
	for i := range items {
		out = append(out, items[i].Title)
	}
	return out
}

// roundTrip is an http.RoundTripper made of a function.
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// decodedSnapshot is the snapshot at path as the decode both the writer and
// the reader run reads it (decodeSnapshot).
func decodedSnapshot(t *testing.T, path string) snapshot {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	snap, _, reason, err := decodeSnapshot(raw)
	if err != nil {
		t.Fatalf("decodeSnapshot: %v (%s)", err, reason)
	}
	return snap
}

// editFeedItems rewrites every journal item of the snapshot at path with
// edit, as a hand edit would.
func editFeedItems(t *testing.T, path string, edit func(item map[string]any)) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	var snap map[string]any
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	for _, feed := range []string{"nyaa_feed", "ab_feed"} {
		items, _ := snap[feed].([]any)
		for _, it := range items {
			edit(it.(map[string]any))
		}
	}
	out, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("encode snapshot: %v", err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
}

// harvested writes raw into the feed at path as key's harvested title.
func harvested(t *testing.T, path, key, raw string) {
	t.Helper()
	snap := readSnapshotFile(t, path)
	snap.Titles = map[string]string{key: raw}
	writeSnapshotFile(t, path, &snap)
}

// evOf is a pass's evidence over entries, with no tag filter.
func evOf(entries []seadex.Entry) *passEvidence { return newEvidence(entries, tagfilter.New(nil)) }
