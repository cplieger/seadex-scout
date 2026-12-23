package payload

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
	"pgregory.net/rapid"
)

// filesNamed builds a file list of equal-size files from names.
func filesNamed(names ...string) []seadex.File {
	files := make([]seadex.File, 0, len(names))
	for _, n := range names {
		files = append(files, seadex.File{Name: n})
	}
	return files
}

// TestEpisodesOfOwnership: a file's token is its own in its base name or on a
// folder no other census file sits under, judged per directory before the
// token precedence; a token on a folder two files share, at any depth, is no
// file's (Shared) and hides no token below it. A name spelled two ways is one
// path.
func TestEpisodesOfOwnership(t *testing.T) {
	type read struct {
		owned, shared, inName bool
		span                  string
	}
	tests := []struct {
		name  string
		files []string
		want  []read
	}{
		{"tokens in the base names", []string{"Show S01E01.mkv", "Show - 02.mkv"}, []read{{true, false, true, "1:1-1"}, {true, false, true, "-1:2-2"}}},
		{"per-episode directories", []string{"Show S01E01/video.mkv", "Show S01E02/video.mkv"}, []read{{true, false, false, "1:1-1"}, {true, false, false, "1:2-2"}}},
		{"a batch directory's token", []string{"Show S01E01-E12/Part A.mkv", "Show S01E01-E12/Part B.mkv"}, []read{{false, true, false, ""}, {false, true, false, ""}}},
		{
			"a batch directory's token two levels up",
			[]string{"Show S01E01-E12/Disc 1/Show - 01.mkv", "Show S01E01-E12/Disc 2/Encode/Part C.mkv"},
			[]read{{true, false, true, "-1:1-1"}, {false, true, false, ""}},
		},
		{"one episode's directory over two folders", []string{"Show S01E05/A/video.mkv", "Show S01E05/B/video.mkv"}, []read{{false, true, false, ""}, {false, true, false, ""}}},
		{
			"a nearer episode directory under a shared batch folder",
			[]string{"Show S01E01-E12/Show S01E03/video.mkv", "Show S01E01-E12/Show S01E04/video.mkv"},
			[]read{{true, false, false, "1:3-3"}, {true, false, false, "1:4-4"}},
		},
		{
			"numbered folders under a shared batch folder",
			[]string{"Show S01E01-E12/Show - 01 (1080p)/01.mkv", "Show S01E01-E12/Show - 02 (1080p)/02.mkv"},
			[]read{{true, false, false, "-1:1-1"}, {true, false, false, "-1:2-2"}},
		},
		{"an absolute number on a batch directory", []string{"Show - 01 (1080p)/A.mkv", "Show - 01 (1080p)/B.mkv"}, []read{{false, true, false, ""}, {false, true, false, ""}}},
		{"a path spelled two ways", []string{"./Show S01E05/A/video.mkv", "Show S01E05/B/video.mkv"}, []read{{false, true, false, ""}, {false, true, false, ""}}},
		{"a census name spelled another way", []string{"./Show S01E05/video.mkv"}, []read{{true, false, false, "1:5-5"}}},
		{"a file with no token", []string{"Show S01E01.mkv", "Interview.mkv"}, []read{{true, false, true, "1:1-1"}, {false, false, false, ""}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := EpisodesOf(filesNamed(tc.files...))
			if len(e.Files()) != len(tc.want) {
				t.Fatalf("%d readings, want %d", len(e.Files()), len(tc.want))
			}
			for i, f := range e.Files() {
				span := ""
				if f.SpanOK {
					span = fmt.Sprintf("%d:%d-%d", f.Span.Season, f.Span.First, f.Span.Last)
				}
				if got := (read{f.Owned, f.Shared, f.InName, span}); got != tc.want[i] {
					t.Errorf("%q reads %+v, want %+v", tc.files[i], got, tc.want[i])
				}
			}
		})
	}
}

