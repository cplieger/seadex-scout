package payload

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
	"pgregory.net/rapid"
)

// TestOwnEpisodeKeys: a file's token is its own in its base name or in a
// directory no other census file sits under; a token on a directory two
// files share, at any depth, is no file's and hides no token below it. A
// name outside the census, such as a sidecar, is judged by the census files
// beside it, and a census name spelled another way is the same file.
func TestOwnEpisodeKeys(t *testing.T) {
	tests := []struct {
		name  string
		files []string
		want  []string
	}{
		{"tokens in the base names", []string{"Show S01E01.mkv", "Show - 02.mkv"}, []string{"Show S01E01", "Show - 02"}},
		{"per-episode directories", []string{"Show S01E01/video.mkv", "Show S01E02/video.mkv"}, []string{"Show S01E01/video", "Show S01E02/video"}},
		{"a batch directory's token", []string{"Show S01E01-E12/Part A.mkv", "Show S01E01-E12/Part B.mkv"}, []string{"", ""}},
		{
			"a batch directory's token two levels up",
			[]string{"Show S01E01-E12/Disc 1/Show - 01.mkv", "Show S01E01-E12/Disc 2/Encode/Part C.mkv"},
			[]string{"Show - 01", ""},
		},
		{"one episode's directory over two folders", []string{"Show S01E05/A/video.mkv", "Show S01E05/B/video.mkv"}, []string{"", ""}},
		{
			"a nearer episode directory under a shared batch folder",
			[]string{"Show S01E01-E12/Show S01E03/video.mkv", "Show S01E01-E12/Show S01E04/video.mkv"},
			[]string{"Show S01E03/video", "Show S01E04/video"},
		},
		{
			"numbered folders under a shared batch folder",
			[]string{"Show S01E01-E12/Show - 01 (1080p)/01.mkv", "Show S01E01-E12/Show - 02 (1080p)/02.mkv"},
			[]string{"Show - 01 (1080p)/01", "Show - 02 (1080p)/02"},
		},
		{"an absolute number on a batch directory", []string{"Show - 01 (1080p)/A.mkv", "Show - 01 (1080p)/B.mkv"}, []string{"", ""}},
		{"a path spelled two ways", []string{"./Show S01E05/A/video.mkv", "Show S01E05/B/video.mkv"}, []string{"", ""}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			files := make([]seadex.File, 0, len(tc.files))
			for _, n := range tc.files {
				files = append(files, seadex.File{Name: n})
			}
			own := OwnEpisodeKeys(files)
			for i, n := range tc.files {
				if got := own(n); got != tc.want[i] {
					t.Errorf("OwnEpisodeKeys(%q) = %q, want %q", n, got, tc.want[i])
				}
			}
		})
	}
	t.Run("names outside the census", func(t *testing.T) {
		census := []seadex.File{{Name: "Show S01E01/video.mkv"}}
		for name, want := range map[string]string{
			"Show S01E01/subs.ass":   "",
			"Show - S01E02.ass":      "Show - S01E02.ass",
			"Other S01E03/notes.txt": "Other S01E03/notes.txt",
		} {
			if got := OwnEpisodeKeys(census)(name); got != want {
				t.Errorf("OwnEpisodeKeys(%q) beside %q = %q, want %q", name, census[0].Name, got, want)
			}
		}
	})
	for name, tc := range map[string][2]string{
		"a census name spelled another way": {"./Show S01E05/video.mkv", "Show S01E05/video.mkv"},
		"a name looked up another way":      {"Show S01E05/video.mkv", "./Show S01E05/video.mkv"},
	} {
		t.Run(name, func(t *testing.T) {
			census := []seadex.File{{Name: tc[0]}}
			if got := OwnEpisodeKeys(census)(tc[1]); got != "Show S01E05/video" {
				t.Errorf("OwnEpisodeKeys(%q) over %q = %q, want the folder's token", tc[1], tc[0], got)
			}
		})
	}
}

