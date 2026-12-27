package tagfilter

import (
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// censusVocabulary mixes the measured tags, a prefix pair, a non-ASCII tag and
// one tag a byte over MaxTagLen.
var censusVocabulary = []string{
	"Deband Recommended", "Deband Required", "Broken", "VFR", "HDR", "Dolby Vision",
	"Café", strings.Repeat("o", MaxTagLen+1),
}

// spelling draws one upstream spelling of base: each letter's case flipped at
// random, with optional surrounding whitespace.
func spelling(t *rapid.T, base string) string {
	var b strings.Builder
	b.WriteString(rapid.SampledFrom([]string{"", " ", "\t", "  "}).Draw(t, "lead"))
	for _, r := range base {
		if rapid.Bool().Draw(t, "upper") {
			b.WriteString(strings.ToUpper(string(r)))
		} else {
			b.WriteString(strings.ToLower(string(r)))
		}
	}
	b.WriteString(rapid.SampledFrom([]string{"", " ", "\n"}).Draw(t, "trail"))
	return b.String()
}

func drawTorrent(t *rapid.T, label string) []string {
	n := rapid.IntRange(0, 5).Draw(t, label+" tags")
	tags := make([]string, n)
	for i := range tags {
		tags[i] = spelling(t, rapid.SampledFrom(censusVocabulary).Draw(t, "base"))
	}
	return tags
}

func drawCatalogue(t *rapid.T) [][]string {
	n := rapid.IntRange(0, 40).Draw(t, "torrents")
	out := make([][]string, n)
	for i := range out {
		out[i] = drawTorrent(t, "torrent")
	}
	return out
}

func countsByKey(rows []TagCount) map[string]int {
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.Key] = r.Torrents
	}
	return out
}

// TestCensusCountsTorrentsPerTagInAnyCase checks each row against a count by
// strings.EqualFold, a different case rule from Canonical's that agrees with it
// on this vocabulary.
func TestCensusCountsTorrentsPerTagInAnyCase(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		catalogue := drawCatalogue(t)
		got := countsByKey(Census(slices.Values(catalogue)))

		want := map[string]int{}
		for _, base := range censusVocabulary {
			n := 0
			for _, tags := range catalogue {
				if slices.ContainsFunc(tags, func(tag string) bool {
					return strings.EqualFold(strings.TrimSpace(tag), base)
				}) {
					n++
				}
			}
			if n > 0 && len(base) <= MaxTagLen {
				want[strings.ToLower(base)] = n
			}
		}
		if len(got) != len(want) {
			t.Fatalf("census keys = %v, want %v", got, want)
		}
		for key, n := range want {
			if got[key] != n {
				t.Errorf("census[%q] = %d, want %d torrents", key, got[key], n)
			}
		}
	})
}

func TestCensusRowsAreWellFormedAndOrdered(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		catalogue := drawCatalogue(t)
		rows := Census(slices.Values(catalogue))
		seen := map[string]bool{}
		for _, tags := range catalogue {
			for _, tag := range tags {
				seen[strings.TrimSpace(tag)] = true
			}
		}
		for i, r := range rows {
			if r.Key != Canonical(r.Label) {
				t.Errorf("row %d: Key %q is not Canonical(Label %q)", i, r.Key, r.Label)
			}
			if !seen[r.Label] {
				t.Errorf("row %d: Label %q is no trimmed upstream spelling", i, r.Label)
			}
			if r.Torrents < 1 {
				t.Errorf("row %d (%q): Torrents %d, want at least 1", i, r.Key, r.Torrents)
			}
			if i > 0 {
				prev := rows[i-1]
				if prev.Torrents < r.Torrents || (prev.Torrents == r.Torrents && prev.Key >= r.Key) {
					t.Errorf("rows %d and %d out of order: %v before %v", i-1, i, prev, r)
				}
			}
		}
	})
}

func TestCensusIgnoresTorrentOrder(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		catalogue := drawCatalogue(t)
		shuffled := rapid.Permutation(catalogue).Draw(t, "shuffled")
		a, b := Census(slices.Values(catalogue)), Census(slices.Values(shuffled))
		if !slices.Equal(a, b) {
			t.Errorf("census changed with torrent order:\n%v\n%v", a, b)
		}
	})
}

func TestCensusOneMoreTorrentAddsOneToEachOfItsTags(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		catalogue := drawCatalogue(t)
		extra := drawTorrent(t, "extra")
		before := countsByKey(Census(slices.Values(catalogue)))
		after := countsByKey(Census(slices.Values(append(slices.Clone(catalogue), extra))))

		carried := map[string]bool{}
		for _, tag := range extra {
			if trimmed := strings.TrimSpace(tag); trimmed != "" && len(trimmed) <= MaxTagLen {
				carried[Canonical(tag)] = true
			}
		}
		keys := map[string]bool{}
		for k := range before {
			keys[k] = true
		}
		for k := range after {
			keys[k] = true
		}
		for k := range keys {
			want := before[k]
			if carried[k] {
				want++
			}
			if after[k] != want {
				t.Errorf("census[%q] after adding %q = %d, want %d", k, extra, after[k], want)
			}
		}
	})
}
