package indexer

import (
	"fmt"

	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// wantKind is the kind of placement a title seadex-scout writes is built for.
type wantKind uint8

const (
	wantSeason wantKind = iota + 1
	wantEpisodes
	wantAbsolute
)

// wanted is the placement a written title must read as.
type wanted struct {
	season      int // wantSeason and wantEpisodes; 0 is the specials
	first, last int // the episodes, or the absolute numbers
	kind        wantKind
}

// wantedPlacement is the placement a series title for t is built for, from
// the file census's numbers: a pack's season (packSeasonNumber), else the
// representative file's episode span under the entry's resolved season when
// it has one, an absolute number under resolved season 0 naming that
// specials episode. ok is false when the census pins no placement
// renderToken can write.
func wantedPlacement(t *seadex.Torrent, meta *EntryInfo) (wanted, bool) {
	var w wanted
	if isPack(t) {
		s, ok := packSeasonNumber(t, meta)
		if !ok {
			return wanted{}, false
		}
		w = wanted{kind: wantSeason, season: s}
	} else {
		span, ok := payload.Span(payload.EpisodeKeyBase(representativeFile(t.Files)))
		if !ok {
			return wanted{}, false
		}
		w = wanted{kind: wantEpisodes, season: span.Season, first: span.First, last: span.Last}
		switch {
		case span.Season == payload.AbsoluteSeason && meta.SeasonKnown && meta.Season == 0:
			w.season = 0
		case span.Season == payload.AbsoluteSeason:
			w = wanted{kind: wantAbsolute, first: span.First, last: span.Last}
		case meta.SeasonKnown:
			w.season = meta.Season
		}
	}
	if renderToken(w) == "" {
		return wanted{}, false
	}
	return w, true
}

// renderToken is the one writer of a placement token: S01, S01E05,
// S01E05-E06, or - 05 and - 123 for an absolute number below 1000. Any
// other placement has no token and gets "".
func renderToken(w wanted) string {
	switch {
	case w.season < 0 || w.kind != wantSeason && (w.first < 1 || w.last < w.first):
		return ""
	case w.kind == wantSeason:
		return fmt.Sprintf("S%02d", w.season)
	case w.kind == wantEpisodes && w.last == w.first:
		return fmt.Sprintf("S%02dE%02d", w.season, w.first)
	case w.kind == wantEpisodes:
		return fmt.Sprintf("S%02dE%02d-E%02d", w.season, w.first, w.last)
	case w.kind == wantAbsolute && w.first == w.last && w.first < 1000:
		return fmt.Sprintf("- %02d", w.first)
	default:
		return ""
	}
}

// numberSpan is where a line's placement token of w, written at byte at,
// starts and ends: the whole token, or the number alone for the absolute
// dash form, which Sonarr's rule marks so.
func numberSpan(w wanted, at int) (start, end int) {
	token := renderToken(w)
	if w.kind == wantAbsolute {
		return at + len("- "), at + len(token)
	}
	return at, at + len(token)
}

// expect is the reading a writer expects of a title it wrote: w, its
// numbers at bytes [tokenStart, tokenEnd), after a series that line i
// starts at seriesStart[i] and keys keys[i].
type expect struct {
	keys                 [len(sonarrLines)]string
	seriesStart          [len(sonarrLines)]int
	w                    wanted
	tokenStart, tokenEnd int
}

// headedBy is the expectation of a title that starts with a series title
// whose keys are keys and carries renderToken(w) at byte at.
func headedBy(keys [len(sonarrLines)]string, w wanted, at int) expect {
	start, end := numberSpan(w, at)
	return expect{keys: keys, w: w, tokenStart: start, tokenEnd: end}
}

// editOf is the expectation of a title made from orig by writing w's
// numbers at bytes [start, end), after the series each line reads in orig,
// which the edit leaves where it was. ok is false unless both lines read
// orig, with offsets, and its series ends by start.
func editOf(orig *titleRead, w wanted, start, end int) (expect, bool) {
	if !orig.ok {
		return expect{}, false
	}
	e := expect{w: w, tokenStart: start, tokenEnd: end}
	for i := range orig.lines {
		l := &orig.lines[i]
		if !l.read || l.rewritten || l.seriesEnd > start {
			return expect{}, false
		}
		e.keys[i], e.seriesStart[i] = l.key, l.seriesStart
	}
	return e, true
}

// readsAs reports whether line i reads exactly e: its numbers at e's
// token bytes, the series where e starts it, ending by the token and keyed
// as e keys it, and no marker, rewritten span or stray number (lineRead).
func (l *lineRead) readsAs(e *expect, i int) bool {
	switch {
	case !l.read || l.marker || l.strayNumber || l.rewritten:
		return false
	case l.tokenStart != e.tokenStart || l.tokenEnd != e.tokenEnd:
		return false
	case l.seriesStart != e.seriesStart[i] || l.seriesEnd > e.tokenStart || l.key != e.keys[i]:
		return false
	}
	return l.places(e.w)
}

// places reports whether l's placement is exactly w; an absolute number
// must carry Sonarr's default season, 0.
func (l *lineRead) places(w wanted) bool {
	switch w.kind {
	case wantSeason:
		return l.kind == placeSeason && l.season == w.season
	case wantEpisodes:
		return l.kind == placeEpisodes && l.season == w.season && l.first == w.first && l.last == w.last
	case wantAbsolute:
		return l.kind == placeAbsolute && l.season == 0 && l.first == w.first && l.last == w.last
	default:
		return false
	}
}

// placedAs reports whether both lines read t as exactly e (readsAs).
func (t *titleRead) placedAs(e *expect) bool {
	if !t.ok {
		return false
	}
	for i := range t.lines {
		if !t.lines[i].readsAs(e, i) {
			return false
		}
	}
	return true
}

// placesNothing reports whether neither line places t: no season, episode,
// absolute or date token in its reading, and no marker or stray number
// (lineRead) on a line, whether or not it chose a reading.
func (t *titleRead) placesNothing() bool {
	if !t.ok {
		return false
	}
	for i := range t.lines {
		l := &t.lines[i]
		if l.kind != placeNone || l.marker || l.strayNumber {
			return false
		}
	}
	return true
}

// unplaced reports whether t is a title the policy approves with no
// placement: neither line places it, and each line that reads it names
// the series by show's key on that line. A line with no reading passes,
// since it can misfile nothing.
func (t *titleRead) unplaced(keys [len(sonarrLines)]string) bool {
	if !t.placesNothing() {
		return false
	}
	for i := range t.lines {
		if t.lines[i].read && t.lines[i].key != keys[i] {
			return false
		}
	}
	return true
}