// TestOwnedEpisodes: only the episodes files own tokens for count, so files
// under one batch folder's token count none, where DistinctEpisodes counts
// each of them by its path; a revision is the same episode.
func TestOwnedEpisodes(t *testing.T) {
	for name, tc := range map[string]struct {
		files          []string
		owned, counted int
	}{
		"numbered files":             {[]string{"Show S01E01.mkv", "Show S01E02.mkv"}, 2, 2},
		"per-episode directories":    {[]string{"Show S01E01/video.mkv", "Show S01E02/video.mkv"}, 2, 2},
		"a split episode's folder":   {[]string{"Show - S01E05 (1080p)/Part A.mkv", "Show - S01E05 (1080p)/Part B.mkv"}, 0, 2},
		"a year beside a batch file": {[]string{"Film S01E01-E02/Film - 2001.mkv", "Film S01E01-E02/Bonus.mkv"}, 1, 2},
		"numbered folders under a batch folder": {
			[]string{"Show S01E01-E12/Show - 01 (1080p)/01.mkv", "Show S01E01-E12/Show - 02 (1080p)/02.mkv"}, 2, 2,
		},
		"one base name in numbered folders under a batch folder": {
			[]string{"Show S01E01-E12/Show - 01 (1080p)/video.mkv", "Show S01E01-E12/Show - 02 (1080p)/video.mkv"}, 2, 2,
		},
		"one base name on two discs under a batch folder": {
			[]string{"Show S01E01-E12/Disc 1/video.mkv", "Show S01E01-E12/Disc 2/video.mkv"}, 0, 2,
		},
		"a revised file":                      {[]string{"Show S01E01.mkv", "Show S01E01v2.mkv"}, 1, 1},
		"a revised file under a batch folder": {[]string{"Show S01E01-E12/video.mkv", "Show S01E01-E12/videov2.mkv"}, 0, 1},
		"one episode split across folders that carry its number": {
			[]string{"Show S01E05 Part A/Part A.mkv", "Show S01E05 Part B/Part B.mkv"}, 1, 1,
		},
		"restarted numbering on two discs": {
			[]string{"Disc 1/Show - 01 (1080p)/Episode One.mkv", "Disc 2/Show - 01 (1080p)/Episode Two.mkv"}, 1, 2,
		},
	} {
		files := make([]seadex.File, 0, len(tc.files))
		for _, n := range tc.files {
			files = append(files, seadex.File{Name: n})
		}
		if got, counted := OwnedEpisodes(files), DistinctEpisodes(files); got != tc.owned || counted != tc.counted {
			t.Errorf("%s: OwnedEpisodes = %d, DistinctEpisodes = %d, want %d and %d", name, got, counted, tc.owned, tc.counted)
		}
	}
}

// TestOwnedEpisodesNeverExceedTheCount: a twin admits only when every episode
// the census counts is owned (holdsOnlyTheEntry), which needs the owned count
// never to exceed DistinctEpisodes, nor a file with an owned token to have no
// counted one, whatever the folders. Shared, nested and numbered folders, one
// base name in several of them and a path spelled two ways are drawn.
func TestOwnedEpisodesNeverExceedTheCount(t *testing.T) {
	dir := rapid.SampledFrom([]string{"Show S01E01-E12", "Show - 01 (1080p)", "Show - 02", "S01E03", "Disc 1", "Extras", "Show S00E01-E02 [G]"})
	base := rapid.SampledFrom([]string{"video.mkv", "01.mkv", "Show - 03 (1080p).mkv", "Show S01E04v2.mkv", "Making Of.mkv", "Show_-_05_.mkv"})
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 6).Draw(t, "files")
		files := make([]seadex.File, 0, n)
		for i := range n {
			parts := rapid.SliceOfN(dir, 0, 3).Draw(t, fmt.Sprintf("dirs%d", i))
			name := strings.Join(append(parts, base.Draw(t, fmt.Sprintf("base%d", i))), "/")
			if rapid.Bool().Draw(t, fmt.Sprintf("dotted%d", i)) {
				name = "./" + name
			}
			files = append(files, seadex.File{Name: name})
		}
		if owned, counted := OwnedEpisodes(files), DistinctEpisodes(files); owned > counted {
			t.Fatalf("OwnedEpisodes = %d > DistinctEpisodes = %d over %v", owned, counted, files)
		}
		own := OwnEpisodeKeys(files)
		for _, f := range files {
			_, owned := episodeKey(own(f.Name))
			if _, counted := episodeKey(EpisodeKeyBase(f.Name)); owned && !counted {
				t.Fatalf("%q owns a token %q that the count does not read", f.Name, own(f.Name))
			}
		}
	})
}

