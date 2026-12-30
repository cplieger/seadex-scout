// Package tagfilter owns the operator's SeaDex-tag exclusion policy: which
// tags remove a release from which recommendation surface. It is the ONE home
// of that decision, so the daemon's findings, the audit report, and the
// Torznab feed ask the same question instead of each applying its own
// hardcoded rule.
package tagfilter

import (
	"cmp"
	"iter"
	"slices"
	"strings"

	"github.com/cplieger/go/core/textsafe"
)

// Surface is one recommendation surface a tag can be excluded from. The zero
// value is deliberately not a surface, so an unset field cannot silently mean
// "findings"; use ParseSurface or the exported constants.
type Surface int

const (
	surfaceNone Surface = iota
	// SurfaceFindings is the daemon's compare pass: the release findings it
	// judges.
	SurfaceFindings
	// SurfaceReport is the on-demand audit report's best/alt classification.
	SurfaceReport
	// SurfaceFeed is the Torznab surface: the search curation set and the
	// synthesized RSS journal.
	SurfaceFeed
)

// surfaceOrder is the canonical surface order, and surfaceNames their wire
// (config-file) spellings. Both are the vocabulary config validation reports
// to the operator, so they live beside the constants rather than in the config
// package.
var (
	surfaceOrder = [...]Surface{SurfaceFindings, SurfaceReport, SurfaceFeed}
	surfaceNames = map[Surface]string{
		SurfaceFindings: "findings",
		SurfaceReport:   "report",
		SurfaceFeed:     "feed",
	}
)

func (s Surface) name() string {
	if name, ok := surfaceNames[s]; ok {
		return name
	}
	return "invalid"
}

// SurfaceNames returns the valid surface spellings in canonical order. It is
// the valid set a configuration error names, so the vocabulary is stated once.
func SurfaceNames() []string {
	out := make([]string, 0, len(surfaceOrder))
	for _, s := range surfaceOrder {
		out = append(out, s.name())
	}
	return out
}

// ParseSurface resolves a stored surface spelling (trimmed, case-insensitive)
// to its Surface. ok is false for any other spelling.
func ParseSurface(name string) (s Surface, ok bool) {
	want := Canonical(name)
	if want == "" {
		return surfaceNone, false
	}
	for _, candidate := range surfaceOrder {
		if candidate.name() == want {
			return candidate, true
		}
	}
	return surfaceNone, false
}

// key is one (tag, surface) exclusion. Flattening the policy into a single set
// keeps Excludes a single map lookup per tag and makes per-surface
// independence structural: excluding a tag on one surface says nothing about
// the others.
type key struct {
	tag     string
	surface Surface
}

// Filter is the exclusion policy. The zero value is valid and excludes
// nothing, which is both the default configuration and the behaviour every
// consumer gets when no policy is threaded through.
type Filter struct {
	excluded map[key]struct{}
}

// New builds a Filter from a per-tag surface list, as the Filters part's
// exclude_tags spells it. Tag keys are canonicalized (trimmed, lowercased) and their surface
// lists unioned, so two case variants of one tag combine rather than one
// overwriting the other.
func New(bySurface map[string][]Surface) Filter {
	var excluded map[key]struct{}
	// Insertion order is irrelevant: excluded is a set, so any iteration
	// order yields the same policy (which is also what unions two case
	// variants of one tag instead of letting one overwrite the other).
	for tag, surfaces := range bySurface {
		canon := Canonical(tag)
		if canon == "" {
			continue
		}
		for _, s := range surfaces {
			if _, ok := surfaceNames[s]; !ok {
				continue
			}
			if excluded == nil {
				excluded = make(map[key]struct{})
			}
			excluded[key{tag: canon, surface: s}] = struct{}{}
		}
	}
	return Filter{excluded: excluded}
}

