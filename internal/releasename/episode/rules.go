// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

package episode

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/dlclark/regexp2/v2"
)

const (
	ignoreCase       = regexp2.IgnoreCase
	ignoreWhitespace = regexp2.IgnorePatternWhitespace

	// matchTimeout bounds one engine call. regexp2 checks its clock about
	// every 100 ms, so a call can overrun it by that much.
	matchTimeout = 100 * time.Millisecond
)

// pattern is one Regex or RegexReplace constructor from a donor file.
type pattern struct {
	expr    string
	marked  string   // a report pattern with its marker slots as groups _m<N> (testdata/markers.txt); compiled in place of expr
	repl    string   // the replacement template, when replace is set
	spells  []string // per slot N, the marker runes ('-', '[', '#', '~') it writes as literals
	sites   []site   // each numeric group occurrence with a slot before it
	line    int      // donor line of the pattern literal
	opts    regexp2.RegexOptions
	replace bool
}

// site is one occurrence of a numeric group with a slot before it: its
// slots, nearest first.
type site struct {
	group string
	chain []int
}

// table is one rule set's donor data, as the extraction test generates it.
type table struct {
	commit string

	preSubstitution []pattern
	reportTitle     []pattern
	rejectHashed    []pattern
	seasonFolder    []pattern
	numbers         []string
	mediaExtensions []string

	reversedTitle, normalize, percent, fileExtension, simpleTitle      pattern
	websitePrefix, websitePostfix, sixDigitAirDate, cleanTorrentSuffix pattern
	cleanQualityBrackets, yearInTitle, requestInfo                     pattern

	// v5 only: the daily decode's month names, ParseSeasonTitle's regexes, and
	// RemoveDiacritics' providers in registration order
	shortMonths                                                     map[string]int
	diacritics, additionalDiacritics                                map[rune]string
	animeSpecialMarker, animeSeasonReleaseMetadata, duplicateSpaces pattern

	qualityVersion, qualityRawHD, qualitySource, qualityResolution pattern
	qualityAltResolution, qualityCodec, qualityOtherSource         pattern
	qualityAnimeBluray, qualityAnimeWebDL, qualityRemux            pattern

	set Set
}

// regex is a compiled pattern with its parsed replacement template and its
// marker slots.
type regex struct {
	re    *regexp2.Regexp
	tmpl  []piece
	slots []slot
	sites []site
	line  int
}

// slot is one marker slot of a marked pattern: its group and the marker
// runes it writes.
type slot struct {
	group, spells string
}

// piece is one part of a replacement template: literal text, or a group.
type piece struct {
	lit   []rune
	group int // the group number; -1 for a literal
}

func compile(p *pattern, timeout time.Duration) (*regex, error) {
	expr := p.expr
	if p.marked != "" {
		expr = p.marked
	}
	re, err := regexp2.Compile(expr, p.opts)
	if err != nil {
		return nil, fmt.Errorf("line %d: %w", p.line, err)
	}
	re.MatchTimeout = timeout
	r := &regex{re: re, line: p.line, sites: p.sites}
	for n, spells := range p.spells {
		r.slots = append(r.slots, slot{group: "_m" + strconv.Itoa(n), spells: spells})
	}
	if p.replace {
		if r.tmpl, err = parseTemplate(re, p.repl); err != nil {
			return nil, fmt.Errorf("line %d: %w", p.line, err)
		}
	}
	return r, nil
}

func mustCompile(p *pattern, timeout time.Duration) *regex {
	r, err := compile(p, timeout)
	if err != nil {
		panic("episode: " + err.Error())
	}
	return r
}

func mustCompileAll(ps []pattern, timeout time.Duration) []*regex {
	out := make([]*regex, len(ps))
	for i := range ps {
		out[i] = mustCompile(&ps[i], timeout)
	}
	return out
}

// parseTemplate reads a .NET replacement template that uses literal text,
// ${name}, $N and $$ only; the extraction test holds every donor template to
// that. A reference to a group the pattern lacks is an error, where .NET
// would copy the text literally, so no such template is ever run.
func parseTemplate(re *regexp2.Regexp, t string) ([]piece, error) {
	var out []piece
	var lit []rune
	rs := []rune(t)
	for i := 0; i < len(rs); i++ {
		if rs[i] != '$' || i+1 == len(rs) {
			lit = append(lit, rs[i])
			continue
		}
		group, n, err := templateGroup(re, rs[i+1:])
		if err != nil {
			return nil, fmt.Errorf("template %q: %w", t, err)
		}
		if group < 0 {
			lit = append(lit, '$')
		} else {
			if lit != nil {
				out = append(out, piece{lit: lit, group: -1})
				lit = nil
			}
			out = append(out, piece{group: group})
		}
		i += n
	}
	if lit != nil {
		out = append(out, piece{lit: lit, group: -1})
	}
	return out, nil
}

// templateGroup reads the reference after a $: the group it names and the
// runes it took, or group -1 for $$. A run of digits is one group number, as
// in .NET.
func templateGroup(re *regexp2.Regexp, rest []rune) (group, n int, err error) {
	switch {
	case rest[0] == '$':
		return -1, 1, nil
	case rest[0] == '{':
		end := slices.Index(rest, '}')
		if end < 0 {
			return 0, 0, errors.New("unclosed ${")
		}
		g := re.GroupNumberFromName(string(rest[1:end]))
		if g < 0 {
			return 0, 0, fmt.Errorf("no group %q", string(rest[1:end]))
		}
		return g, end + 1, nil
	case rest[0] >= '0' && rest[0] <= '9':
		for n < len(rest) && rest[n] >= '0' && rest[n] <= '9' {
			n++
		}
		g, err := strconv.Atoi(string(rest[:n]))
		if err != nil || re.GroupNameFromNumber(g) == "" {
			return 0, 0, fmt.Errorf("no group %s", string(rest[:n]))
		}
		return g, n, nil
	}
	return 0, 0, fmt.Errorf("unsupported $%c", rest[0])
}
