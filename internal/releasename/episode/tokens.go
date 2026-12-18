// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

package episode

import (
	"slices"
	"strings"
	"unicode"

	"github.com/dlclark/regexp2/v2"
)

// captures is Groups[name].Captures; none for a group the pattern lacks.
func captures(m match, name string) []regexp2.Capture {
	if g := m.group(name); g != nil {
		return g.Captures
	}
	return nil
}

// success is Groups[name].Success.
func success(m match, name string) bool { return len(captures(m, name)) > 0 }

// groupString is Groups[name].Value: the last capture, or "".
func groupString(m match, name string) string {
	cs := captures(m, name)
	if len(cs) == 0 {
		return ""
	}
	return cs[len(cs)-1].String()
}

// groupText is Groups[name].Value as working text, origins kept; absent for
// a group that did not match.
func groupText(t text, m match, name string) text {
	cs := captures(m, name)
	if len(cs) == 0 {
		return absent
	}
	c := cs[len(cs)-1]
	return t.slice(c.RuneIndex, c.RuneIndex+c.RuneLength)
}

// endIndex is Sonarr's Group.EndIndex(): Index plus Length of the last
// capture, 0 for a group that did not match.
func endIndex(m match, name string) int {
	cs := captures(m, name)
	if len(cs) == 0 {
		return 0
	}
	return cs[len(cs)-1].RuneIndex + cs[len(cs)-1].RuneLength
}

func textOf(t text) Text {
	return Text{Value: t.String(), Span: t.span(0, t.len())}
}

// tokens lists every reported capture of every match, match by match, in the
// order groupCaptures names the groups.
func (v *rules) tokens(t text, re *regex, ms []match) []Token {
	var out []Token
	for _, m := range ms {
		var seasons []numberMark
		for _, gc := range groupCaptures {
			for _, c := range captures(m, gc.name) {
				i, j := c.RuneIndex, c.RuneIndex+c.RuneLength
				tok := Token{Capture: gc.capture, Raw: c.String(), Span: t.span(i, j)}
				if gc.number {
					tok.Number = v.number(gc.capture, tok.Raw)
					mk := re.numberMark(t, m, gc.capture, gc.name, i, seasons)
					if gc.capture == CaptureSeason {
						seasons = append(seasons, numberMark{form: mk.form, start: i, end: j})
					}
					tok.Form, tok.Marker = mk.form, t.span(mk.start, j)
				}
				out = append(out, tok)
			}
		}
	}
	return out
}

// numberMark reads the marker of the number at rune i of capture c (group
// g); an x-form episode's marker starts at the bare season it follows.
func (re *regex) numberMark(t text, m match, c Capture, g string, i int, seasons []numberMark) numberMark {
	mk := re.marker(t, m, g, i)
	if c == CaptureEpisode && mk.form == FormX {
		mk = mk.afterSeason(seasons)
	}
	return mk
}

// number is how the decode reads one numeric capture: ParseNumber for an
// episode, ParseDecimal for an absolute number, int.TryParse for the rest.
func (v *rules) number(c Capture, raw string) Number {
	switch c {
	case CaptureEpisode:
		n, err := v.parseNumber(raw)
		return Number{Int: n, OK: err == nil}
	case CaptureAbsolute:
		d, err := parseDecimal(raw)
		switch {
		case err != nil:
			return Number{}
		case d.integral():
			return Number{Int: d.int(), OK: true}
		}
		return Number{Decimal: raw, OK: true}
	}
	n, ok := tryParseInt32(raw)
	return Number{Int: n, OK: ok}
}

// numberMark is a number's form and where its marker starts, or, for a
// season, where the season starts and ends.
type numberMark struct {
	form       Form
	start, end int
}

// marker reads the form and marker start of the number at rune i of match m
// (group g) from its rule's slots, decided by decide: the captures of the
// site of g whose nearest slot captured up to i, then of each further slot
// of its chain that captured up to where the last one began, so a slot
// outside a loop joins only the loop's first iteration. A number with no
// such capture is bare.
func (re *regex) marker(t text, m match, g string, i int) numberMark {
	for _, s := range re.sites {
		if s.group != g {
			continue
		}
		var caps []slotText
		for end, k := i, 0; k < len(s.chain); k++ {
			sl := re.slots[s.chain[k]]
			c, ok := captureEndingAt(m, sl.group, end)
			if !ok {
				break
			}
			caps = append(caps, slotText{runes: t.runes[c.RuneIndex:end], at: c.RuneIndex, spells: sl.spells})
			end = c.RuneIndex
		}
		if len(caps) > 0 {
			return decide(caps, i)
		}
	}
	return numberMark{form: FormBare, start: i}
}

// slotText is one slot capture: its runes, where they start, and the marker
// runes its slot writes.
type slotText struct {
	spells string
	runes  []rune
	at     int
}