// TestEpisodeCounts: Owned counts the episodes the files own, Bound the most
// they can hold. Files owning one episode are one only when their names
// differ by its revision alone (or extension); any other second name, in
// either token form, may be a split or restarted numbering, so it widens
// Bound and sets Restarts, as do two owned spans that overlap.
func TestEpisodeCounts(t *testing.T) {
	for name, tc := range map[string]struct {
		files        []string
		owned, bound int
		restarts     bool
	}{
		"numbered files":             {[]string{"Show S01E01.mkv", "Show S01E02.mkv"}, 2, 2, false},
		"per-episode directories":    {[]string{"Show S01E01/video.mkv", "Show S01E02/video.mkv"}, 2, 2, false},
		"a split episode's folder":   {[]string{"Show - S01E05 (1080p)/Part A.mkv", "Show - S01E05 (1080p)/Part B.mkv"}, 0, 2, false},
		"a year beside a batch file": {[]string{"Film S01E01-E02/Film - 2001.mkv", "Film S01E01-E02/Bonus.mkv"}, 1, 2, false},
		"numbered folders under a batch folder": {
			[]string{"Show S01E01-E12/Show - 01 (1080p)/video.mkv", "Show S01E01-E12/Show - 02 (1080p)/video.mkv"}, 2, 2, false,
		},
		"one base name on two discs under a batch folder": {
			[]string{"Show S01E01-E12/Disc 1/video.mkv", "Show S01E01-E12/Disc 2/video.mkv"}, 0, 2, false,
		},
		"a revised file":                         {[]string{"Show S01E01.mkv", "Show S01E01v2.mkv"}, 1, 1, false},
		"a revised absolute file":                {[]string{"Show - 01 (1080p).mkv", "Show - 01v2 (1080p).mkv"}, 1, 1, false},
		"an absolute number revised in capitals": {[]string{"Show - 01V2 (1080p).mkv", "Show - 02 (1080p).mkv"}, 2, 2, false},
		"one name in two containers":             {[]string{"Show - 01 (1080p).mkv", "Show - 01 (1080p).mp4"}, 1, 1, false},
		"a revised file under a batch folder":    {[]string{"Show S01E01-E12/video.mkv", "Show S01E01-E12/videov2.mkv"}, 0, 2, false},
		"two spellings of one episode":           {[]string{"Show S1E1.mkv", "Show S01E01v2.mkv"}, 1, 2, true},
		"a revision of the second spelling":      {[]string{"Show S1E1.mkv", "Show S01E01.mkv", "Show S01E01v2.mkv"}, 1, 2, true},
		"a range beside one of its episodes":     {[]string{"Show S01E01-E02.mkv", "Show S01E02 (1080p).mkv"}, 2, 2, true},
		"one episode split across folders that carry its number": {
			[]string{"Show S01E05 Part A/Part A.mkv", "Show S01E05 Part B/Part B.mkv"}, 1, 2, true,
		},
		"a split episode under part folders": {
			[]string{"Part A/Show S01E05 (1080p)/video.mkv", "Part B/Show S01E05 (1080p)/video.mkv"}, 1, 2, true,
		},
		"a split episode, one part named in its file": {
			[]string{"Show S01E05 (1080p) Part A.mkv", "Show S01E05 Part B/video.mkv"}, 1, 2, true,
		},
		"restarted numbering on two discs": {
			[]string{"Disc 1/Show - 01 (1080p)/Episode One.mkv", "Disc 2/Show - 01 (1080p)/Episode Two.mkv"}, 1, 2, true,
		},
		"restarted numbering in base names": {
			[]string{"Disc 1/Show - 01 (1080p).mkv", "Disc 2/Show - 01 (1080p).mkv"}, 1, 2, true,
		},
		"restarted numbering with the disc in the folder": {
			[]string{"Show Disc 1 - 01 (1080p)/Episode One.mkv", "Show Disc 2 - 01 (1080p)/Episode Two.mkv"}, 1, 2, true,
		},
		"two seasons numbered alike": {
			[]string{"Show - S01E01 (BD).mkv", "Show Flat - S01E01 v2 (BD).mkv", "Show - S01E02 (BD).mkv"}, 2, 3, true,
		},
		"an extra numbered like an episode": {
			[]string{"Show - 01.mkv", "Show - 02.mkv", "PV - 02.mkv"}, 2, 3, true,
		},
		"an SxxExx token beside an absolute number": {[]string{"Show S01E01.mkv", "Show - 01.mkv"}, 2, 2, false},
		"absolute numbers glued to a bracket": {
			[]string{"[neko-raws]Show - 01[BD][1080p].mkv", "[neko-raws]Show - 02[BD][1080p].mkv"}, 2, 2, false,
		},
		"absolute numbers glued to a parenthesis": {
			[]string{"[G]Show - 12(BD 1080p)[ABCD1234].mkv", "[G]Show - 13(BD 1080p)[ABCD1234].mkv"}, 2, 2, false,
		},
		"a recap numbered with a decimal": {[]string{"Show - 21 (DVD).mkv", "Show - 21.5 (DVD).mkv"}, 1, 1, false},
		"a show named with the word sample": {
			[]string{"[KH] Shomin Sample - 01 - The Tea Party.mkv", "[KH] Shomin Sample - 02 - Just Friends.mkv"}, 2, 2, false,
		},
		"a sample clip beside its episodes": {[]string{"Show - 01.mkv", "Show - 02.mkv", "Sample/Show - 01.mkv"}, 2, 2, false},
		"a sample clip named in both token forms": {
			[]string{"Show S08E01 - 130 (1080p).mkv", "Show S08E01 Sample - 130 (1080p).mkv"}, 1, 1, false,
		},
		"an owned token beside a shared-only file": {
			[]string{"Show S00E01/Show S00E01/video.mkv", "Show S00E01/v2.mkv"}, 1, 2, false,
		},
	} {
		e := EpisodesOf(filesNamed(tc.files...))
		if e.Owned() != tc.owned || e.Bound() != tc.bound || e.Restarts() != tc.restarts {
			t.Errorf("%s: Owned %d, Bound %d, Restarts %v, want %d, %d, %v", name, e.Owned(), e.Bound(), e.Restarts(), tc.owned, tc.bound, tc.restarts)
		}
	}
}

