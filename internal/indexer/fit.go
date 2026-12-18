package indexer

import (
	"context"
	"fmt"
	"strings"

	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// titlePolicyVersion names the title checks this build applies (POLICY v2.2).
// A stored title approved under another version, or under none, is not served
// until these checks approve it again (journalItem.TitlePolicy,
// ownedRelease.TitlePolicy): bump it with any change to what they approve.
const titlePolicyVersion = 1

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
		span, ok := episodeSpan(t.Files)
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

// plain is the reading both lines give t when it is plain: the same season,
// episodes or absolute placement, with the same numbers and token bytes, and
// no marker, stray number or rewritten span on either line. ok is false
// otherwise, and the journal then edits nothing (POLICY 5).
func (t *titleRead) plain() (lineRead, bool) {
	if !t.ok {
		return lineRead{}, false
	}
	p := t.lines[0]
	for i := range t.lines {
		if l := &t.lines[i]; !l.placedPlainly() || !l.placesAs(&p) {
			return lineRead{}, false
		}
	}
	return p, true
}

// readsSeason reports whether a line reads t as a whole season, plainly or
// not: what Sonarr may take a release of one episode for.
func (t *titleRead) readsSeason() bool {
	if !t.ok {
		return false
	}
	for i := range t.lines {
		if t.lines[i].read && t.lines[i].kind == placeSeason {
			return true
		}
	}
	return false
}

// placedPlainly reports whether l reads a season, episodes or an absolute
// number and nothing else: no marker, stray number or rewritten span.
func (l *lineRead) placedPlainly() bool {
	return l.read && !l.marker && !l.strayNumber && !l.rewritten &&
		(l.kind == placeSeason || l.kind == placeEpisodes || l.kind == placeAbsolute)
}

// placesAs reports whether l places a title as p does: the same kind,
// numbers and token bytes.
func (l *lineRead) placesAs(p *lineRead) bool {
	return l.kind == p.kind && l.season == p.season && l.first == p.first && l.last == p.last &&
		l.tokenStart == p.tokenStart && l.tokenEnd == p.tokenEnd
}

// wanted is the placement l reads, as a writer would build it.
func (l *lineRead) wanted() wanted {
	switch l.kind {
	case placeSeason:
		return wanted{kind: wantSeason, season: l.season}
	case placeEpisodes:
		return wanted{kind: wantEpisodes, season: l.season, first: l.first, last: l.last}
	case placeAbsolute:
		return wanted{kind: wantAbsolute, first: l.first, last: l.last}
	default:
		return wanted{}
	}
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

// titleCheck reads the titles one unit of work checks (a search reply, a
// feed rebuild), under its context.
type titleCheck struct {
	ctx context.Context
}

func newTitleCheck(ctx context.Context) *titleCheck { return &titleCheck{ctx: ctx} }

func (c *titleCheck) read(title string) titleRead { return readTitle(c.ctx, title) }

// approved reports whether title, written to read as e, may be served: it
// is its own wire text (onWire), it reads revision rev, and both lines read
// it as e.
func (c *titleCheck) approved(title string, e *expect, rev release.Revision) bool {
	if !onWire(title) || release.ParseTitleRevision(title).Version != rev.Version {
		return false
	}
	r := c.read(title)
	return r.placedAs(e)
}

// approvedBare reports whether title, written with no placement after a
// series title whose keys are keys, may be served: it is its own wire text
// and it is unplaced.
func (c *titleCheck) approvedBare(title string, keys [len(sonarrLines)]string) bool {
	if !onWire(title) {
		return false
	}
	r := c.read(title)
	return r.unplaced(keys)
}

// onWire reports whether title is served byte for byte as written: the
// feed render's sanitizing (escTo) leaves it unchanged and it fits the
// persisted field cap, so the offsets a check reads are those of the title
// an arr receives.
func onWire(title string) bool {
	return title != "" && len(title) <= maxPersistedFieldBytes && textsafe.Sanitize(title) == title
}

// headed returns show's title for t placed as w (headedTitle), and whether
// it reads as built.
func (c *titleCheck) headed(show string, w wanted, t *seadex.Torrent) (string, bool) {
	keys, ok := showKeys(show)
	if !ok {
		return "", false
	}
	title := headedTitle(show, w, t)
	e := headedBy(keys, w, len(show)+1)
	return title, c.approved(title, &e, classify.PayloadRevision(t.Files))
}

// rssTitle is the title t's RSS item is served under, and false when the
// release is held because no title for it reads as built: the synthesized
// title, else the same title with no token when it places nothing; an
// entry with no show title has only its derived title. A film keeps its
// title unchecked: an item under a film's title is listed under Movies
// alone (foldHolderCategories), and a TV request gets it only as its twin
// (twinsFor).
func (c *titleCheck) rssTitle(t *seadex.Torrent, meta *EntryInfo) (string, bool) {
	show := strings.TrimSpace(meta.Title)
	switch {
	case meta.Kind == KindMovie:
		title := synthesizeTitle(t, meta)
		return title, title != ""
	case show == "":
		return c.derivedRSSTitle(t, meta)
	}
	if w, placed := wantedPlacement(t, meta); placed {
		if title, ok := c.headed(show, w, t); ok {
			return title, true
		}
	}
	keys, ok := showKeys(show)
	bare := joinWithRevision([]string{show}, t)
	if !ok || !c.approvedBare(bare, keys) {
		return "", false
	}
	return bare, true
}

// derivedRSSTitle is the derived title for t when it reads as built: the
// placement wantedPlacement pins, at the token derive kept or wrote, after
// the series the file name reads.
func (c *titleCheck) derivedRSSTitle(t *seadex.Torrent, meta *EntryInfo) (string, bool) {
	d := derive(t, meta)
	w, placed := wantedPlacement(t, meta)
	if !placed || !d.placed {
		return "", false
	}
	orig := c.read(d.base)
	e, ok := editOf(&orig, w, d.start, d.end)
	if !ok || !c.approved(d.title, &e, classify.PayloadRevision(t.Files)) {
		return "", false
	}
	return d.title, true
}

// swapTitle is the title a search may serve for t in place of a tracker
// title Sonarr cannot place: the synthesized title when it carries a
// placement and reads as built, "" otherwise.
func (c *titleCheck) swapTitle(t *seadex.Torrent, meta *EntryInfo) string {
	show := strings.TrimSpace(meta.Title)
	w, placed := wantedPlacement(t, meta)
	if show == "" || meta.Kind == KindMovie || !placed {
		return ""
	}
	title, ok := c.headed(show, w, t)
	if !ok {
		return ""
	}
	return title
}

// searchResultTitle is the title a curated search result is served under:
// its tracker title, unless the result's holders agree on a swap title
// (swapTitle) and neither line finds a placement or marker in the tracker
// title (placesNothing). Radarr keeps the tracker title.
func (c *titleCheck) searchResultTitle(tracker, agreed string, class requester) string {
	if agreed == "" || class == requesterMovies {
		return tracker
	}
	r := c.read(tracker)
	if !r.placesNothing() {
		return tracker
	}
	return agreed
}
