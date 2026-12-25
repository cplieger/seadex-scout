// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

package extract

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

var testNumbers = []string{"season", "episode", "absoluteepisode"}

func TestMark(t *testing.T) {
	for _, tc := range []struct {
		in, pattern string
		sites       []site
		spells      []string
	}{
		{ // a prefix, then a loop whose slot holds a quantified letter
			in:      `^(?:\W*«S»(?<season>\d{1,2})(?:«e{1,2}»(?<episode>\d{2}))+){2,}`,
			pattern: `^(?:\W*(?<_m0>S)(?<season>\d{1,2})(?:(?<_m1>e{1,2})(?<episode>\d{2}))+){2,}`,
			sites:   []site{{"season", []int{0}}, {"episode", []int{1}}},
			spells:  []string{"", ""},
		},
		{ // a slot before a loop joins the chain of the site inside it, across a ) and a (?:
			in:      `(?:[-_. ]«\[»)(?:«(?:-?)»(?<absoluteepisode>\d{2}))+`,
			pattern: `(?:[-_. ](?<_m0>\[))(?:(?<_m1>(?:-?))(?<absoluteepisode>\d{2}))+`,
			sites:   []site{{"absoluteepisode", []int{1, 0}}},
			spells:  []string{"[", "-"},
		},
		{ // an assertion's content is not read
			in:      `(?:\[«Cap»)(?:«(?<![(\d])[-_. ]+»(?<season>\d{1,2}))+`,
			pattern: `(?:\[(?<_m0>Cap))(?:(?<_m1>(?<![(\d])[-_. ]+)(?<season>\d{1,2}))+`,
			sites:   []site{{"season", []int{1, 0}}},
			spells:  []string{"", "-"},
		},
		{ // [^]], (?> and \k<sep> outside slots read as .NET reads them
			in:      `(?<title>[^]]+?)(?<sep>-?)\k<sep>«x»(?<episode>\d)(?>[-._ ])`,
			pattern: `(?<title>[^]]+?)(?<sep>-?)\k<sep>(?<_m0>x)(?<episode>\d)(?>[-._ ])`,
			sites:   []site{{"episode", []int{0}}},
			spells:  []string{""},
		},
		{ // escaped marker runes are written
			in:      `«\#\-»(?<episode>\d)`,
			pattern: `(?<_m0>\#\-)(?<episode>\d)`,
			sites:   []site{{"episode", []int{0}}},
			spells:  []string{"#-"},
		},
		{ // a class member is written, a range's - is not
			in:      `«[a-c~]»(?<episode>\d)`,
			pattern: `(?<_m0>[a-c~])(?<episode>\d)`,
			sites:   []site{{"episode", []int{0}}},
			spells:  []string{"~"},
		},
		{ // a - after a shorthand class is a member
			in:      `«[\s-_e]»(?<episode>\d)`,
			pattern: `(?<_m0>[\s-_e])(?<episode>\d)`,
			sites:   []site{{"episode", []int{0}}},
			spells:  []string{"-"},
		},
		{ // \W beside letters every branch consumes; {01} is no optional quantifier
			in:      `«(?:(?:Part|Vol)\W?|\We{01}|[ex])»(?<season>\d)`,
			pattern: `(?<_m0>(?:(?:Part|Vol)\W?|\We{01}|[ex]))(?<season>\d)`,
			sites:   []site{{"season", []int{0}}},
			spells:  []string{""},
		},
		{ // a rune \W took never decides: a bare \W's letter decides first, a \W class writes the slot's runes
			in:      `«(?:\#|\We)»(?<episode>\d)«[#\W]»(?<season>\d)`,
			pattern: `(?<_m0>(?:\#|\We))(?<episode>\d)(?<_m1>[#\W])(?<season>\d)`,
			sites:   []site{{"episode", []int{0}}, {"season", []int{1}}},
			spells:  []string{"#", "#"},
		},
		{ // a chain steps over the opening of a group of two branches, never its end
			in:      `«x»(?:(?<episode>\d)|y)(?:a|b)«E»(?<season>\d)`,
			pattern: `(?<_m0>x)(?:(?<episode>\d)|y)(?:a|b)(?<_m1>E)(?<season>\d)`,
			sites:   []site{{"episode", []int{0}}, {"season", []int{1}}},
			spells:  []string{"", ""},
		},
		{ // a later branch's chain goes on before its group, as the first branch's does
			in:      `^«S»(?:(?<season>\d)Z|«-»(?<season>\d))$`,
			pattern: `^(?<_m0>S)(?:(?<season>\d)Z|(?<_m1>-)(?<season>\d))$`,
			sites:   []site{{"season", []int{0}}, {"season", []int{1, 0}}},
			spells:  []string{"", "-"},
		},
		{ // a branch of the whole pattern starts at its start
			in:      `«S»(?<season>\d)|«-»(?<episode>\d)`,
			pattern: `(?<_m0>S)(?<season>\d)|(?<_m1>-)(?<episode>\d)`,
			sites:   []site{{"season", []int{0}}, {"episode", []int{1}}},
			spells:  []string{"", "-"},
		},
	} {
		got, err := markPattern(tc.in, testNumbers)
		if err != nil {
			t.Errorf("%s: %v", tc.in, err)
			continue
		}
		if got.Pattern != tc.pattern || !reflect.DeepEqual(got.Sites, tc.sites) || !reflect.DeepEqual(got.Spells, tc.spells) {
			t.Errorf("%s:\n got %s %v %q\nwant %s %v %q", tc.in, got.Pattern, got.Sites, got.Spells, tc.pattern, tc.sites, tc.spells)
		}
	}
}