// TestRegularCountsWhatTheFilesProve: Regular is the least number of
// regular episodes the owning names prove, a range file one vote and a
// number paired with an SxxExx span holding it no vote; a token stating no
// episode, a special or a video with no number adds none. RefutesSeason
// holds over at most one such episode when no further name, Shared folder
// token or unplaced bare number leaves room for another. Every order of a
// row's files reads the same.
func TestRegularCountsWhatTheFilesProve(t *testing.T) {
	eleven := []string{"Show - 01.mkv"}
	for i := range 11 {
		eleven = append(eleven, fmt.Sprintf("Show Episode Title %c.mkv", 'A'+i))
	}
	type want struct {
		owned, regular, bound      int
		restarts, inexact, refutes bool
		// single marks Single's success, with spans[0] its span; spans is
		// the set Spans gives, nil when it fails.
		single bool
		spans  []EpisodeSpan
	}
	for name, tc := range map[string]struct {
		files []string
		want  want
	}{
		"episode zero beside episode one":   {[]string{"Show - S01E00.mkv", "Show - S01E01.mkv"}, want{2, 1, 2, false, true, true, false, nil}},
		"absolute zero beside absolute one": {[]string{"Show - 00 (1080p).mkv", "Show - 01 (1080p).mkv"}, want{2, 1, 2, false, true, true, false, nil}},
		"a range past the bound beside one": {[]string{"Show - S01E0001-E2001.mkv", "Show - S01E05.mkv"}, want{2, 1, 2, false, true, true, false, nil}},
		"a reversed range beside one":       {[]string{"Show - S01E09-E03.mkv", "Show - S01E05.mkv"}, want{2, 1, 2, false, true, true, false, nil}},
		"a lone episode zero":               {[]string{"Show - S01E00.mkv"}, want{1, 0, 1, false, true, true, false, nil}},
		"one episode":                       {[]string{"Show - S01E05.mkv"}, want{1, 1, 1, false, false, true, true, []EpisodeSpan{{1, 5, 5}}}},
		"a season with its prologue":        {[]string{"Show - S01E00.mkv", "Show - S01E01.mkv", "Show - S01E02.mkv"}, want{3, 2, 3, false, false, false, false, nil}},
		"two numbered episodes":             {[]string{"Show - S01E01.mkv", "Show - S01E02.mkv"}, want{2, 2, 2, false, false, false, false, []EpisodeSpan{{1, 1, 1}, {1, 2, 2}}}},
		"one episode beside a shared folder": {
			[]string{"Show S01E07/A/video.mkv", "Show S01E07/B/video.mkv", "Show - S01E05.mkv"}, want{1, 1, 3, false, true, false, false, nil},
		},
		"one episode beside an unnumbered video": {[]string{"Show - S01E05.mkv", "Show Finale.mkv"}, want{1, 1, 1, false, true, true, false, nil}},
		"one episode beside eleven unnumbered":   {eleven, want{1, 1, 1, false, true, true, false, nil}},
		"a pack beside an unnumbered video":      {[]string{"Show - S01E01.mkv", "Show - S01E02.mkv", "Show Recap.mkv"}, want{2, 2, 2, false, false, false, false, nil}},
		"a range file beside episode zero":       {[]string{"Show - S01E01-E02.mkv", "Show - S01E00.mkv"}, want{2, 1, 2, false, true, true, false, nil}},
		"one episode beside a numbered special": {
			[]string{"Show - S01E05.mkv", "Show - S00E02.mkv"}, want{2, 1, 2, false, true, true, false, []EpisodeSpan{{1, 5, 5}, {0, 2, 2}}},
		},
		"one episode beside a two-part special": {
			[]string{"Show - S01E05.mkv", "Show S00E02 Part A.mkv", "Show S00E02 Part B.mkv"}, want{2, 1, 3, true, true, true, false, nil},
		},
		"one episode beside a two-part episode zero": {
			[]string{"Show S01E05.mkv", "Show S01E00 Part A.mkv", "Show S01E00 Part B.mkv"}, want{2, 1, 3, true, true, true, false, nil},
		},
		"one episode beside a shared episode zero folder": {
			[]string{"Show S01E05.mkv", "Show S01E00/A.mkv", "Show S01E00/B.mkv"}, want{1, 1, 3, false, true, true, false, nil},
		},
		"one episode beside a shared specials folder": {
			[]string{"Show - S01E05.mkv", "Show S00E01-E02/A.mkv", "Show S00E01-E02/B.mkv"}, want{1, 1, 3, false, true, true, false, nil},
		},
		"one episode beside a shared season folder": {
			[]string{"Show - S01E05.mkv", "Show S01E01-E02/A.mkv", "Show S01E01-E02/B.mkv"}, want{1, 1, 3, false, true, false, false, nil},
		},
		"one episode beside a shared absolute folder": {
			[]string{"Show S01E06.mkv", "Show - 05 (BD)/A.mkv", "Show - 05 (BD)/B.mkv"}, want{1, 1, 3, false, true, false, false, nil},
		},
		"one episode beside a shared absolute folder inside an episode zero folder": {
			[]string{"Show S01E06.mkv", "Show S01E00/Show - 05 (BD)/A.mkv", "Show S01E00/Show - 05 (BD)/B.mkv"}, want{1, 1, 3, false, true, false, false, nil},
		},
		"one episode beside a folder number no delimiter ends": {
			[]string{"Show S01E06.mkv", "Show - 05/A.mkv", "Show - 05/B.mkv"}, want{1, 1, 1, false, true, true, false, nil},
		},
		"one episode in two numbering forms": {
			[]string{"Show - S01E05.mkv", "Show S01E01-E12/Show - 05.mkv", "Show S01E01-E12/Show - 05v2.mkv"}, want{2, 1, 2, false, true, true, false, nil},
		},
		"a bare number beside its SxxExx copy": {
			[]string{"Show - 05.mkv", "Show S01E05.mkv"}, want{2, 1, 2, false, true, true, false, []EpisodeSpan{{AbsoluteSeason, 5, 5}, {1, 5, 5}}},
		},
		"an SxxExx episode beside its bare copy": {
			[]string{"Show S01E01.mkv", "Show - 01.mkv"}, want{2, 1, 2, false, true, true, false, []EpisodeSpan{{1, 1, 1}, {AbsoluteSeason, 1, 1}}},
		},
		"a cour-local number beside its SxxExx copy and an S00 twin": {
			[]string{"Show S01E01-E12/Show - 05.mkv", "Show S00E01-E12/Show - 05.mkv", "Show S01E05.mkv"}, want{2, 1, 3, true, true, true, false, nil},
		},
		"a range beside a cour-local number it holds": {
			[]string{"Show S01E04-E06.mkv", "Show S01E01-E12/Show - 05.mkv"}, want{2, 1, 2, false, true, true, false, nil},
		},
		"a range file beside two of its episodes as bare numbers": {
			[]string{"Show S01E01-E12.mkv", "Show - 01.mkv", "Show - 02.mkv"},
			want{3, 2, 3, false, false, false, false, []EpisodeSpan{{1, 1, 12}, {AbsoluteSeason, 1, 1}, {AbsoluteSeason, 2, 2}}},
		},
		"two overlapping ranges beside one bare number they hold": {
			[]string{"Show S01E04-E06.mkv", "Show S01E05-E07.mkv", "Show - 05.mkv"}, want{3, 2, 3, true, true, false, false, nil},
		},
		"two ranges competing for two bare numbers": {
			[]string{"Show S01E01-E03.mkv", "Show S01E02.mkv", "Show - 02.mkv", "Show - 03.mkv"}, want{4, 2, 4, true, true, false, false, nil},
		},
		"one episode beside a shared season folder spelled from the root": {
			[]string{"./Show S01E01-E02/A.mkv", "./Show S01E01-E02/B.mkv", "Show S01E05.mkv"}, want{1, 1, 3, false, true, false, false, nil},
		},
		"one episode beside an episode zero folder inside its season folder": {
			[]string{"Show S01E01-E12/Show S01E00/A.mkv", "Show S01E01-E12/Show S01E00/B.mkv", "Show S01E05.mkv"}, want{1, 1, 3, false, true, true, false, nil},
		},
		"a later season beside a bare number": {
			[]string{"Show S02E05.mkv", "Show - 05.mkv"}, want{2, 1, 2, false, true, false, false, []EpisodeSpan{{2, 5, 5}, {AbsoluteSeason, 5, 5}}},
		},
		"a later season beside a series-absolute number": {
			[]string{"Show S02E01.mkv", "Show - 13.mkv"}, want{2, 1, 2, false, true, false, false, []EpisodeSpan{{2, 1, 1}, {AbsoluteSeason, 13, 13}}},
		},
		"a range file and its revision": {
			[]string{"Show S01E04-E06.mkv", "Show S01E04-E06v2.mkv"}, want{1, 1, 1, false, false, true, true, []EpisodeSpan{{1, 4, 6}}},
		},
		"two episodes, one in two numbering forms": {
			[]string{"Show - S01E05.mkv", "Show S01E01-E12/Show - 05.mkv", "Show S01E01-E12/Show - 06.mkv"}, want{3, 2, 3, false, false, false, false, nil},
		},
		"two specials": {[]string{"Show - S00E01.mkv", "Show - S00E02.mkv"}, want{2, 0, 2, false, true, true, false, []EpisodeSpan{{0, 1, 1}, {0, 2, 2}}}},
		"a season with a special": {
			[]string{"Show - S01E01.mkv", "Show - S01E02.mkv", "Show - S00E01.mkv"},
			want{3, 2, 3, false, false, false, false, []EpisodeSpan{{1, 1, 1}, {1, 2, 2}, {0, 1, 1}}},
		},
		"a special under an S00 folder beside one": {[]string{"Show S00E01-E05/Show - 03.mkv", "Show - 05.mkv"}, want{2, 1, 2, false, true, true, false, nil}},
		"no token": {[]string{"Show.mkv"}, want{0, 0, 0, false, false, false, false, nil}},
		"a bare number beside its S00 copies and another episode": {
			[]string{"Show - 05.mkv", "Show S00E01-E12/Show - 05.mkv", "Show S00E01-E12/Show S00E05.mkv", "Show S01E06.mkv"}, want{3, 2, 4, true, true, false, false, nil},
		},
		"a bare number beside its S00 copies": {
			[]string{"Show - 05.mkv", "Show S00E01-E12/Show - 05.mkv", "Show S00E01-E12/Show S00E05.mkv"}, want{2, 1, 3, true, true, true, false, nil},
		},
		"a cour-local number beside its bare twin and an SxxExx copy": {
			[]string{"Show S01E01-E12/Show - 05.mkv", "Show S01E01-E12/Show - 07.mkv", "Show - 05.mkv", "Show S01E05.mkv"}, want{3, 2, 4, true, true, false, false, nil},
		},
		"one number under two contexts beside an SxxExx copy": {
			[]string{"Show S01E01-E12/Show - 05.mkv", "Show S01E01-E12/Show - 07.mkv", "Show S02E01-E12/Show - 05.mkv", "Show S02E01-E12/Show - 08.mkv", "Show S01E05.mkv"},
			want{4, 4, 5, true, true, false, false, nil},
		},
		"one number under two contexts": {
			[]string{"Show S01E01-E12/Show - 05.mkv", "Show S02E01-E12/Show - 05.mkv"}, want{1, 2, 2, true, true, false, false, nil},
		},
		"two videos with no number":  {[]string{"Show Part A.mkv", "Show Part B.mkv"}, want{0, 0, 0, false, true, false, false, nil}},
		"one number under two names": {[]string{"Disc 1/Show - 05.mkv", "Disc 2/Show - 05.mkv"}, want{1, 1, 2, true, true, false, false, nil}},
		"one number under two names beside its SxxExx copy": {
			[]string{"Disc 1/Show - 05.mkv", "Disc 2/Show - 05.mkv", "Show S01E05.mkv"}, want{2, 1, 3, true, true, false, false, nil},
		},
		"no video": {[]string{"Show.nfo"}, want{0, 0, 0, false, false, false, false, []EpisodeSpan{}}},
	} {
		t.Run(name, func(t *testing.T) {
			eachOrder(tc.files, func(order []string) {
				e := EpisodesOf(filesNamed(order...))
				single, singleOK := e.Single()
				spans, spansOK := e.Spans()
				got := want{e.Owned(), e.Regular(), e.Bound(), e.Restarts(), e.Inexact(), e.RefutesSeason(), singleOK, nil}
				if !slices.Equal(sortedSpans(spans), sortedSpans(tc.want.spans)) || spansOK != (tc.want.spans != nil) {
					t.Errorf("%v: Spans %v %v, want %v", order, spans, spansOK, tc.want.spans)
				}
				if singleOK && (len(tc.want.spans) != 1 || single != tc.want.spans[0]) {
					t.Errorf("%v: Single %v, want %v", order, single, tc.want.spans)
				}
				w := tc.want
				w.spans = nil
				if fmt.Sprint(got) != fmt.Sprint(w) {
					t.Errorf("%v: Owned, Regular, Bound, Restarts, Inexact, RefutesSeason, Single %v, want %v", order, got, w)
				}
			})
		})
	}
}