// TestNamedEpisodes: only part numbers in the files' own names count; a
// folder's number names none, and a revision is the same part.
func TestNamedEpisodes(t *testing.T) {
	for name, tc := range map[string]struct {
		files []string
		want  int
	}{
		"numbered names":         {[]string{"Film - 01.mkv", "Film S01E02v2.mkv"}, 2},
		"a revised part":         {[]string{"Film - 01.mkv", "Film - 01v2.mkv"}, 1},
		"numbered folders":       {[]string{"Film - 01 (1080p)/video.mkv", "Film S01E02/video.mkv"}, 0},
		"a name beside a folder": {[]string{"Film - 2002.mkv", "Bonus - 02 (1080p)/Making Of.mkv"}, 1},
	} {
		files := make([]seadex.File, 0, len(tc.files))
		for _, n := range tc.files {
			files = append(files, seadex.File{Name: n})
		}
		if got := NamedEpisodes(files); got != tc.want {
			t.Errorf("%s: NamedEpisodes = %d, want %d", name, got, tc.want)
		}
	}
}

// TestOwnedSpans: a per-episode directory states its one file's span, where
// Spans reads base names only; a shared folder's token states none.
func TestOwnedSpans(t *testing.T) {
	dirs := []seadex.File{{Name: "Show S01E02/video.mkv"}, {Name: "Show S01E03/video.mkv"}}
	if got, ok := OwnedSpans(dirs); !ok || !slices.Equal(got, []EpisodeSpan{{Season: 1, First: 2, Last: 2}, {Season: 1, First: 3, Last: 3}}) {
		t.Errorf("OwnedSpans(per-episode directories) = %v, %v, want S01E02 and S01E03", got, ok)
	}
	if _, ok := Spans(dirs); ok {
		t.Error("Spans(per-episode directories) states spans, want none (base names only)")
	}
	if got, ok := OwnedSpans([]seadex.File{{Name: "Show S01E01-E12/Part A.mkv"}, {Name: "Show S01E01-E12/Part B.mkv"}}); ok {
		t.Errorf("OwnedSpans(a batch folder) = %v, want none", got)
	}
}

// TestTotalSize pins the untrusted-arithmetic domain of the pack-size sum: the
// lengths come from the SeaDex record with no length constraint, so a negative
// file length and an int64 overflow across two large lengths both return 0
// (the feed's existing size-unknown representation) instead of rendering a
// negative enclosure length to the arrs; normal sums are unaffected.
func TestTotalSize(t *testing.T) {
	tests := []struct {
		name  string
		files []seadex.File
		want  int64
	}{
		{"sums normal lengths", []seadex.File{{Length: 100}, {Length: 250}}, 350},
		{"no files is zero", nil, 0},
		{"negative length rejected", []seadex.File{{Length: 100}, {Length: -1}}, 0},
		{"zero-length file does not zero the sum", []seadex.File{{Length: 0}, {Length: 250}}, 250},
		{"overflow across two files rejected", []seadex.File{{Length: math.MaxInt64}, {Length: math.MaxInt64}}, 0},
		{"exact MaxInt64 sum allowed", []seadex.File{{Length: math.MaxInt64 - 1}, {Length: 1}}, math.MaxInt64},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := TotalSize(tc.files); got != tc.want {
				t.Errorf("TotalSize = %d, want %d", got, tc.want)
			}
		})
	}
}

// TestLastSubmatchIndexFindsAMarkerAdjacentToThePrevious commits an absolute
// marker that begins exactly where the previous match ended, which happens
// whenever two delimiters sit between two markers. A scan resuming one byte past
// the previous match still finds every well-separated marker, so only this shape
// tells it apart. The randomized sibling reaches it only when its draw places two
// markers adjacently, so the input is pinned here.
func TestLastSubmatchIndexFindsAMarkerAdjacentToThePrevious(t *testing.T) {
	tests := map[string]struct {
		name string
		want []int
	}{
		// "Show - 07  - 1085 ": the first marker ends at 10 having consumed one
		// space, and the second starts there on the other one.
		"double-space separated markers": {"Show - 07  - 1085 ", []int{10, 18, 13, 17}},
		// The underscore-named form of the same shape ("_Show_-_02__-_03_").
		"double-underscore separated markers": {"Show_-_02__-_03_", []int{10, 16, 13, 15}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := LastSubmatchIndex(AbsoluteEpisode, tc.name)
			if len(got) != len(tc.want) {
				t.Fatalf("LastSubmatchIndex(AbsoluteEpisode, %q) = %v, want %v", tc.name, got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("LastSubmatchIndex(AbsoluteEpisode, %q) = %v, want %v (index %d differs)", tc.name, got, tc.want, i)
				}
			}
		})
	}
}

