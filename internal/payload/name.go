package payload

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/releasename/episode"
)

// NameReading is what one path component states: the marks of its seasons and
// episodes, and which of them is its episode.
type NameReading struct {
	// Marks are in order, each with the version behind it ("05v2").
	Marks []episode.Mark
	// Span is the episode's, when SpanOK: a decimal, episode 0 and a range that
	// runs backwards or past maxSpanEpisodes have none.
	Span EpisodeSpan
	// At is the episode's place in Marks, negative for a name that states none.
	At int
	// Season is the one the episode is stated in, else AbsoluteSeason: also for a
	// number that may count in a season beside it or in the show ("Season 2 37").
	Season int
	// number is the end of the episode's mark without its version.
	number int
	SpanOK bool
	// bare: the number can be the title's own ("Mob Psycho 100").
	bare bool
}

// Stated reports whether the name states an episode.
func (n *NameReading) Stated() bool { return n.At >= 0 }

// absolute reports whether the episode is a number with no season.
func (n *NameReading) absolute() bool { return n.Season == AbsoluteSeason }

// ReadName reads one path component without its extension. A number that can be
// the title's own is an episode only with counted (FileEpisode.Counted).
func ReadName(name string, counted bool) NameReading {
	n := readName(name)
	n.believe(counted)
	return n
}

// believe takes a bare number out of the reading unless counted.
func (n *NameReading) believe(counted bool) {
	if n.bare && !counted && n.Stated() {
		n.Marks, n.At, n.Span, n.SpanOK = slices.Delete(n.Marks, n.At, n.At+1), -1, EpisodeSpan{}, false
	}
}

func readName(name string) NameReading {
	r := episode.Read(name)
	n := NameReading{Marks: r.Marks, At: -1, Season: AbsoluteSeason}
	span := EpisodeSpan{Season: AbsoluteSeason, First: r.Absolute.First, Last: r.Absolute.Last}
	if last := len(r.Episodes) - 1; last >= 0 {
		span = EpisodeSpan(r.Episodes[last])
	}
	several := false
	if len(r.Episodes) > 0 || r.HasAbsolute {
		n.At, several = episodeMark(name, &r)
	}
	if n.Stated() {
		m := n.Marks[n.At]
		n.Season, n.number = span.Season, m.To
		n.bare = r.Bare && !strings.HasSuffix(strings.ReplaceAll(name[:m.From], "_", " "), " - ")
		if n.SpanOK = span.valid() && !several && !backwards(name, m, span.First); n.SpanOK {
			n.Span = span
		}
	}
	if n.Stated() && n.absolute() && r.Extra != 0 && episode.Read(name[n.Marks[n.At].From:n.number]).Extra != 0 {
		// "OVA2" and "SP01" name an extra and no episode.
		n.Marks, n.At = slices.Delete(n.Marks, n.At, n.At+1), -1
	}
	for i, m := range n.Marks {
		n.Marks[i].To = versionEnd(name, m.To)
	}
	return n
}

// episodeMark is the place in r.Marks of the episode r states last: the last
// mark that holds its season too, else the last that states none. several: it
// names episodes that are no range ("S01E01E03").
func episodeMark(name string, r *episode.Reading) (at int, several bool) {
	if len(r.Marks) == 1 && len(r.Episodes) < 2 {
		return 0, false
	}
	at, whole := -1, false
	for i, m := range r.Marks {
		alone := episode.Read(name[m.From:m.To])
		switch {
		case len(r.Episodes) > 0 && len(alone.Episodes) > 0:
			at, whole, several = i, true, len(alone.Episodes) > 1
		case !whole && !alone.HasSeason:
			at = i
		}
	}
	return at, several
}

// backwards reports whether m goes on to a number below its first ("S01E09-E03",
// "S01E09-03"), a range the reader leaves out.
func backwards(name string, m episode.Mark, first int) bool {
	number := name[len(strings.TrimRight(name[:m.To], digits)):m.To]
	if rest, ok := strings.CutPrefix(name[m.To:], "-"); ok {
		number = cmp.Or(rest[:len(rest)-len(strings.TrimLeft(rest, digits))], number)
	}
	last, err := strconv.Atoi(number)
	return err == nil && last < first
}

const digits = "0123456789"

// versionEnd is the end of a version at offset i of name ("v2"), else i.
func versionEnd(name string, i int) int {
	if i >= len(name) || name[i]|0x20 != 'v' {
		return i
	}
	if n := len(name[i+1:]) - len(strings.TrimLeft(name[i+1:], digits)); n > 0 {
		return i + 1 + n
	}
	return i
}

// EpisodeSpan is the run of episodes one file's mark names: a season and its
// episode range, or Season AbsoluteSeason for a number with no season. First and
// Last are inclusive and equal for one episode.
type EpisodeSpan struct {
	Season, First, Last int
}

// AbsoluteSeason is the Season of a number with no season.
const AbsoluteSeason = -1

// maxSpanEpisodes bounds one mark's range: a name may hold four-digit numbers,
// and a consumer iterates every episode of a span.
const maxSpanEpisodes = 2000

func (s EpisodeSpan) valid() bool {
	return s.First > 0 && s.Last >= s.First && s.Last-s.First < maxSpanEpisodes
}
