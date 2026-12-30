package indexer

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzSeriesQueryKey_keyOfAnyText: the key of a series title and of a search's text
// is valid UTF-8 whatever the text holds, with no separator at an edge.
func FuzzSeriesQueryKey_keyOfAnyText(f *testing.F) {
	for _, s := range []string{
		"The K-On! & Friends", "the ", "THE\u00a0Show", "Pokémon", "I\u0307stanbul", "進撃の巨人", "a\u0301\u0301", "''..``", "+ +", "\xff\xfe the", "\U0001f600",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, title string) {
		key := seriesQueryKey(title)
		if !utf8.ValidString(key) {
			t.Errorf("seriesQueryKey(%q) = %q, want valid UTF-8", title, key)
		}
		if strings.Trim(key, "+ ") != key {
			t.Errorf("seriesQueryKey(%q) = %q, want no separator at an edge", title, key)
		}
	})
}