func captureEndingAt(m match, group string, end int) (regexp2.Capture, bool) {
	for _, c := range captures(m, group) {
		if c.RuneIndex+c.RuneLength == end {
			return c, true
		}
	}
	return regexp2.Capture{}, false
}

func decide(caps []slotText, i int) numberMark {
	if mk, ok := letterMark(caps, i); ok {
		return mk
	}
	if mk, ok := symbolMark(caps); ok {
		return mk
	}
	for _, c := range caps {
		if slices.Contains(c.runes, '-') && strings.ContainsRune(c.spells, '-') {
			return numberMark{form: FormDash, start: i}
		}
	}
	return numberMark{form: FormBare, start: i}
}

// letterMark: the nearest capture holding a letter decides by its last run.
func letterMark(caps []slotText, i int) (numberMark, bool) {
	for _, c := range caps {
		k := slices.IndexFunc(c.runes, unicode.IsLetter)
		if k < 0 {
			continue
		}
		f := runForm(lastRun(c.runes))
		if f == FormDash {
			return numberMark{form: f, start: i}, true
		}
		return numberMark{form: f, start: c.at + k}, true
	}
	return numberMark{}, false
}

// symbolMark: the nearest capture holding a marker rune its slot writes.
func symbolMark(caps []slotText) (numberMark, bool) {
	for _, c := range caps {
		for _, sym := range []struct {
			r rune
			f Form
		}{{'[', FormBracket}, {'#', FormHash}, {'~', FormTilde}} {
			if k := slices.Index(c.runes, sym.r); k >= 0 && strings.ContainsRune(c.spells, sym.r) {
				return numberMark{form: sym.f, start: c.at + k}, true
			}
		}
	}
	return numberMark{}, false
}

// lastRun is the last run of letters in rs, lower-cased.
func lastRun(rs []rune) string {
	j := len(rs)
	for j > 0 && !unicode.IsLetter(rs[j-1]) {
		j--
	}
	k := j
	for k > 0 && unicode.IsLetter(rs[k-1]) {
		k--
	}
	return strings.ToLower(string(rs[k:j]))
}

// runForm is the form a slot's last letter run gives: the letter that ends
// an e and x run decides between an E prefix and the x form (xE05, ex05);
// "en" joins two numbers as a dash does.
func runForm(run string) Form {
	switch {
	case run == "s":
		return FormSPrefix
	case run == "ep":
		return FormEPrefix
	case run == "en":
		return FormDash
	case strings.Trim(run, "ex") == "" && run[len(run)-1] == 'e':
		return FormEPrefix
	case strings.Trim(run, "ex") == "":
		return FormX
	case len([]rune(run)) == 1:
		return FormOther
	}
	return FormWord
}

// afterSeason starts an x form's marker at the season it follows when that
// season has no marker of its own (1x05, 1xx05).
func (mk numberMark) afterSeason(seasons []numberMark) numberMark {
	for _, s := range seasons {
		if s.end == mk.start && s.form == FormBare {
			mk.start = s.start
		}
	}
	return mk
}

// containsIgnoreCase is Sonarr's ContainsIgnoreCase (IndexOf with
// InvariantCultureIgnoreCase) for the needle "special", the one the
// recordings ask about, answered with an ASCII case-insensitive search.
// Sonarr's recorded answers (TestCultureTable) show that search gives ICU's
// answer when every rune of t is printable ASCII or in cultureRanges, no mark
// stands alone and no match touches any other rune; other text refuses the
// name.
func containsIgnoreCase(t text, needle string) (bool, error) {
	rs := t.runes
	for i, r := range rs {
		switch {
		case printable(r):
		case !inRanges(cultureRanges, r), loneMark(rs, i):
			return false, errRune
		}
	}
	lower := asciiLower(t.String())
	found := false
	for at := 0; at < len(lower); {
		i := strings.Index(lower[at:], needle)
		if i < 0 {
			break
		}
		i, j := at+i, at+i+len(needle)
		if i > 0 && !printable(rune(lower[i-1])) || j < len(lower) && !printable(rune(lower[j])) {
			return false, errRune
		}
		found, at = true, i+1
	}
	return found, nil
}

// loneMark reports a mark at rs[i] with no rune before it to join: at the
// start of the text or right after a control (UAX #29 GB4, GB5). The
// recordings ask every mark after a rune it joins; Sonarr reads a combining s
// after a tab, U+000B, U+0085 or U+2028 as an s.
func loneMark(rs []rune, i int) bool {
	return unicode.In(rs[i], unicode.M, unicode.Other_Grapheme_Extend) &&
		(i == 0 || unicode.In(rs[i-1], unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp))
}

// printable reports a printable ASCII rune.
func printable(r rune) bool { return r >= 0x20 && r <= 0x7E }

// asciiLower lower-cases the ASCII letters of s and keeps every other byte.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