// eachOrder calls fn with every order of names up to six of them (Heap's
// algorithm), and with each rotation of a longer list.
func eachOrder(names []string, fn func([]string)) {
	order := slices.Clone(names)
	if len(order) > 6 {
		for range order {
			fn(order)
			order = append(order[1:], order[0])
		}
		return
	}
	var permute func(k int)
	permute = func(k int) {
		if k <= 1 {
			fn(order)
			return
		}
		for i := range k - 1 {
			permute(k - 1)
			if k%2 == 0 {
				order[i], order[k-1] = order[k-1], order[i]
			} else {
				order[0], order[k-1] = order[k-1], order[0]
			}
		}
		permute(k - 1)
	}
	permute(len(order))
}

// readings is every reading of an Episodes that a file order must not
// change: the scalars, and Spans as a sorted set.
type readings struct {
	scalars scalars
	spans   []EpisodeSpan
}

type scalars struct {
	single                               EpisodeSpan
	owned, regular, bound, season        int
	restarts, inexact, refutes, singleOK bool
	spansOK, one, named                  bool
}

func readingsOf(e Episodes) readings {
	r := scalars{owned: e.Owned(), regular: e.Regular(), bound: e.Bound(), restarts: e.Restarts(), inexact: e.Inexact(), refutes: e.RefutesSeason()}
	r.single, r.singleOK = e.Single()
	spans, ok := e.Spans()
	r.spansOK = ok
	r.season, r.one, r.named = e.StatedSeason()
	return readings{scalars: r, spans: sortedSpans(spans)}
}

