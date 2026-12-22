package indexer

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

const (
	s0HashA = "1111111111111111111111111111111111111111"
	s0HashB = "2222222222222222222222222222222222222222"
	s0HashC = "3333333333333333333333333333333333333333"
	s0HashD = "4444444444444444444444444444444444444444"
	s0HashE = "5555555555555555555555555555555555555555"
)

// s0Item is one Prowlarr result for a tracker page, with its info hash
// when hash is set.
func s0Item(title, page, hash string) string {
	attrs := `<torznab:attr name="category" value="5070"/><torznab:attr name="seeders" value="5"/>`
	if hash != "" {
		attrs += `<torznab:attr name="infohash" value="` + hash + `"/>`
	}
	return `<item><title>` + title + `</title><guid>` + page + `</guid><comments>` + page + `</comments><size>100</size>` +
		`<link>http://prowlarr:9696/1/download?link=abc</link>` +
		`<enclosure url="http://prowlarr:9696/1/download?link=abc" length="100" type="application/x-bittorrent"/>` + attrs + `</item>`
}

// s0Upstream answers every query with items, its download links on the
// request's own host.
func s0Upstream(items ...string) http.HandlerFunc {
	body := `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><title>Nyaa.si</title>` +
		strings.Join(items, "") + `</channel></rss>`
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = io.WriteString(w, strings.ReplaceAll(body, "http://prowlarr:9696", "http://"+r.Host))
	}
}

// s0Torrent is a Nyaa listing of files at page with hash and group.
func s0Torrent(page, hash, group string, files ...string) seadex.Torrent {
	t := filesTorrent(files...)
	t.Tracker, t.URL, t.InfoHash, t.ReleaseGroup = "Nyaa", page, hash, group
	return t
}

// s0Infos answers AniList id i with infos[i-1].
func s0Infos(infos ...EntryInfo) EntryInfoFunc {
	return func(alID int) EntryInfo { return infos[alID-1] }
}

// s0Entries is one entry per torrent, AniList ids 1, 2, ...
func s0Entries(torrents ...seadex.Torrent) []seadex.Entry {
	out := make([]seadex.Entry, len(torrents))
	for i := range torrents {
		out[i] = seadex.Entry{AniListID: i + 1, Torrents: []seadex.Torrent{torrents[i]}}
	}
	return out
}

// s0Series is a series entry on season 1 of the TVDB series tvdb.
func s0Series(tvdb int) EntryInfo {
	return EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: tvdb, Season: 1, SeasonKnown: true}
}

// TestAHashlessResultReachesItsReleasesHashHolder: a key and a hash one
// listing carries are one release, so a result that carries only the key
// folds the holder another listing names by the hash alone: their TVDB ids
// contest, and the result carries none.
func TestAHashlessResultReachesItsReleasesHashHolder(t *testing.T) {
	const page = "https://nyaa.si/view/200"
	key := s0Torrent(page, s0HashB, "G", "Show - S01E03 (1080p) [G].mkv")
	hashOnly := seadex.Torrent{Tracker: "Other", InfoHash: s0HashB, ReleaseGroup: "G", Files: key.Files}
	ix := twinIndexer(t, s0Entries(key, hashOnly), s0Infos(s0Series(routedTvdbID), s0Series(9999)),
		s0Upstream(s0Item("Show S01E03 1080p [G]", page, "")), Config{NyaaTorznabURL: "set"})
	got := serveWire(t, ix, "/nyaa?t=tvsearch&q=Show&season=1&cat=5070&apikey=k")
	if len(got) != 1 || got[0].tvdb != 0 {
		t.Errorf("serve = %+v, want one item with no tvdbid (%d and 9999 contest it)", got, routedTvdbID)
	}
}

// TestAHashOnlyResultReachesItsReleasesKeyHolder: the converse; a result
// that carries only the hash folds the holder another listing names by the
// key alone.
func TestAHashOnlyResultReachesItsReleasesKeyHolder(t *testing.T) {
	const page = "https://nyaa.si/view/300"
	withHash := s0Torrent(page, s0HashC, "G", "Show - S01E03 (1080p) [G].mkv")
	keyOnly := withHash
	keyOnly.InfoHash = ""
	ix := twinIndexer(t, s0Entries(withHash, keyOnly), s0Infos(s0Series(routedTvdbID), s0Series(9999)),
		s0Upstream(s0Item("Show S01E03 1080p [G]", "https://example.invalid/item/1", s0HashC)), Config{NyaaTorznabURL: "set"})
	got := serveWire(t, ix, "/nyaa?t=tvsearch&q=Show&season=1&cat=5070&apikey=k")
	if len(got) != 1 || got[0].tvdb != 0 {
		t.Errorf("serve = %+v, want one item with no tvdbid (%d and 9999 contest it)", got, routedTvdbID)
	}
}

// TestIdentitiesJoinWhatAListingCarries: a key and a hash are one identity
// once any listing carries both, transitively, whatever order the listings
// come in; a signal no listing joins stays its own, and a listing with
// neither has none.
func TestIdentitiesJoinWhatAListingCarries(t *testing.T) {
	listings := [][2]string{{"nyaa:1", s0HashA}, {"nyaa:2", s0HashA}, {"nyaa:2", s0HashB}, {"nyaa:3", ""}, {"", s0HashC}}
	for _, order := range [][]int{{0, 1, 2, 3, 4}, {4, 3, 2, 1, 0}, {2, 0, 4, 1, 3}} {
		ids := newIdentities()
		for _, i := range order {
			ids.add(listings[i][0], listings[i][1])
		}
		one := ids.of("nyaa:1", "")
		for _, s := range [][2]string{{"nyaa:2", ""}, {"", s0HashA}, {"", s0HashB}} {
			if got := ids.of(s[0], s[1]); got != one {
				t.Errorf("order %v: identity of %q = %q, want nyaa:1's %q", order, s, got, one)
			}
		}
		if three, c := ids.of("nyaa:3", ""), ids.of("", s0HashC); three == one || c == one || three == c {
			t.Errorf("order %v: nyaa:3 (%q) and hash C (%q) joined to %q or each other, want each its own", order, three, c, one)
		}
		if got := ids.of("", ""); got != "" {
			t.Errorf("order %v: a listing with neither signal is %q, want none", order, got)
		}
	}
}
