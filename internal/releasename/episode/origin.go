// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

package episode

import (
	"context"
	"errors"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/dlclark/regexp2/v2"
)

// origin is where one working rune came from: the byte range [start, end) in
// the name as given, or start -1 when a rewrite inserted it.
type origin struct{ start, end int }

var inserted = origin{start: -1, end: -1}

// text is the working text: its runes and each rune's origin. An empty text
// reports edge as its span: where it was cut, rewritten when a rewrite
// emptied it, or none when it is absent.
type text struct {
	runes []rune
	from  []origin
	edge  Span
}

// absent is the text of a group that did not match.
var absent = text{}

func newText(name string) text {
	t := text{runes: make([]rune, 0, len(name)), from: make([]origin, 0, len(name)), edge: Span{Origin: OriginGiven}}
	for i, r := range name {
		t.runes = append(t.runes, r)
		t.from = append(t.from, origin{start: i, end: i + utf8.RuneLen(r)})
	}
	return t
}

func (t text) String() string { return string(t.runes) }

func (t text) len() int { return len(t.runes) }

func (t text) slice(i, j int) text {
	s := text{runes: t.runes[i:j], from: t.from[i:j]}
	if i == j {
		s.edge = t.boundary(i)
	}
	return s
}

// span is the byte range of runes [i, j) when their origins form one forward,
// adjacent interval of the name with none inserted (the splice contract).
func (t text) span(i, j int) Span {
	if i == j {
		return t.boundary(i)
	}
	start, end := t.from[i].start, t.from[i].end
	if start < 0 {
		return Span{Origin: OriginRewritten}
	}
	for k := i + 1; k < j; k++ {
		if t.from[k].start != end {
			return Span{Origin: OriginRewritten}
		}
		end = t.from[k].end
	}
	return Span{Origin: OriginGiven, Start: start, End: end}
}

// boundary gives an empty capture at rune i a span only when the source
// boundary there is unique: the runes on both sides abut in the name, or one
// side is the text's edge and the other side is given. An empty text has the
// span it was cut at.
func (t text) boundary(i int) Span {
	if t.len() == 0 {
		return t.edge
	}
	left, right := -1, -1
	if i > 0 {
		left = t.from[i-1].end
	}
	if i < len(t.from) {
		right = t.from[i].start
	}
	switch {
	case i > 0 && i < len(t.from) && left >= 0 && left == right,
		i == 0 && right >= 0,
		i == len(t.from) && left >= 0:
		at := max(left, right)
		return Span{Origin: OriginGiven, Start: at, End: at}
	}
	return Span{Origin: OriginRewritten}
}

// builder assembles a rewritten text.
type builder struct{ t text }

// text is the rewritten text: an empty one has no offsets, and one past
// maxWorkingRunes refuses the name.
func (b *builder) text() (text, error) {
	if b.t.len() > maxWorkingRunes {
		return text{}, errLength
	}
	b.t.edge = Span{Origin: OriginRewritten}
	return b.t, nil
}

func (b *builder) copy(src text, i, j int) {
	b.t.runes = append(b.t.runes, src.runes[i:j]...)
	b.t.from = append(b.t.from, src.from[i:j]...)
}

func (b *builder) insert(rs []rune) {
	b.t.runes = append(b.t.runes, rs...)
	for range rs {
		b.t.from = append(b.t.from, inserted)
	}
}

// errBudget and errCanceled end a set's reading as a refusal.
var (
	errBudget   = errors.New("budget")
	errCanceled = errors.New("canceled")
	errLength   = errors.New("length")
)

// maxWorkingRunes caps the working text; a rewrite past it refuses the name.
const maxWorkingRunes = 1024

// clock bounds one set's reading: the caller's ctx and the set's own budget,
// if any.
type clock struct {
	ctx      context.Context
	deadline time.Time
}

func newClock(ctx context.Context, budget time.Duration) *clock {
	c := &clock{ctx: ctx}
	if budget > 0 {
		c.deadline = time.Now().Add(budget)
	}
	return c
}

// check is called before and after every engine call.
func (c *clock) check() error {
	if c.ctx.Err() != nil {
		return errCanceled
	}
	if !c.deadline.IsZero() && time.Now().After(c.deadline) {
		return errBudget
	}
	return nil
}

// engineErr maps an engine error (a match timeout) to a refusal.
func engineErr(err error) error {
	if err == nil {
		return nil
	}
	return errBudget
}

// match is one engine match with its groups, in working-text runes.
type match struct {
	m *regexp2.Match
}