// Excludes reports whether a release carrying these SeaDex tags is excluded
// from surface s. It is false for every surface when the policy is empty (the
// default), and matching is exact and case-insensitive per tag - a tag that
// merely contains a configured tag does not match.
func (f Filter) Excludes(tags []string, s Surface) bool {
	if len(f.excluded) == 0 {
		return false
	}
	for _, tag := range tags {
		canon := Canonical(tag)
		if canon == "" {
			continue
		}
		if _, ok := f.excluded[key{tag: canon, surface: s}]; ok {
			return true
		}
	}
	return false
}

// Len reports how many (tag, surface) exclusions the policy holds; zero is the
// zero Filter, which excludes nothing on every surface. It exists so the
// composition root can echo the configured policy at startup.
func (f Filter) Len() int { return len(f.excluded) }

// Canonical is the one normalization both sides of a match go through:
// each unsafe rune read as a space (textsafe.SanitizeSingleLine), then
// trimmed and lowercased, so matching is exact and case-insensitive. The tag
// census keys its rows by it, so a census row, a filter key and the tag the
// wire answers are one string.
func Canonical(tag string) string {
	return strings.ToLower(strings.TrimSpace(textsafe.SanitizeSingleLine(tag)))
}

// MaxTagLen is the longest Canonical tag, in bytes, that a filter may name;
// the census leaves longer tags out because no filter can name them.
const MaxTagLen = 64

// TagCount is one tag census row.
type TagCount struct {
	// Key is the tag's Canonical form.
	Key string
	// Label is the spelling the most torrents carry, sanitized and trimmed as
	// Canonical does but not lowercased, ties going to the lowest in byte order.
	Label string
	// Torrents counts the torrents carrying the tag in any case.
	Torrents int
}

// Census counts, per canonical tag, the torrents whose tag list holds it. Each
// element of torrents is one torrent's tags. Tags blank or over MaxTagLen in
// Canonical form are not counted. Rows come most used first, then by Key; an empty
// census is nil.
func Census(torrents iter.Seq[[]string]) []TagCount {
	c := censusCounter{
		byKey:  map[string]*tagTally{},
		labels: map[string]struct{}{},
		keys:   map[string]struct{}{},
	}
	for tags := range torrents {
		c.add(tags)
	}
	if len(c.byKey) == 0 {
		return nil
	}
	rows := make([]TagCount, 0, len(c.byKey))
	for key, t := range c.byKey {
		rows = append(rows, TagCount{Key: key, Label: mostCarried(t.spellings), Torrents: t.torrents})
	}
	slices.SortFunc(rows, func(a, b TagCount) int {
		if byUse := cmp.Compare(b.Torrents, a.Torrents); byUse != 0 {
			return byUse
		}
		return strings.Compare(a.Key, b.Key)
	})
	return rows
}

type tagTally struct {
	spellings map[string]int
	torrents  int
}

// censusCounter tallies torrents one at a time; labels and keys hold the
// spellings and keys already counted for the current torrent.
type censusCounter struct {
	byKey  map[string]*tagTally
	labels map[string]struct{}
	keys   map[string]struct{}
}

func (c *censusCounter) add(tags []string) {
	clear(c.labels)
	clear(c.keys)
	for _, tag := range tags {
		key := Canonical(tag)
		if key == "" || len(key) > MaxTagLen {
			continue
		}
		label := strings.TrimSpace(textsafe.SanitizeSingleLine(tag))
		t := c.byKey[key]
		if t == nil {
			t = &tagTally{spellings: map[string]int{}}
			c.byKey[key] = t
		}
		if _, dup := c.labels[label]; !dup {
			c.labels[label] = struct{}{}
			t.spellings[label]++
		}
		if _, dup := c.keys[key]; !dup {
			c.keys[key] = struct{}{}
			t.torrents++
		}
	}
}

func mostCarried(spellings map[string]int) string {
	best, bestN := "", 0
	for label, n := range spellings {
		if n > bestN || (n == bestN && label < best) {
			best, bestN = label, n
		}
	}
	return best
}