// TestLastSubmatchIndex_isFindAllsLastMatchProperty pins that, for the two episode
// patterns, LastSubmatchIndex returns exactly FindAllStringSubmatchIndex's LAST
// element, and nil when there is no match. Every season and episode reading takes its
// span offsets from that return. A name assembled from repeated marker-shaped pieces
// is what makes the property discriminating: with one match any scan agrees.
func TestLastSubmatchIndex_isFindAllsLastMatchProperty(t *testing.T) {
	piece := rapid.SampledFrom([]string{
		"Show", " - ", "_", ".", "-", " ", "1080p", "v2", "NCED",
		"S01E01", "S1E7", "S02E05-E07", "S01E15v2", " - 07", "_-_02_", " - 1085 ",
	})
	rapid.Check(t, func(t *rapid.T) {
		re := EpisodeToken
		if rapid.Bool().Draw(t, "absolute_form") {
			re = AbsoluteEpisode
		}
		name := strings.Join(rapid.SliceOfN(piece, 0, 8).Draw(t, "pieces"), "")
		all := re.FindAllStringSubmatchIndex(name, -1)
		var want []int
		if len(all) > 0 {
			want = all[len(all)-1]
		}
		got := LastSubmatchIndex(re, name)
		if len(got) != len(want) {
			t.Fatalf("LastSubmatchIndex(%v, %q) = %v, want %v (the last of %d matches)", re, name, got, want, len(all))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("LastSubmatchIndex(%v, %q) = %v, want %v (index %d differs)", re, name, got, want, i)
			}
		}
	})
}

func TestSpans(t *testing.T) {
	file := func(name string) seadex.File { return seadex.File{Name: name, Length: 100} }
	tests := []struct {
		name  string
		files []seadex.File
		want  []EpisodeSpan
		ok    bool
	}{
		{name: "one SxxExx episode", files: []seadex.File{file("Show - S01E03 (1080p).mkv")}, want: []EpisodeSpan{{1, 3, 3}}, ok: true},
		{name: "a version suffix", files: []seadex.File{file("Show - S02E05v2 (1080p).mkv")}, want: []EpisodeSpan{{2, 5, 5}}, ok: true},
		{name: "a range in one file", files: []seadex.File{file("Show - S01E03-E04 (1080p).mkv")}, want: []EpisodeSpan{{1, 3, 4}}, ok: true},
		{name: "a range without the second E", files: []seadex.File{file("Show - S01E03-04 (1080p).mkv")}, want: []EpisodeSpan{{1, 3, 4}}, ok: true},
		{name: "an absolute number", files: []seadex.File{file("[Grp] Show - 07v2 [1080p].mkv")}, want: []EpisodeSpan{{AbsoluteSeason, 7, 7}}, ok: true},
		{name: "the last token wins", files: []seadex.File{file("Show S01E01 Remake - S01E09.mkv")}, want: []EpisodeSpan{{1, 9, 9}}, ok: true},
		{name: "a file with no token", files: []seadex.File{file("Show - S01E01.mkv"), file("Show Movie.mkv")}, ok: false},
		{name: "a token only the directory carries", files: []seadex.File{file("Show S01E01-E12/a.mkv"), file("Show S01E01-E12/b.mkv")}, ok: false},
		{name: "a backwards range", files: []seadex.File{file("Show - S01E09-E03.mkv")}, ok: false},
		{name: "episode zero", files: []seadex.File{file("Show - S01E00.mkv")}, ok: false},
		{name: "a range past the bound", files: []seadex.File{file("Show - S01E0001-E2001.mkv")}, ok: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Spans(tc.files)
			if ok != tc.ok || (ok && !slices.Equal(got, tc.want)) {
				t.Errorf("Spans(%v) = %v, %v, want %v, %v", tc.files, got, ok, tc.want, tc.ok)
			}
		})
	}
}
