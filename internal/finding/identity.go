// Package finding owns what "the same finding" means: a finding's identity,
// the release_key a dismissal and the unverifiable finding share, and the
// "Most actionable" rank. Every reader that compares findings goes through it,
// so they agree.
package finding

import (
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/seadex-scout/internal/compare"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// Identity keys a finding by AniList ID, arr, status, recommended-group set,
// current group, release identity, and the full obtainable-source link set, so
// a same-group quality swap, a changed library state or any change to the
// recommended sources is a different finding, while an unchanged finding keeps
// its identity. The arr keeps apart a film's Radarr copy and its Sonarr special.
func Identity(f *compare.Finding) string {
	groups := slices.Clone(f.RecommendedGroups)
	slices.Sort(groups)
	parts := []string{
		strconv.Itoa(f.AniListID),
		f.Arr,
		string(f.Status),
		keyenc.Join(groups...),
		currentGroupKey(f),
		ReleaseIdentity(f.InfoHash, f.ReleaseURL),
	}
	if linkSet := obtainableLinkKey(f.Links); linkSet != "" {
		parts = append(parts, "links", linkSet)
	}
	return keyenc.Join(parts...)
}

func currentGroupKey(f *compare.Finding) string {
	if f.CurrentGroups != nil {
		// Sorted like Identity's recommended set: a set's key must not depend on
		// producer order.
		groups := slices.Clone(f.CurrentGroups)
		slices.Sort(groups)
		return keyenc.Join(groups...)
	}
	return keyenc.Join(f.CurrentGroup)
}

// Headline is the release identity of f's headline release, in the form
// every copy's releases record it, or "" when f names no release.
func Headline(f *compare.Finding) string {
	if f.InfoHash == "" && f.TorrentURL == "" {
		return ""
	}
	return ReleaseIdentity(f.InfoHash, f.TorrentURL)
}

// ReleaseIdentity returns a torrent's stable identity: a validated 40-hex info
// hash, else the trimmed release page URL. The two sources are domain-tagged
// as keyenc components, so a page URL spelling a hash never aliases the hash.
func ReleaseIdentity(infoHash, releaseURL string) string {
	if h := seadex.ValidInfoHash(infoHash); h != "" {
		return keyenc.Join("hash", h)
	}
	return keyenc.Join("url", strings.TrimSpace(releaseURL))
}

// obtainableLinkKey returns a finding's obtainable-source URL set (trimmed,
// distinct, sorted) as one key component, or "" when it carries no links.
func obtainableLinkKey(links []string) string {
	seen := make(map[string]struct{}, len(links))
	var urls []string
	for i := range links {
		u := strings.TrimSpace(links[i])
		if u == "" {
			continue
		}
		if _, dup := seen[u]; dup {
			continue
		}
		seen[u] = struct{}{}
		urls = append(urls, u)
	}
	if len(urls) == 0 {
		return ""
	}
	slices.Sort(urls)
	return keyenc.Join(urls...)
}