func (m match) group(name string) *regexp2.Group { return m.m.GroupByName(name) }

// matches runs re over t and returns every match, left to right, as .NET's
// Matches does.
func (c *clock) matches(re *regex, t text) ([]match, error) {
	var out []match
	if err := c.check(); err != nil {
		return nil, err
	}
	m, err := re.re.FindRunesMatch(t.runes)
	for {
		if cerr := c.check(); cerr != nil {
			return nil, cerr
		}
		if err != nil {
			return nil, engineErr(err)
		}
		if m == nil {
			return out, nil
		}
		out = append(out, match{m: m})
		m, err = re.re.FindNextMatch(m)
	}
}

// first returns .NET's Match: the first match, or none.
func (c *clock) first(re *regex, t text) (match, bool, error) {
	if err := c.check(); err != nil {
		return match{}, false, err
	}
	m, err := re.re.FindRunesMatch(t.runes)
	if cerr := c.check(); cerr != nil {
		return match{}, false, cerr
	}
	if err != nil {
		return match{}, false, engineErr(err)
	}
	return match{m: m}, m != nil, nil
}

func (c *clock) isMatch(re *regex, t text) (bool, error) {
	_, ok, err := c.first(re, t)
	return ok, err
}

// replace is .NET's Regex.Replace(input, template), keeping each rune's origin:
// template literals are inserted, a group reference copies the group's last
// capture with its origins.
func (c *clock) replace(re *regex, t text) (text, bool, error) {
	return c.replaceFunc(re, t, func(b *builder, m match) {
		for _, p := range re.tmpl {
			if p.group < 0 {
				b.insert(p.lit)
				continue
			}
			g := m.m.GroupByNumber(p.group)
			if g != nil && len(g.Captures) > 0 {
				b.copy(t, g.RuneIndex, g.RuneIndex+g.RuneLength)
			}
		}
	})
}

// replaceFunc is .NET's Regex.Replace(input, evaluator): each match is
// replaced by what emit writes. It reports whether any match was found.
func (c *clock) replaceFunc(re *regex, t text, emit func(*builder, match)) (text, bool, error) {
	ms, err := c.matches(re, t)
	if err != nil || len(ms) == 0 {
		return t, false, err
	}
	var b builder
	at := 0
	for _, m := range ms {
		b.copy(t, at, m.m.RuneIndex)
		emit(&b, m)
		at = m.m.RuneIndex + m.m.RuneLength
		if b.t.len() > maxWorkingRunes {
			return t, false, errLength
		}
	}
	b.copy(t, at, t.len())
	out, err := b.text()
	return out, err == nil, err
}

// keep copies a match's own runes, the evaluator that returns m.Value.
func keep(t text) func(*builder, match) {
	return func(b *builder, m match) { b.copy(t, m.m.RuneIndex, m.m.RuneIndex+m.m.RuneLength) }
}

// replaceRunes is string.Replace for one rune with another, rune for rune.
func replaceRunes(t text, from, to rune) text {
	if !slices.Contains(t.runes, from) {
		return t
	}
	out := text{runes: slices.Clone(t.runes), from: t.from, edge: t.edge}
	for i, r := range out.runes {
		if r == from {
			out.runes[i] = to
		}
	}
	return out
}

// replaceAll is string.Replace(old, new) with an ordinal search; each
// occurrence is rebuilt by build from the occurrence's runes.
func replaceAll(t text, old []rune, build func(b *builder, occ text)) (text, error) {
	if len(old) == 0 {
		return t, nil
	}
	var b builder
	at, found := 0, false
	for i := 0; i+len(old) <= t.len(); {
		if !slices.Equal(t.runes[i:i+len(old)], old) {
			i++
			continue
		}
		found = true
		b.copy(t, at, i)
		build(&b, t.slice(i, i+len(old)))
		i += len(old)
		at = i
	}
	if !found {
		return t, nil
	}
	b.copy(t, at, t.len())
	return b.text()
}

// reverse reverses the first n runes and keeps the rest, origins permuted.
func reverse(t text, n int) text {
	out := text{runes: slices.Clone(t.runes), from: slices.Clone(t.from), edge: t.edge}
	slices.Reverse(out.runes[:n])
	slices.Reverse(out.from[:n])
	return out
}

// trimText is string.Trim: it drops the runes cut reports from both ends.
func trimText(t text, cut func(rune) bool) text {
	i, j := 0, t.len()
	for i < j && cut(t.runes[i]) {
		i++
	}
	for j > i && cut(t.runes[j-1]) {
		j--
	}
	return t.slice(i, j)
}