func (r readings) equal(o readings) bool {
	return r.scalars == o.scalars && slices.Equal(r.spans, o.spans)
}

// sortedSpans is a sorted copy of spans, for comparing them as sets.
func sortedSpans(spans []EpisodeSpan) []EpisodeSpan {
	spans = slices.Clone(spans)
	slices.SortFunc(spans, func(x, y EpisodeSpan) int {
		return cmp.Or(cmp.Compare(x.Season, y.Season), cmp.Compare(x.First, y.First), cmp.Compare(x.Last, y.Last))
	})
	return spans
}

// TestSeasonUnprovenReadsTheTokenTheSeasonComesFrom: a season stated by an
// SxxE00 token, the file's own or a folder's above a file with none, is
// unproven; one a token stating a valid span gives is not, and a file whose
// path states no season has nothing to prove.
func TestSeasonUnprovenReadsTheTokenTheSeasonComesFrom(t *testing.T) {
	for name, tc := range map[string]struct {
		files    []string
		unproven []bool
	}{
		"an owned episode 0":           {[]string{"Show - S02E00.mkv", "Show - S02E01.mkv"}, []bool{true, false}},
		"an episode 0 folder":          {[]string{"Show S02E00/Part A.mkv", "Show S02E00/Part B.mkv"}, []bool{true, true}},
		"an episode folder":            {[]string{"Show S02E05/Part A.mkv", "Show S02E05/Part B.mkv"}, []bool{false, false}},
		"an absolute number in a pack": {[]string{"Show S02E13-E24/Show - 13.mkv", "Show S02E13-E24/Show - 14.mkv"}, []bool{false, false}},
		"no season":                    {[]string{"Show - 05.mkv"}, []bool{false}},
	} {
		t.Run(name, func(t *testing.T) {
			files := EpisodesOf(filesNamed(tc.files...)).Files()
			got := make([]bool, 0, len(files))
			for i := range files {
				got = append(got, files[i].SeasonUnproven())
			}
			if !slices.Equal(got, tc.unproven) {
				t.Errorf("SeasonUnproven = %v, want %v", got, tc.unproven)
			}
		})
	}
}

