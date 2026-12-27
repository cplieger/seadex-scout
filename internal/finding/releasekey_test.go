package finding

import (
	"strings"
	"testing"
)

// The goldens are SHA-256 over the keyenc join of the sorted, distinct
// identities, cut to 16 bytes,
// computed outside this package. A change to any of them changes every stored
// dismissal's key.
func TestReleaseKeyGoldens(t *testing.T) {
	h1, h2 := strings.Repeat("a", 40), strings.Repeat("b", 40)
	hash1, hash2 := ReleaseIdentity(h1, ""), ReleaseIdentity(h2, "")
	page := ReleaseIdentity("", "https://nyaa.si/view/7")
	for _, tc := range []struct {
		name string
		want string
		ids  []string
	}{
		{name: "the empty set", ids: nil, want: "e3b0c44298fc1c149afbf4c8996fb924"},
		{name: "the empty set as an empty slice", ids: []string{}, want: "e3b0c44298fc1c149afbf4c8996fb924"},
		{name: "one info hash", ids: []string{hash1}, want: "a5115f438edbe027c13e4e53b5a59c3f"},
		{name: "two info hashes in either order", ids: []string{hash2, hash1}, want: "fa32d5d95c99c1bf0c90f07a075ffea2"},
		{name: "a duplicate counts once", ids: []string{hash1, hash2, hash1}, want: "fa32d5d95c99c1bf0c90f07a075ffea2"},
		{name: "one release page", ids: []string{page}, want: "c70b0f6d5b0c56c13179b9d2dfd9416a"},
		{name: "a hash and a release page", ids: []string{page, hash1}, want: "06cd9503b99b987cb91f8f525347ee45"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ReleaseKey(tc.ids); got != tc.want {
				t.Errorf("ReleaseKey(%q) = %q, want %q", tc.ids, got, tc.want)
			}
		})
	}
}

func TestReleaseKeyLeavesItsInputUnsorted(t *testing.T) {
	ids := []string{ReleaseIdentity(strings.Repeat("b", 40), ""), ReleaseIdentity(strings.Repeat("a", 40), "")}
	first := ids[0]
	ReleaseKey(ids)
	if ids[0] != first {
		t.Errorf("ReleaseKey reordered its argument: ids[0] = %q, want %q", ids[0], first)
	}
}

func TestReleaseIdentity(t *testing.T) {
	h := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name, hash, url, want string
	}{
		{name: "a valid hash", hash: h, url: "https://nyaa.si/view/7", want: `hash:` + h},
		{name: "a hash in upper case with spaces", hash: " " + strings.ToUpper(h) + " ", want: `hash:` + h},
		{name: "an invalid hash falls back to the page", hash: "hash1", url: " https://nyaa.si/view/7 ", want: `url:https\://nyaa.si/view/7`},
		{name: "a page spelling a hash stays a page", url: h, want: `url:` + h},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ReleaseIdentity(tc.hash, tc.url); got != tc.want {
				t.Errorf("ReleaseIdentity(%q, %q) = %q, want %q", tc.hash, tc.url, got, tc.want)
			}
		})
	}
}
