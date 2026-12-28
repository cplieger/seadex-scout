package indexer

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// credential is the secret the upstream items below carry.
const credential = "sentinel-credential-5e1f"

// identityFeed is a Prowlarr answer holding one result for the twin
// fixture's film (Nyaa torrent 1234567), with guid, comments and the
// infohash attr as given and Prowlarr's proxy download link holding its key.
func identityFeed(guid, comments, infoHash string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><title>Nyaa.si</title><item>
<title>[Group] Some Anime S01 [1080p]</title>`)
	if guid != "" {
		b.WriteString("<guid>" + esc(guid) + "</guid>")
	}
	if comments != "" {
		b.WriteString("<comments>" + esc(comments) + "</comments>")
	}
	b.WriteString(`<size>100</size>
<enclosure url="http://prowlarr:9696/1/download?apikey=` + credential + `&amp;link=abc" length="100" type="application/x-bittorrent"/>
<torznab:attr name="category" value="5070"/><torznab:attr name="seeders" value="42"/>`)
	if infoHash != "" {
		b.WriteString(`<torznab:attr name="infohash" value="` + infoHash + `"/>`)
	}
	b.WriteString("</item></channel></rss>")
	return b.String()
}

// TestSearchServesTheAcceptedIdentity: whatever GUID and comments link
// Prowlarr gives a curated result, the feed serves it and its Sonarr twin
// under the identity curation accepted, the tracker page or the info hash,
// and never under a URL Prowlarr wrote, which can carry a credential an arr
// records in its history.
func TestSearchServesTheAcceptedIdentity(t *testing.T) {
	const page = "https://nyaa.si/view/1234567"
	tests := map[string]struct {
		guid, comments, infoHash string
		wantGUID, wantComments   string
	}{
		"a credential on the tracker's host": {
			guid:     page + "?passkey=" + credential + "#" + credential,
			comments: page + "/" + credential, wantGUID: page, wantComments: page,
		},
		"no GUID and no hash": {comments: page, wantGUID: page, wantComments: page},
		"a GUID the display gate refuses": {
			guid: "https://tracker.example/download?passkey=" + credential, comments: page,
			wantGUID: page, wantComments: page,
		},
		"a magnet GUID and the hash alone": {
			guid:     "magnet:?xt=urn:btih:" + twinFilmHash + "&tr=https://tracker.example/" + credential + "/announce",
			infoHash: strings.ToUpper(twinFilmHash), wantGUID: twinFilmHash,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ix := twinFixtureIndexer(t, twinFixtureEntries(), identityFeed(tc.guid, tc.comments, tc.infoHash), Config{Upstreams: on(UpstreamConfig{NyaaTorznabURL: "set"})})
			got, body := serveTitles(t, ix, "/nyaa?t=search&q=Lelouch&apikey=k")
			if len(got) != 2 {
				t.Fatalf("served %q, want the result and its Sonarr twin:\n%s", got, body)
			}
			items, err := parseTorznab([]byte(body))
			if err != nil {
				t.Fatalf("parseTorznab: %v", err)
			}
			for i := range items {
				it := &items[i]
				want := tc.wantGUID
				if it.Title == twinFilmTitle {
					want = twinGUID(tc.wantGUID)
				}
				if it.GUID != want || it.InfoURL != tc.wantComments {
					t.Errorf("%q is served under guid %q and comments %q, want %q and %q", it.Title, it.GUID, it.InfoURL, want, tc.wantComments)
				}
				if !strings.Contains(it.DownloadURL, "apikey="+credential) {
					t.Errorf("%q has the download link %q, want Prowlarr's own", it.Title, it.DownloadURL)
				}
			}
			if n, links := strings.Count(body, credential), len(items); n != links {
				t.Errorf("the answer holds the credential %d times, want only in the %d download links:\n%s", n, links, body)
			}
		})
	}
}

// aliasGUID is the GUID the AnimeBytes alias spec gives page and alias: the
// page, "?nh=" and the first 8 bytes in hex of SHA-256("nh:" + the alias in
// lower case).
func aliasGUID(page, alias string) string {
	sum := sha256.Sum256([]byte("nh:" + strings.ToLower(alias)))
	return page + "?nh=" + hex.EncodeToString(sum[:8])
}

// TestSearchIdentityKeepsTheABAlias: an AnimeBytes result keeps a digest of
// the one alias Prowlarr writes on its GUID, so the items one torrent is
// listed under stay apart and the same alias in either case is one item,
// and drops every other part of the GUID and comments link. A hex
// credential in the alias place never reaches the served GUID.
func TestSearchIdentityKeepsTheABAlias(t *testing.T) {
	const page = "https://animebytes.tv/torrent/1167293/group"
	const hexKey = "0123456789abcdef0123456789abcdef"
	set := &curation{byKey: bestVotes(map[string]bool{"ab:1167293": true})}
	raw := []item{
		{Title: "english", GUID: page + "?nh=709E38EC&passkey=" + credential, InfoURL: "https://animebytes.tv/torrent/1167293/download/" + credential},
		{Title: "english, lower case", GUID: page + "?nh=709e38ec", InfoURL: page},
		{Title: "romaji", GUID: page + "?nh=a0b1#" + credential, InfoURL: page},
		{Title: "a hex key", GUID: page + "?nh=" + hexKey, InfoURL: page},
		{Title: "two aliases", GUID: page + "?nh=a&nh=b", InfoURL: page},
		{Title: "not hex", GUID: page + "?nh=" + credential, InfoURL: page},
		{Title: "another torrent", GUID: "https://animebytes.tv/torrent/42/group?nh=ab", InfoURL: page},
	}
	out, _ := markItems(raw, set, upstreamAB, requesterMovies)
	want := map[string]string{
		"english": aliasGUID(page, "709E38EC"), "romaji": aliasGUID(page, "a0b1"), "a hex key": aliasGUID(page, hexKey), "two aliases": page,
	}
	if len(out) != len(want) {
		t.Fatalf("served %d items, want %d (one alias in two cases is one item; the alias-less ones share the page; the cross-torrent pair is refused)", len(out), len(want))
	}
	for i := range out {
		if g := want[out[i].Title]; out[i].GUID != g || out[i].InfoURL != page {
			t.Errorf("%q is served under guid %q and comments %q, want %q and %q", out[i].Title, out[i].GUID, out[i].InfoURL, g, page)
		}
		if strings.Contains(out[i].GUID, hexKey) || strings.Contains(out[i].GUID, credential) {
			t.Errorf("%q is served under guid %q, which holds an upstream value", out[i].Title, out[i].GUID)
		}
	}
}

// TestReleasePageKeysBack: the page built for a key reads back as that key.
func TestReleasePageKeysBack(t *testing.T) {
	for key, want := range map[string]string{
		"nyaa:2161316": "https://nyaa.si/view/2161316",
		"ab:1167293":   "https://animebytes.tv/torrent/1167293/group",
	} {
		if got := releasePage(key); got != want || trackerKeyFromURL(got) != key {
			t.Errorf("releasePage(%q) = %q (keys back to %q), want %q", key, got, trackerKeyFromURL(got), want)
		}
	}
}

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
		s0Upstream(s0Item("Show S01E03 1080p [G]", page, "")), Config{Upstreams: on(UpstreamConfig{NyaaTorznabURL: "set"})})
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
		s0Upstream(s0Item("Show S01E03 1080p [G]", "https://example.invalid/item/1", s0HashC)), Config{Upstreams: on(UpstreamConfig{NyaaTorznabURL: "set"})})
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