// TestEpisodeCountsKeepTheirOrder: neither Regular nor Owned exceeds Bound,
// a file that owns a token keeps it wherever the census puts other files,
// every order of the files reads the same, and moving a file's token between
// its base name and a folder it has to itself keeps its episode, also when
// the run starts at episode 0. Shared, nested, numbered, S00 and episode 0
// folders, one base name in several of them, both number forms of one
// episode and a path spelled two ways are drawn.
func TestEpisodeCountsKeepTheirOrder(t *testing.T) {
	dir := rapid.SampledFrom([]string{
		"Show S01E01-E12", "Show - 01 (1080p)", "Show - 02", "S01E03", "Disc 1", "Extras", "Show S00E01-E02 [G]", "Show S00E01-E12", "Show S01E00", "Show S02E01-E12",
	})
	base := rapid.SampledFrom([]string{
		"video.mkv", "01.mkv", "Show - 03 (1080p).mkv", "Show S01E04v2.mkv", "Making Of.mkv", "Show_-_05_.mkv", "Show S01E00.mkv", "Show - 05.mkv", "Show S00E05.mkv", "Show S01E05.mkv",
	})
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
		e := EpisodesOf(files)
		if e.Regular() > e.Bound() || e.Owned() > e.Bound() {
			t.Fatalf("Regular = %d, Owned = %d, Bound = %d over %v, want neither count past Bound", e.Regular(), e.Owned(), e.Bound(), files)
		}
		shuffled := rapid.Permutation(files).Draw(t, "order")
		if got, want := readingsOf(EpisodesOf(shuffled)), readingsOf(e); !got.equal(want) {
			t.Fatalf("%v reads %+v, but %v reads %+v", shuffled, got, files, want)
		}
		for i, f := range e.Files() {
			if f.Owned == f.Shared && f.Owned {
				t.Fatalf("%q is both owned and shared", files[i].Name)
			}
		}
	})
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 5).Draw(t, "episodes")
		first := rapid.IntRange(0, 1).Draw(t, "first")
		inName := make([]seadex.File, 0, n)
		inFolder := make([]seadex.File, 0, n)
		for i := range n {
			token := fmt.Sprintf("Show - %02d (1080p)", first+i)
			if rapid.Bool().Draw(t, fmt.Sprintf("sxx%d", i)) {
				token = fmt.Sprintf("Show S01E%02d (1080p)", first+i)
			}
			inName = append(inName, seadex.File{Name: "Batch [G]/" + token + ".mkv"})
			inFolder = append(inFolder, seadex.File{Name: "Batch [G]/" + token + "/video.mkv"})
		}
		a, b := EpisodesOf(inName), EpisodesOf(inFolder)
		if a.Owned() != b.Owned() || a.Regular() != b.Regular() || a.Bound() != b.Bound() || a.Restarts() != b.Restarts() {
			t.Fatalf("base names %d/%d/%d/%v, folders %d/%d/%d/%v, want equal over %v",
				a.Owned(), a.Regular(), a.Bound(), a.Restarts(), b.Owned(), b.Regular(), b.Bound(), b.Restarts(), inName)
		}
	})
	mixed := rapid.SampledFrom([]string{
		"Show S01E05.mkv", "Show - 05.mkv", "Show S01E01-E12/Show - 05.mkv", "Show S00E01-E12/Show - 05.mkv", "Show S00E01-E12/Show S00E05.mkv",
		"Show S01E06.mkv", "Show S01E04-E06.mkv", "Show S02E05.mkv", "Show S02E01-E12/Show - 05.mkv", "Show - 13.mkv", "Show S01E00 Part A.mkv",
		"Show S01E00 Part B.mkv", "Show S01E00/A.mkv", "Show S01E00/B.mkv", "Disc 1/Show - 05.mkv", "Disc 2/Show - 05.mkv", "Show Finale.mkv",
		"Show - 05 (BD)/A.mkv", "Show - 05 (BD)/B.mkv", "Show S01E01-E03.mkv", "Show - 02.mkv", "Show - 03.mkv",
	})
	rapid.Check(t, func(t *rapid.T) {
		names := rapid.SliceOfN(mixed, 1, 12).Draw(t, "names")
		want := readingsOf(EpisodesOf(filesNamed(names...)))
		for i := range 3 {
			order := rapid.Permutation(names).Draw(t, fmt.Sprintf("order%d", i))
			if got := readingsOf(EpisodesOf(filesNamed(order...))); !got.equal(want) {
				t.Fatalf("%v reads %+v, but %v reads %+v", order, got, names, want)
			}
		}
	})
}

