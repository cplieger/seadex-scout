package indexer

import (
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// showTorrent is a single-episode release and showInfo the entry that places
// it as Show S01E01.
func showTorrent() seadex.Torrent {
	return seadex.Torrent{
		Tracker: "Nyaa", URL: "https://nyaa.si/view/11", ReleaseGroup: "G",
		Files: []seadex.File{{Length: 1 << 30, Name: "Show - S01E01 (1080p) [G].mkv"}},
	}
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

// rebuildWith runs one full pass of w over entries under info at now.
func rebuildWith(t *testing.T, w *FeedWriter, now time.Time, entries []seadex.Entry, info EntryInfoFunc) {
	t.Helper()
	w.now = func() time.Time { return now }
	if err := w.rebuild(t.Context(), entries, FeedInfo{Entry: info}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
}

// served is what the feed at path serves class on its Nyaa feed.
func served(t *testing.T, path string, class requester) []item {
	t.Helper()
	ix := warmedIndexer(&Config{Keys: envKey("k"), Feed: storeAt(t, path).feed, Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}, nil, nil)
	return ix.feedFor(upstreamNyaa, class, ix.wire.ups.Live())
}

// render is renderJournalItem under the passkey w runs with.
func (w *FeedWriter) render(key string, ev *curationEvidence, infoFor EntryInfoFunc, stored *journalItem) (journalItem, renderOutcome) {
	return renderJournalItem(key, ev, infoFor, stored, w.liveConfig().ABPasskey != "")
}

// ownershipOf is ownership over entries with no tag filter.
func ownershipOf(entries []seadex.Entry, infoFor EntryInfoFunc) map[string][]ownedRelease {
	return newNamer(evOf(entries), infoFor, true, nil).ownership()
}

// markItems is markAndDedupe over one query's answer, as items.
func markItems(raw []item, set *curation, scope string, class requester) (out []item, conflicts int) {
	results, _, conflicts := markAndDedupe(raw, len(raw), set, scope, class)
	for i := range results {
		out = append(out, results[i].item)
	}
	return out, conflicts
}

// titlesOf is the titles of items, in order.
func titlesOf(items []item) []string {
	out := make([]string, 0, len(items))
	for i := range items {
		out = append(out, items[i].Title)
	}
	return out
}

// evOf is a pass's evidence over entries, with no tag filter.
func evOf(entries []seadex.Entry) *curationEvidence { return newEvidence(entries, tagfilter.New(nil)) }

// stated reports whether name states an episode.
func stated(name string) bool {
	n := payload.ReadName(name, false)
	return n.Stated()
}

func censusOf(files []seadex.File) *payload.Episodes {
	e := payload.EpisodesOf(files)
	return &e
}

// unmarkedName is name without its seasons and episodes, those included that show only once
// another is gone ("S0S0E0").
func unmarkedName(name string) string {
	for {
		n := payload.ReadName(name, false)
		if len(n.Marks) == 0 {
			return name
		}
		name = multiSpace.ReplaceAllString(unmarked(name, n.Marks, 0), " ") // two spaces hide the next
	}
}
