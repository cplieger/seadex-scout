package indexer

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strings"
)

// abAliasParam is the query parameter Prowlarr's AnimeBytes definition adds to
// a result's GUID: "?nh=" and the MD5 of the title or file name the result
// lists, so one torrent listed under several titles gives distinct items
// (https://github.com/Prowlarr/Prowlarr/blob/26a605e41f6156b959bc8f3ae5db4bec252106c5/src/NzbDrone.Core/Indexers/Definitions/AnimeBytes.cs#L600-L644).
const abAliasParam = "nh"

// maxAliasDigits is the width of an MD5 in hex, the longest alias Prowlarr
// writes (HashUtil.CalculateMd5 is Convert.ToHexString of the digest).
const maxAliasDigits = 32

// aliasDigestBytes is how much of an alias's SHA-256 the served GUID keeps:
// enough to keep the few titles of one torrent apart.
const aliasDigestBytes = 8

// searchIdentity is the GUID and comments link a curated search result is
// served under, built from the identity curation accepted (key, hash) and
// never copied from the upstream: a URL on the tracker's own host can carry a
// credential in its path, query or fragment, and a download URL carries
// Prowlarr's key, while an arr records the GUID in its history and the arr
// watch stores it. With a tracker key, both are the tracker's page for the
// torrent (releasePage), and an AnimeBytes GUID keeps a digest of the
// Prowlarr alias of upstreamGUID (searchAlias), so the items one torrent is
// listed under stay apart. With no key, the GUID is the info hash the set
// vouched for and there is no comments link.
func searchIdentity(key, hash, upstreamGUID string) (guid, page string) {
	if key == "" {
		return hash, ""
	}
	page = releasePage(key)
	return page + searchAlias(key, upstreamGUID), page
}

// releasePage is the tracker's torrent page for a scoped tracker key, on the
// canonical table's site base: the AnimeBytes permalink /torrent/{id}/group,
// the route Prowlarr's AnimeBytes definition writes, and Nyaa's /view/{id} (a
// key's scope is one of the two, trackerScope). trackerKeyFromURL reads the
// same key back from it.
func releasePage(key string) string {
	scope, id, _ := strings.Cut(key, ":")
	tr, _ := scopeTracker(scope)
	if scope == upstreamAB {
		return tr.BaseURL + "/torrent/" + id + "/group"
	}
	return tr.BaseURL + "/view/" + id
}

// searchAlias is "?nh=" and a digest of the alias of an AnimeBytes result's
// GUID, when that GUID names the torrent key does and carries exactly one
// alias of hex digits, at most maxAliasDigits; "" otherwise. The digest of
// the alias in lower case keeps the items one torrent is listed under apart,
// the same alias in either case one item, and the raw alias out of the served
// GUID.
func searchAlias(key, upstreamGUID string) string {
	if scopeOfKey(key) != upstreamAB || trackerKeyFromURL(upstreamGUID) != key {
		return ""
	}
	f, _ := httpDisplayForm(upstreamGUID)
	u, err := url.Parse(f.Trimmed)
	if err != nil {
		return ""
	}
	values, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return ""
	}
	aliases := values[abAliasParam]
	if len(aliases) != 1 || !isAlias(aliases[0]) {
		return ""
	}
	sum := sha256.Sum256([]byte(abAliasParam + ":" + strings.ToLower(aliases[0])))
	return "?" + abAliasParam + "=" + hex.EncodeToString(sum[:aliasDigestBytes])
}

// isAlias reports whether s is 1 to maxAliasDigits ASCII hex digits.
func isAlias(s string) bool {
	if s == "" || len(s) > maxAliasDigits {
		return false
	}
	for i := range len(s) {
		switch c := s[i]; {
		case c >= '0' && c <= '9', c >= 'A' && c <= 'F', c >= 'a' && c <= 'f':
		default:
			return false
		}
	}
	return true
}