// TestFileSeasons: a file's own SxxExx token states its season; any other
// file takes its context from the deepest SxxExx token on a folder above its
// token, or anywhere in its path when it owns none.
func TestFileSeasons(t *testing.T) {
	type seasons struct {
		season, context int
		seasoned, ctx   bool
	}
	for name, tc := range map[string]struct {
		files []string
		want  seasons
	}{
		"an owned SxxExx token":           {[]string{"Show S02E05 (1080p).mkv"}, seasons{2, 0, true, false}},
		"an absolute number in no folder": {[]string{"Show - 05 (1080p).mkv"}, seasons{0, 0, false, false}},
		"an absolute number under a batch folder": {
			[]string{"Show S02E01-E12/Show - 01 (1080p).mkv", "Show S02E01-E12/Show - 02 (1080p).mkv"}, seasons{0, 2, false, true},
		},
		"a numbered folder under a specials folder": {
			[]string{"Specials S00E01-E02/Show - 01 (1080p)/video.mkv", "Specials S00E01-E02/Show - 02 (1080p)/video.mkv"}, seasons{0, 0, false, true},
		},
		"a shared-only file": {[]string{"Show S03E01-E12/a.mkv", "Show S03E01-E12/b.mkv"}, seasons{0, 3, false, true}},
	} {
		f := EpisodesOf(filesNamed(tc.files...)).Files()[0]
		if got := (seasons{f.Season, f.Context, f.Seasoned, f.Contexted}); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

// TestFilmFrame: an owned token's frame is its path up to the end of the
// token's path component, with the token and its revision cut out, so the
// parts of one film share it and files in two folders never do.
func TestFilmFrame(t *testing.T) {
	for name, want := range map[string]string{
		"Solaris/[G] S01E01 (1080p).mkv":   "Solaris/[G] \x00 (1080p)",
		"Film - 01 (1080p).mkv":            "Film - \x00 (1080p)",
		"Film - 02v2 (1080p).mkv":          "Film - \x00 (1080p)",
		"Film S01E02 (1080p) [G]/Film.mkv": "Film \x00 (1080p) [G]",
		"[G] Film.Name.S01E01.mkv":         "[G] Film.Name.\x00",
		"Making Of - 02v2 (1080p).mkv":     "Making Of - \x00 (1080p)",
	} {
		if got := EpisodesOf(filesNamed(name)).Files()[0].Frame; got != want {
			t.Errorf("frame of %q = %q, want %q", name, got, want)
		}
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
// whenever two delimiters sit between two markers, and none after a single
// delimiter, which the previous match took. A scan resuming one byte past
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
		"double-space separated markers": {"Show - 07  - 1085 ", []int{10, 18, 13, 17, -1, -1}},
		// The underscore-named form of the same shape ("_Show_-_02__-_03_").
		"double-underscore separated markers":         {"Show_-_02__-_03_", []int{10, 16, 13, 15, -1, -1}},
		"a title number chained by one separator":     {"Mugen no Juunin - 07 - 3 ways [WIP]", []int{15, 21, 18, 20, -1, -1}},
		"a capital revision chained by one separator": {"Show - 07V2 - 01", []int{4, 12, 7, 11, -1, -1}},
		// Group 2 is the opener glued to the number, which FileToken leaves after the token.
		"a number glued to a bracket": {"Show - 01[BD]", []int{4, 10, 7, 9, 9, 10}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := lastSubmatchIndex(AbsoluteEpisode, tc.name)
			if len(got) != len(tc.want) {
				t.Fatalf("lastSubmatchIndex(AbsoluteEpisode, %q) = %v, want %v", tc.name, got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("lastSubmatchIndex(AbsoluteEpisode, %q) = %v, want %v (index %d differs)", tc.name, got, tc.want, i)
				}
			}
		})
	}
}

func TestFileTokenEndsBeforeAGluedBracket(t *testing.T) {
	for name, after := range map[string]string{
		"Show - 01[BD][1080p]":          "[BD][1080p]",
		"Show - 13(BD 1080p)[ABCD]":     "(BD 1080p)[ABCD]",
		"Show - 07v2[BD]":               "[BD]",
		"Show - 07 [BD]":                "[BD]",
		"Show_-_07_(1080p)":             "(1080p)",
		"Show - 07":                     "",
		"Show - 01[BD] - 02[BD]":        "[BD]",
		"Show_-_01[BD]":                 "[BD]",
		"Show - 07 - 3[BD]":             "- 3[BD]",
		"Mugen no Juunin - 07 - 3 ways": "- 3 ways",
	} {
		l, sxx := FileToken(name)
		if l == nil || sxx {
			t.Errorf("FileToken(%q) = %v, %t, want an absolute token", name, l, sxx)
			continue
		}
		if got := name[l[1]:]; got != after {
			t.Errorf("FileToken(%q): text after the token %q, want %q", name, got, after)
		}
	}
	const mixed = "Show S01E05 - 01[BD]"
	if l, sxx := FileToken(mixed); l == nil || !sxx || mixed[l[2]:l[3]] != "S01E05" {
		t.Errorf("FileToken(%q) = %v, %t, want the SxxExx token S01E05", mixed, l, sxx)
	}
}

// TestLastSubmatchIndex_isFindAllsLastMatchProperty pins that, for the two episode
// patterns, lastSubmatchIndex returns exactly FindAllStringSubmatchIndex's LAST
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
		got := lastSubmatchIndex(re, name)
		if len(got) != len(want) {
			t.Fatalf("lastSubmatchIndex(%v, %q) = %v, want %v (the last of %d matches)", re, name, got, want, len(all))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("lastSubmatchIndex(%v, %q) = %v, want %v (index %d differs)", re, name, got, want, i)
			}
		}
	})
}

