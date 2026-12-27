package tagfilter

import (
	"slices"
	"strings"
	"testing"
)

func TestCanonical(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"trimmed and lowercased", "  Deband Recommended\t", "deband recommended"},
		{"already canonical", "hdr", "hdr"},
		{"blank", "   ", ""},
		{"an unsafe rune reads as a space", "Deband\u202eRecommended", "deband recommended"},
		{"a line break reads as a space", "Deband\nRecommended", "deband recommended"},
		{"an unsafe rune at an edge is trimmed", "\u202eHDR\u200f", "hdr"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Canonical(tc.in); got != tc.want {
				t.Errorf("Canonical(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestCanonicalIsTheFilterKey(t *testing.T) {
	const upstream = " DOLBY Vision "
	f := New(map[string][]Surface{Canonical(upstream): {SurfaceFeed}})
	if !f.Excludes([]string{upstream}, SurfaceFeed) {
		t.Errorf("a filter keyed by Canonical(%q) does not exclude %q", upstream, upstream)
	}
}

// TestCensusKeyIsWireSafe pins the round trip of a tag carrying an unsafe
// rune: its census key is the string the wire answers, and a filter saved
// under that key excludes the release carrying the raw tag.
func TestCensusKeyIsWireSafe(t *testing.T) {
	const raw = "Deband\u202erecommended"
	census := Census(slices.Values([][]string{{raw}}))
	if len(census) != 1 || strings.ContainsRune(census[0].Key, '\u202e') {
		t.Fatalf("census = %+v, want one key without U+202E", census)
	}
	if f := New(map[string][]Surface{census[0].Key: {SurfaceFeed}}); !f.Excludes([]string{raw}, SurfaceFeed) {
		t.Errorf("a filter keyed by the census key %q does not exclude %q", census[0].Key, raw)
	}
}

func TestCensusOfTheMeasuredCatalogue(t *testing.T) {
	measured := []TagCount{
		{Key: "deband recommended", Label: "Deband Recommended", Torrents: 554},
		{Key: "broken", Label: "Broken", Torrents: 298},
		{Key: "deband required", Label: "Deband Required", Torrents: 155},
		{Key: "vfr", Label: "VFR", Torrents: 152},
		{Key: "yuv444p", Label: "YUV444P", Torrents: 69},
		{Key: "incomplete", Label: "Incomplete", Torrents: 58},
		{Key: "misplaced special", Label: "Misplaced Special", Torrents: 43},
		{Key: "hdr", Label: "HDR", Torrents: 24},
		{Key: "dolby vision", Label: "Dolby Vision", Torrents: 7},
	}
	const total = 9145
	catalogue := make([][]string, total)
	for i := range catalogue {
		for _, m := range measured {
			if i < m.Torrents {
				catalogue[i] = append(catalogue[i], m.Label)
			}
		}
	}

	got := Census(slices.Values(catalogue))
	if !slices.Equal(got, measured) {
		t.Errorf("Census of the measured catalogue =\n%v\nwant\n%v", got, measured)
	}
}

func TestCensus(t *testing.T) {
	long := strings.Repeat("x", MaxTagLen)
	tests := []struct {
		name string
		in   [][]string
		want []TagCount
	}{
		{
			name: "case variants are one row labelled by the most common spelling",
			in: [][]string{
				{"Deband Recommended"},
				{"Deband Recommended"},
				{"Deband Recommended"},
				{"deband recommended"},
				{"DEBAND RECOMMENDED "},
			},
			want: []TagCount{{Key: "deband recommended", Label: "Deband Recommended", Torrents: 5}},
		},
		{
			name: "a label tie goes to the lower byte order",
			in:   [][]string{{"vfr"}, {"VFR"}},
			want: []TagCount{{Key: "vfr", Label: "VFR", Torrents: 2}},
		},
		{
			name: "a torrent carrying a tag twice counts once",
			in:   [][]string{{"hdr", "HDR", " hdr"}, {"HDR"}},
			want: []TagCount{{Key: "hdr", Label: "HDR", Torrents: 2}},
		},
		{
			name: "the label is trimmed",
			in:   [][]string{{"  Broken  "}},
			want: []TagCount{{Key: "broken", Label: "Broken", Torrents: 1}},
		},
		{
			name: "most used first, then by key",
			in:   [][]string{{"b", "a"}, {"c"}, {"c"}},
			want: []TagCount{
				{Key: "c", Label: "c", Torrents: 2},
				{Key: "a", Label: "a", Torrents: 1},
				{Key: "b", Label: "b", Torrents: 1},
			},
		},
		{
			name: "blank tags are not counted",
			in:   [][]string{{"", "  ", "\t"}},
			want: nil,
		},
		{
			name: "a tag at the length limit is counted, one byte over is not",
			in:   [][]string{{long, long + "y"}},
			want: []TagCount{{Key: long, Label: long, Torrents: 1}},
		},
		{
			name: "the limit applies after trimming",
			in:   [][]string{{"  " + long + "  "}},
			want: []TagCount{{Key: long, Label: long, Torrents: 1}},
		},
		{
			name: "a tag of only unsafe runes is not counted",
			in:   [][]string{{"\u202e", "hdr"}, {"\u200f\u0007"}},
			want: []TagCount{{Key: "hdr", Label: "hdr", Torrents: 1}},
		},
		{
			name: "the limit applies to the Canonical form",
			in:   [][]string{{"HDR" + strings.Repeat("\u202e", 30)}},
			want: []TagCount{{Key: "hdr", Label: "HDR", Torrents: 1}},
		},
		{
			name: "spellings differing only by an unsafe rune vote as one",
			in:   [][]string{{"hdr"}, {"hdr"}, {"HDR\u202e"}, {"HDR"}},
			want: []TagCount{{Key: "hdr", Label: "HDR", Torrents: 4}},
		},
		{
			name: "no torrents",
			in:   nil,
			want: nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Census(slices.Values(tc.in))
			if !slices.Equal(got, tc.want) {
				t.Errorf("Census(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}
