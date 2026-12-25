// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

package episode

import (
	"errors"
	"testing"
)

// TestContainsIgnoreCase pins the culture compare: the ASCII answer where
// every rune is certified and no match touches another rune, a refusal
// otherwise. The runes are ones Sonarr's recorded answers reject (ignored,
// or read as a letter of the needle) or certify.
func TestContainsIgnoreCase(t *testing.T) {
	for _, tc := range []struct {
		in     string
		want   bool
		refuse bool
	}{
		{in: "Show Special", want: true},
		{in: "SHOW.SPECIALS", want: true},
		{in: "Show Season 1"},
		{in: "Show Spe-cial'"},
		{in: "Show \uff33pecial"},                     // fullwidth S: ICU keeps width distinct
		{in: " (1999\u20132003)[Catal\u00e1n][PACK]"}, // en dash, a with acute
		{in: "[Grp] \u9032\u6483\u306e\u5de8\u4eba S01"},
		{in: "Show Special \u0301", want: true},  // a mark after a space ends no letter
		{in: "Show Spec\u200bial", refuse: true}, // format characters ICU ignores
		{in: "Show.S01.Sp\u061cecial", refuse: true},
		{in: "Show.S01.Spe\u180ecial", refuse: true},
		{in: "Show.S01.Sp\u0640ecial", refuse: true}, // tatweel
		{in: "Show.S01.Spe\u00adcial", refuse: true}, // soft hyphen
		{in: "Show.S01.Specia\u1ddd", refuse: true},  // a combining l that supplies the last letter
		{in: "Show.S01.\u24e2pecial", refuse: true},  // circled s
		{in: "Show.S01.Special\ufe0f", refuse: true}, // variation selector
		{in: "Show Special\u0301", refuse: true},     // a mark on the last letter
		{in: "Show \u9032Special", refuse: true},     // a match touching another rune
		{in: "Show Special\t", refuse: true},
		{in: "Show \u1de4pecial"},       // a combining s joins the space before it
		{in: "Show \u9032\u1de4pecial"}, // or the letter before it
		{in: "Show \u9032\u0301 Special", want: true},
		{in: "Show\t\u1de4pecial", refuse: true}, // after a control it joins nothing
		{in: "Show \u2028\u1de4pecial", refuse: true},
		{in: "\u1de4pecial", refuse: true},
	} {
		got, err := containsIgnoreCase(newText(tc.in), "special")
		switch {
		case tc.refuse && !errors.Is(err, errRune):
			t.Errorf("%q: %v, %v; want refused", tc.in, got, err)
		case !tc.refuse && (err != nil || got != tc.want):
			t.Errorf("%q: %v, %v; want %v", tc.in, got, err, tc.want)
		}
	}
}

// TestDecide pins the decision over a number's slot captures, nearest
// first: a letter run decides by the table, then a marker rune the slot
// writes, then a dash it writes; a rune its slot does not write counts for
// nothing. The number starts at rune 10.
func TestDecide(t *testing.T) {
	slot := func(text, spells string, at int) slotText {
		return slotText{runes: []rune(text), spells: spells, at: at}
	}
	for _, tc := range []struct {
		name  string
		caps  []slotText
		form  Form
		start int
	}{
		{"s", []slotText{slot("S", "", 9)}, FormSPrefix, 9},
		{"e", []slotText{slot(".e", "", 8)}, FormEPrefix, 9},
		{"ee", []slotText{slot("EE", "", 8)}, FormEPrefix, 8},
		{"xe", []slotText{slot("xE", "", 8)}, FormEPrefix, 8},
		{"ep", []slotText{slot("EP.", "", 7)}, FormEPrefix, 7},
		{"last run", []slotText{slot("S.EP", "", 5)}, FormEPrefix, 5},
		{"x", []slotText{slot("x", "", 9)}, FormX, 9},
		{"xx", []slotText{slot("xx", "", 8)}, FormX, 8},
		{"ex", []slotText{slot("ex", "", 8)}, FormX, 8},
		{"other letter", []slotText{slot("P", "", 9)}, FormOther, 9},
		{"word", []slotText{slot("Part#", "#", 5)}, FormWord, 5},
		{"joining word", []slotText{slot(" en ", "", 6)}, FormDash, 10},
		{"outer letters", []slotText{slot(".", "-", 9), slot("Cap", "", 6)}, FormWord, 6},
		{"letters before a symbol", []slotText{slot("#", "#", 9), slot("Episode ", "", 1)}, FormWord, 1},
		{"symbol", []slotText{slot("-", "-", 9), slot(" [", "-[", 7)}, FormBracket, 8},
		{"unwritten symbol", []slotText{slot(" #", "-", 8)}, FormBare, 10},
		{"dash", []slotText{slot(" - ", "-", 7)}, FormDash, 10},
		{"unwritten dash", []slotText{slot("-", "", 9)}, FormBare, 10},
		{"filler", []slotText{slot(".", "-", 9)}, FormBare, 10},
	} {
		got := decide(tc.caps, 10)
		if got.form != tc.form || got.start != tc.start {
			t.Errorf("%s: form %v from %d, want %v from %d", tc.name, got.form, got.start, tc.form, tc.start)
		}
	}
}