func TestMarkRefuses(t *testing.T) {
	for in, want := range map[string]string{
		`(?:«a)b»(?<episode>\d)`:                     "crosses a group edge",
		`«(?:a»b)(?<episode>\d)`:                     "crosses a group edge",
		`(?<=«S»)(?<season>\d)`:                      "sits inside an assertion",
		`(?!«x»)(?<season>\d)`:                       "sits inside an assertion",
		`(?:«S»|x)(?<season>\d)`:                     "in no site's chain",
		`(?:x|«S»)(?<season>\d)`:                     "in no site's chain",
		`a)«x»(?<episode>\d)`:                        "a ) that closes no group",
		`(a«x»(?<episode>\d)`:                        "an unclosed group",
		`«a|b»(?<episode>\d)`:                        "alternation",
		`«ab»?(?<episode>\d)`:                        "quantifier follows",
		`a«?b»(?<episode>\d)`:                        "starts with a quantifier",
		`«a«b»»(?<episode>\d)`:                       "unpaired «",
		`«a(?<episode>\d)`:                           "unclosed",
		`a»(?<episode>\d)`:                           "unpaired »",
		`^[«-»]«E»(?<episode>\d)`:                    "a slot edge inside [-]",
		`^a{1«2}»(?<episode>\d)`:                     "a slot edge inside {12}",
		`^\u4E«00»(?<episode>\d)`:                    `a slot edge inside \u4E00`,
		`«.»(?<episode>\d)`:                          "holds .",
		`«\d»(?<episode>\d)`:                         `holds \d`,
		`«\w»(?<episode>\d)`:                         `holds \w`,
		`«\b»(?<episode>\d)`:                         `holds \b`,
		`«[^-]»(?<episode>\d)`:                       "holds [^-]",
		`«[\d-]»(?<episode>\d)`:                      `holds [\d-]`,
		`«[0-9-]»(?<episode>\d)`:                     "holds [0-9-]",
		`«[A-z]»(?<episode>\d)`:                      "holds [A-z]",
		`«[\(-a]»(?<episode>\d)`:                     `holds [\(-a]`,
		`«\u4E00»(?<episode>\d)`:                     `holds \u4E00`,
		`«第»(?<episode>\d)`:                          "holds 第",
		`(?<s>-)«\k<s>»(?<episode>\d)`:               `holds \k<s>`,
		`«(?<sub>x)»(?<episode>\d)`:                  "holds the group (?<sub>",
		`«(?:\W|e)»(?<episode>\d)`:                   `holds a \W with no letter`,
		`«(?:Part|)\W-?»(?<episode>\d)`:              `holds a \W with no letter`,
		`«(?:|Part)\W-?»(?<episode>\d)`:              `holds a \W with no letter`,
		`«\W[e.]»(?<episode>\d)`:                     `holds a \W with no letter`,
		`«\We{0,1}»(?<episode>\d)`:                   `holds a \W with no letter`,
		`«#?[\W]»(?<episode>\d)`:                     `holds [\W], whose \W can take a marker rune another atom writes`,
		`«-?[\W]»(?<episode>\d)`:                     `holds [\W], whose \W can take a marker rune another atom writes`,
		"\U0001F600?«E»(?<episode>\\d)":              "outside the BMP",
		`«[\---a]»(?<episode>\d)`:                    `holds [\---a]`, // \- alone, then the range --a
		`«[_. ]»(?<episode>\d)`:                      "holds no letter and writes no marker rune or dash",
		`«x»y(?<episode>\d)`:                         "in no site's chain",
		`(?:«x»)?(?<episode>\d)`:                     "in no site's chain", // a quantified ) ends a chain
		`«x»(?<!a)(?<episode>\d)`:                    "in no site's chain",
		`«x»(?<title>a)(?<episode>\d)`:               "in no site's chain",
		`(?=(?<episode>\d))«E»(?<episode>\d)`:        "numeric group episode inside an assertion",
		`«E»(?<episode>(?<episode>\d)\d)`:            "numeric group episode inside a group of its name",
		`(?<_m0>x)«y»(?<episode>\d)`:                 "starts with _",
		`(a)\1«x»(?<episode>\d)`:                     `numbered backreference \1`,
		`(?<tag>a)«x»(?<episode>\d)\k<2>`:            `numbered backreference \k<2>`,
		`(?<2>a)«x»(?<episode>\d)`:                   "unsupported (? construct",
		`^\x4E«E»(?<episode>\d)`:                     `unsupported escape \x`,
		`«\p{L}»(?<episode>\d)`:                      `unsupported escape \p`,
		`[\b]«x»(?<episode>\d)`:                      `unsupported escape \b`,
		`^[a-z-[b]]«E»(?<episode>\d)`:                "a [ inside a class",
		`[a-\s]«x»(?<episode>\d)`:                    `a shorthand class or \- ends a range`,
		`[!-\-]«x»(?<episode>\d)`:                    `a shorthand class or \- ends a range`,
		"[a-\U0001F600]«x»(?<episode>\\d)":           "outside the BMP",
		`\uD83D«x»(?<episode>\d)`:                    "a surrogate escape",
		`«e{1,0}»(?<episode>\d)`:                     "a reversed count",
		`«e{2147483648}»(?<episode>\d)`:              "a count past Int32",
		`«e{1,2147483648}»(?<episode>\d)`:            "a count past Int32",
		`a{1,99999999999999999999}«x»(?<episode>\d)`: "a count past Int32",
		`(?i)«x»(?<episode>\d)`:                      "unsupported (? construct",
		`(?#note)«x»(?<episode>\d)`:                  "unsupported (? construct",
		`(?<n-m>a)«x»(?<episode>\d)`:                 "unsupported (? construct",
		`(?:a)(?-i:b)«x»(?<episode>\d)`:              "unsupported (? construct",
		`(?:a)(?(x)b|c)«x»(?<episode>\d)`:            "unsupported (? construct",
	} {
		_, err := markPattern(in, testNumbers)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err %v, want %q", in, err, want)
		}
	}
}

