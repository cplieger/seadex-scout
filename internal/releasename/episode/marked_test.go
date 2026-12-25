// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

package episode

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dlclark/regexp2/v2"
)

// TestMarkedMatches: every report rule's marked pattern, which the reader
// runs, matches as its donor pattern does: the same matches, and for every
// donor group the same captures in order. The titles are the simple titles
// of every oracle name, span seed and marker pin, and of each with its last
// rune cut and with a 0 after its first digit, which move the rules' numeric
// boundaries; each marked rule matches its pins' titles (TestMarkerSites'
// census). It runs with no match timeout; TestMarkedMatchesInBudget repeats it
// with the production one. A race build takes every eighth name, one after
// another: with all of them it kept every processor busy for minutes, and
// other packages' tests of the reader's time budget failed. Only new rule
// tables can break this test, so run it without -race after generating them.
func TestMarkedMatches(t *testing.T) {
	shards := 4
	if underRace {
		shards = 1
	}
	markedMatches(t, regexp2.DefaultMatchTimeout, shards)
}

func markedMatches(t *testing.T, timeout time.Duration, shards int) {
	t.Helper()
	for _, spec := range specs {
		t.Run(spec.set, func(t *testing.T) {
			v := newRules(spec.tbl, timeout)
			donors := make([]*regex, len(spec.tbl.reportTitle))
			for i := range spec.tbl.reportTitle {
				p := &spec.tbl.reportTitle[i]
				donors[i] = mustCompile(&pattern{expr: p.expr, opts: p.opts, line: p.line}, timeout)
			}
			names := markedNames(t, spec)
			if underRace {
				var some []string
				for i := 0; i < len(names); i += 8 {
					some = append(some, names[i])
				}
				names = some
			}
			for sh := range shards {
				t.Run(strconv.Itoa(sh), func(t *testing.T) {
					t.Parallel()
					for k := sh; k < len(names); k += shards {
						compareMarked(t, v, donors, names[k])
					}
				})
			}
		})
	}
}

func markedNames(t *testing.T, spec tableSpec) []string {
	t.Helper()
	names := slices.Clone(spanSeeds)
	for _, pins := range markerPins {
		for _, pin := range pins {
			names = append(names, pin.name)
		}
	}
	for _, f := range spec.oracle {
		for _, row := range readOracle(t, spec.set, f) {
			names = append(names, row.cells["title"])
		}
	}
	for _, n := range slices.Clone(names) {
		if _, size := utf8.DecodeLastRuneInString(n); size > 0 {
			names = append(names, n[:len(n)-size])
		}
		if k := strings.IndexFunc(n, isASCIIDigit); k >= 0 {
			names = append(names, n[:k+1]+"0"+n[k+1:])
		}
	}
	return names
}

func compareMarked(t *testing.T, v *rules, donors []*regex, name string) {
	t.Helper()
	if _, refused := Refuses(name); refused {
		return
	}
	c := newClock(t.Context(), 0)
	ts, ok, err := v.titles(c, name)
	if err != nil {
		t.Fatalf("%q: %v", name, err)
	}
	if !ok {
		return
	}
	for i, donor := range donors {
		want, err := c.matches(donor, ts.simple)
		if err != nil {
			t.Fatalf("%q, rule line %d: donor %v", name, donor.line, err)
		}
		got, err := c.matches(v.reportTitle[i], ts.simple)
		if err != nil {
			t.Fatalf("%q, rule line %d: marked %v", name, donor.line, err)
		}
		if diff := matchDiff(donor.re, want, got); diff != "" {
			t.Errorf("%q, rule line %d: %s", name, donor.line, diff)
		}
	}
}

func isASCIIDigit(r rune) bool { return r >= '0' && r <= '9' }

// matchDiff says how two match lists differ in their matches or in any
// donor group's captures; "" when they agree.
func matchDiff(donor *regexp2.Regexp, want, got []match) string {
	if len(want) != len(got) {
		return "match count differs"
	}
	for k := range want {
		if want[k].m.RuneIndex != got[k].m.RuneIndex || want[k].m.RuneLength != got[k].m.RuneLength {
			return "match " + want[k].m.String() + " differs"
		}
		for _, name := range donor.GetGroupNames() {
			if !slices.Equal(spans(captures(want[k], name)), spans(captures(got[k], name))) {
				return "group " + name + " differs"
			}
		}
	}
	return ""
}

func spans(cs []regexp2.Capture) [][2]int {
	out := make([][2]int, len(cs))
	for i, c := range cs {
		out[i] = [2]int{c.RuneIndex, c.RuneLength}
	}
	return out
}
