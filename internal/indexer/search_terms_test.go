package indexer

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

const (
	searchPackHash  = "0123456789abcdef0123456789abcdef01234567"
	searchPackURL   = "https://nyaa.si/view/1100100"
	searchPackTitle = "[hchcsen] Michiko and Hatchin [BDRip 1080p x264 Hi10P 2xFLAC] (Dual Audio) (Michiko to Hatchin)"
)

// searchPackTorrent is a one-season pack whose tracker title carries no
// season or episode token, the shape of issue 1036.
func searchPackTorrent() seadex.Torrent {
	files := make([]seadex.File, 0, 22)
	for ep := 1; ep <= 22; ep++ {
		files = append(files, seadex.File{Length: 100, Name: fmt.Sprintf("[hchcsen] Michiko and Hatchin - %02d [BDRip 1080p x264 Hi10P 2xFLAC].mkv", ep)})
	}
	return seadex.Torrent{
		Tracker: "Nyaa", URL: searchPackURL, InfoHash: searchPackHash, IsBest: true,
		ReleaseGroup: "hchcsen", DualAudio: true, Files: files,
	}
}

func searchPackInfo(int) EntryInfo {
	return EntryInfo{
		Title: "Michiko and Hatchin", TvdbID: 83475, Kind: KindSeries, Season: 1, SeasonKnown: true,
		Seasons: []SeasonRange{{Season: 1, First: 1, Last: 22}},
	}
}

func searchPackEntries(alIDs ...int) []seadex.Entry {
	out := make([]seadex.Entry, 0, len(alIDs))
	for _, id := range alIDs {
		out = append(out, seadex.Entry{AniListID: id, Torrents: []seadex.Torrent{searchPackTorrent()}})
	}
	return out
}

// searchPackUpstream answers every query with one result: the pack under
// title, carrying its hash and page URL, and records each query it got.
func searchPackUpstream(title string, calls *atomic.Int64, queries chan<- url.Values) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if queries != nil {
			select {
			case queries <- r.URL.Query():
			default:
			}
		}
		writeSearchPack(w, r, title, searchPackURL)
	}
}

// writeSearchPack answers one query with one result: the pack under title and
// guid, carrying its hash and page URL.
func writeSearchPack(w http.ResponseWriter, r *http.Request, title, guid string) {
	writePackPage(w, packResult{title, guid, "http://" + r.Host + "/download/1100100.torrent"})
}

// packResult is one result listing the pack: its tracker title, its guid and
// its download URL.
type packResult struct{ title, guid, download string }

// writePackPage answers one query with a page of results, each the pack with
// its hash and page URL.
func writePackPage(w http.ResponseWriter, results ...packResult) {
	w.Header().Set("Content-Type", "application/rss+xml")
	var b strings.Builder
	for _, r := range results {
		fmt.Fprintf(&b, `<item><title>%s</title><guid>%s</guid><comments>%s</comments><size>2200</size><link>%s</link>
<enclosure url="%s" length="2200" type="application/x-bittorrent"/>
<torznab:attr name="category" value="5070"/><torznab:attr name="infohash" value="%s"/><torznab:attr name="seeders" value="3"/></item>
`, r.title, r.guid, searchPackURL, r.download, r.download, searchPackHash)
	}
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><title>nyaa</title>
%s</channel></rss>`, b.String())
}

// TestSearchTermsWithoutQueryTextAreNotTheFeed: a request with a non-blank
// search term (an id, a season, an episode, a year or a genre) is a search,
// even with no query text, a special asked by id and episode included; with
// no query text it queries no tracker, and this curation answers none of
// them. A request whose search terms are all absent or blank is the RSS
// check and gets the journaled release, also without a tracker query.
func TestSearchTermsWithoutQueryTextAreNotTheFeed(t *testing.T) {
	var calls atomic.Int64
	ix := twinIndexer(t, searchPackEntries(3080), searchPackInfo, searchPackUpstream(searchPackTitle, &calls, nil), Config{NyaaTorznabURL: "set"})
	for _, target := range []string{
		"/nyaa?t=tvsearch&tvdbid=83475&season=1&apikey=k",
		"/nyaa?t=tvsearch&tvdbid=83475&season=00&ep=4&apikey=k",
		"/nyaa?t=tvsearch&tvdbid=&tvdbid=83475&apikey=k",
		"/nyaa?t=movie&year=2008&cat=2000&apikey=k",
		// Each term of the Torznab and Newznab search params on its own.
		"/nyaa?t=tvsearch&season=1&apikey=k",
		"/nyaa?t=search&ep=5&apikey=k",
		"/nyaa?t=tvsearch&tvdbid=83475&apikey=k",
		"/nyaa?t=tvsearch&tvmazeid=1&apikey=k",
		"/nyaa?t=tvsearch&rid=1&apikey=k",
		"/nyaa?t=movie&imdbid=tt0000001&apikey=k",
		"/nyaa?t=movie&tmdbid=1&apikey=k",
		"/nyaa?t=movie&traktid=1&apikey=k",
		"/nyaa?t=movie&doubanid=1&apikey=k",
		"/nyaa?t=movie&year=2008&apikey=k",
		"/nyaa?t=search&genre=Anime&apikey=k",
	} {
		if got, _ := serveTitles(t, ix, target); len(got) != 0 {
			t.Errorf("serve(%s) = %q, want no items", target, got)
		}
	}
	for _, query := range []string{
		"t=tvsearch&cat=5070",
		"t=tvsearch&cat=5070&q=&season=+&ep=%09&tvdbid=&tvmazeid=+&rid=&imdbid=&tmdbid=+&traktid=&doubanid=&year=%20&genre=",
	} {
		body, code := serveRaw(ix, "/nyaa", query)
		items, err := parseTorznab([]byte(body))
		if code != http.StatusOK || err != nil || len(items) != 1 || items[0].GUID != searchPackURL {
			t.Errorf("RSS check %s = %d, %d items (%v), want the journaled release %s:\n%s", query, code, len(items), err, searchPackURL, body)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("tracker queried %d times, want 0", n)
	}
}

// TestABPasskeyErrorCoversOnlyTheFeed: on an AnimeBytes scope with no
// passkey, the RSS check answers the passkey error, while an id search with
// no query text is a search and answers an empty feed without a tracker
// query.
func TestABPasskeyErrorCoversOnlyTheFeed(t *testing.T) {
	var calls atomic.Int64
	ix := twinIndexer(t, searchPackEntries(3080), searchPackInfo, searchPackUpstream(searchPackTitle, &calls, nil), Config{ABTorznabURL: "set"})
	body, code := serveRaw(ix, "/ab", "t=tvsearch&cat=5070")
	if code != http.StatusOK || !strings.Contains(body, "<error") || !strings.Contains(body, "passkey") {
		t.Errorf("/ab RSS check without a passkey = %d %s, want the Torznab passkey error", code, body)
	}
	body, code = serveRaw(ix, "/ab", "t=tvsearch&tvdbid=83475")
	var feed struct {
		XMLName xml.Name `xml:"rss"`
		Channel *struct {
			Items []struct{} `xml:"item"`
		} `xml:"channel"`
	}
	err := xml.Unmarshal([]byte(body), &feed)
	if code != http.StatusOK || err != nil || feed.Channel == nil || len(feed.Channel.Items) != 0 {
		t.Errorf("/ab id search without a passkey = %d (%v) %s, want an RSS channel with no items", code, err, body)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("tracker queried %d times, want 0", n)
	}
}
