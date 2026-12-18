package indexer

import (
	"fmt"
	"regexp"
	"strconv"
)

// wantKind is the kind of placement a title seadex-scout writes is built for.
type wantKind uint8

const (
	wantSeason wantKind = iota + 1
	wantEpisodes
	wantAbsolute
)

// wanted is the placement a written title must read as, built from
// SeaDex's file and mapping facts, never read back from a token.
type wanted struct {
	season      int // wantSeason and wantEpisodes; 0 is the specials
	first, last int // the episodes, or the absolute numbers
	kind        wantKind
}

// markerForm reads the census's season and episode markers: a pack's
// season label, an SxxEyy token with an optional second episode and
// revision, or an absolute "- NN".
var markerForm = regexp.MustCompile(`^(?:S(\d{1,2})(?:E(\d{1,4})(?:-E?(\d{1,4}))?)?(?:V\d+)?|- (\d{1,4})(?:v\d+)?)$`)

// wantedOf is the placement marker names; ok is false for "" and any form
// renderToken cannot write (an absolute number from 1000, a backwards
// range).
func wantedOf(marker string) (wanted, bool) {
	m := markerForm.FindStringSubmatch(marker)
	if m == nil {
		return wanted{}, false
	}
	n := func(s string) int { v, _ := strconv.Atoi(s); return v }
	var w wanted
	switch {
	case m[4] != "":
		w = wanted{kind: wantAbsolute, first: n(m[4]), last: n(m[4])}
	case m[2] == "":
		w = wanted{kind: wantSeason, season: n(m[1])}
	default:
		w = wanted{kind: wantEpisodes, season: n(m[1]), first: n(m[2]), last: n(m[2])}
		if m[3] != "" {
			w.last = n(m[3])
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
	switch w.kind {
	case wantSeason:
		return fmt.Sprintf("S%02d", w.season)
	case wantEpisodes:
		if w.last == w.first {
			return fmt.Sprintf("S%02dE%02d", w.season, w.first)
		}
		if w.last > w.first {
			return fmt.Sprintf("S%02dE%02d-E%02d", w.season, w.first, w.last)
		}
	case wantAbsolute:
		if w.first == w.last && w.first < 1000 {
			return fmt.Sprintf("- %02d", w.first)
		}
	default:
	}
	return ""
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

// readsAs reports whether line l reads exactly w, its token where the
// writer put it at byte at, after a series span from byte 0 named key: no
// marker, no number outside the token, no rewritten span.
func (l *lineRead) readsAs(w wanted, at int, key string) bool {
	start, end := numberSpan(w, at)
	switch {
	case !l.read || l.marker || l.strayNumber || l.rewritten:
		return false
	case l.tokenStart != start || l.tokenEnd != end:
		return false
	case l.seriesStart != 0 || l.seriesEnd > at || l.key != key:
		return false
	}
	switch w.kind {
	case wantSeason:
		return l.kind == placeSeason && l.season == w.season
	case wantEpisodes:
		return l.kind == placeEpisodes && l.season == w.season && l.first == w.first && l.last == w.last
	case wantAbsolute:
		return l.kind == placeAbsolute && l.first == w.first && l.last == w.last
	default:
		return false
	}
}

// placedAs reports whether both lines read t as exactly w (readsAs), with
// show's keys.
func (t *titleRead) placedAs(w wanted, at int, keys [len(sonarrLines)]string) bool {
	if !t.ok {
		return false
	}
	for i := range t.lines {
		if !t.lines[i].readsAs(w, at, keys[i]) {
			return false
		}
	}
	return true
}

// placesNothing reports whether neither line places t: no season, episode,
// absolute or date token and no marker on either line.
func (t *titleRead) placesNothing() bool {
	if !t.ok {
		return false
	}
	for i := range t.lines {
		l := &t.lines[i]
		if l.read && (l.kind != placeNone || l.marker || l.strayNumber) {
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