// TestSpans: one span per owned episode, read from base names or a folder a
// file has to itself; none when a file owns no valid span, when numbering
// restarts, or when an absolute number sits under a seasoned folder.
func TestSpans(t *testing.T) {
	tests := []struct {
		name  string
		files []string
		want  []EpisodeSpan
		ok    bool
	}{
		{name: "one SxxExx episode", files: []string{"Show - S01E03 (1080p).mkv"}, want: []EpisodeSpan{{1, 3, 3}}, ok: true},
		{name: "a version suffix", files: []string{"Show - S02E05v2 (1080p).mkv"}, want: []EpisodeSpan{{2, 5, 5}}, ok: true},
		{name: "a range in one file", files: []string{"Show - S01E03-E04 (1080p).mkv"}, want: []EpisodeSpan{{1, 3, 4}}, ok: true},
		{name: "a range without the second E", files: []string{"Show - S01E03-04 (1080p).mkv"}, want: []EpisodeSpan{{1, 3, 4}}, ok: true},
		{name: "an absolute number", files: []string{"[Grp] Show - 07v2 [1080p].mkv"}, want: []EpisodeSpan{{AbsoluteSeason, 7, 7}}, ok: true},
		{name: "the last token wins", files: []string{"Show S01E01 Remake - S01E09.mkv"}, want: []EpisodeSpan{{1, 9, 9}}, ok: true},
		{name: "per-episode directories", files: []string{"Show S01E02/video.mkv", "Show S01E03/video.mkv"}, want: []EpisodeSpan{{1, 2, 2}, {1, 3, 3}}, ok: true},
		{name: "a revision is one episode", files: []string{"Show - S01E01.mkv", "Show - S01E01v2.mkv"}, want: []EpisodeSpan{{1, 1, 1}}, ok: true},
		{name: "a file with no token", files: []string{"Show - S01E01.mkv", "Show Movie.mkv"}, ok: false},
		{name: "a token only the directory carries", files: []string{"Show S01E01-E12/a.mkv", "Show S01E01-E12/b.mkv"}, ok: false},
		{name: "a backwards range", files: []string{"Show - S01E09-E03.mkv"}, ok: false},
		{name: "episode zero", files: []string{"Show - S01E00.mkv"}, ok: false},
		{name: "a range past the bound", files: []string{"Show - S01E0001-E2001.mkv"}, ok: false},
		{name: "restarted numbering", files: []string{"Show - 01.mkv", "Show - 02.mkv", "OVA - 01.mkv"}, ok: false},
		{name: "an absolute number under a seasoned folder", files: []string{"Show S02E01-E12/Show - 01.mkv", "Show S02E01-E12/Show - 02.mkv"}, ok: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := EpisodesOf(filesNamed(tc.files...))
			got, ok := e.Spans()
			if ok != tc.ok || (ok && !slices.Equal(got, tc.want)) {
				t.Errorf("Spans(%v) = %v, %v, want %v, %v", tc.files, got, ok, tc.want, tc.ok)
			}
		})
	}
}

// TestSingle: the one episode's span when the census can hold only one.
func TestSingle(t *testing.T) {
	for name, tc := range map[string]struct {
		files []string
		want  EpisodeSpan
		ok    bool
	}{
		"one episode":                     {[]string{"Show S01E07.mkv"}, EpisodeSpan{1, 7, 7}, true},
		"one episode beside an untokened": {[]string{"Show S01E07.mkv", "Interview.mkv"}, EpisodeSpan{}, false},
		"episode zero":                    {[]string{"Show S01E00.mkv"}, EpisodeSpan{}, false},
		"two episodes":                    {[]string{"Show S01E07.mkv", "Show S01E08.mkv"}, EpisodeSpan{}, false},
		"one number on two discs":         {[]string{"Disc 1/Show - 01.mkv", "Disc 2/Show - 01.mkv"}, EpisodeSpan{}, false},
	} {
		e := EpisodesOf(filesNamed(tc.files...))
		if got, ok := e.Single(); got != tc.want || ok != tc.ok {
			t.Errorf("%s: Single = %v, %v, want %v, %v", name, got, ok, tc.want, tc.ok)
		}
	}
}