// TestScanClass pins the members of classes as .NET's ScanCharClass reads
// them.
func TestScanClass(t *testing.T) {
	for in, want := range map[string][]member{
		`[\---a]`:    {{lo: '-', hi: '-'}, {lo: '-', hi: 'a'}}, // an escaped - starts no range
		`[\--a]`:     {{lo: '-', hi: '-'}, {lo: '-', hi: '-'}, {lo: 'a', hi: 'a'}},
		`[\u0000-a]`: {{lo: 0, hi: 'a'}},
		`[\d-a]`:     {{short: 'd'}, {lo: '-', hi: '-'}, {lo: 'a', hi: 'a'}},
		`[]-a]`:      {{lo: ']', hi: 'a'}},
		`[^]a-]`:     {{lo: ']', hi: ']'}, {lo: 'a', hi: 'a'}, {lo: '-', hi: '-'}},
	} {
		got, err := scanClass(in, 0)
		if err != nil || got.text != in || got.negated != strings.HasPrefix(in, "[^") || !slices.Equal(got.class, want) {
			t.Errorf("%s: %q %v negated %v %v, want %v", in, got.text, got.class, got.negated, err, want)
		}
	}
}

func TestParseMarkers(t *testing.T) {
	got, err := ParseMarkers([]byte("# a note\n\n^«S»(?<season>\\d)\nplain\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{`^S(?<season>\d)`: `^«S»(?<season>\d)`, "plain": "plain"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if _, err := ParseMarkers([]byte("«a»b\na«b»\n")); err == nil {
		t.Error("a pattern annotated twice was accepted")
	}
}
