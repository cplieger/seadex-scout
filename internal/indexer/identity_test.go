package indexer

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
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
	out, _ := markAndDedupe(raw, set, upstreamAB, requesterMovies)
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
