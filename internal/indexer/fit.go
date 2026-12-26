package indexer

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// titlePolicyVersion names the title checks this build applies.
// A stored title approved under another version, or under none, is not served
// until these checks approve it again (journalItem.TitlePolicy,
// ownedRelease.TitlePolicy): bump it with any change to what they approve.
const titlePolicyVersion = 10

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

// placeable reports whether an entry's titles may carry a placement this app
// writes, which a file's numbers can make name other episodes: only when the
// entry has a Sonarr route of its own (TvdbID), whatever other holders map,
// and Sonarr numbers that series in the aired order.
func placeable(meta *EntryInfo) bool { return meta.TvdbID > 0 && !meta.NonAiredOrder }

// wantedPlacement is the placement a series title for t is built for. Under
// a resolved season 0 it is the mapped special run t is (twinRun), the one
// season-0 placement this app writes, served only where the release's
// season-0 decision agrees on it. Otherwise it comes from the file census: a
// pack's season (packSeasonNumber), else the representative file's episode
// span under the entry's resolved season when it has one, never season 0.
// ok is false for an entry that is not placeable, and when nothing pins a
// placement renderToken can write.
func wantedPlacement(t *seadex.Torrent, meta *EntryInfo) (wanted, bool) {
	if !placeable(meta) {
		return wanted{}, false
	}
	var w wanted
	switch {
	case resolvesSpecials(meta):
		first, last, ok := twinRun(t, meta)
		if !ok {
			return wanted{}, false
		}
		w = wanted{kind: wantEpisodes, season: 0, first: first, last: last}
	case isPack(t):
		s, ok := packSeasonNumber(t, meta)
		if !ok {
			return wanted{}, false
		}
		w = wanted{kind: wantSeason, season: s}
	default:
		span, ok := episodeSpan(t.Files)
		if !ok {
			return wanted{}, false
		}
		w = wanted{kind: wantEpisodes, season: span.Season, first: span.First, last: span.Last}
		switch {
		case span.Season == payload.AbsoluteSeason:
			w = wanted{kind: wantAbsolute, first: span.First, last: span.Last}
		case meta.SeasonKnown:
			w.season = meta.Season
		}
	}
	if renderToken(w) == "" || w.season == 0 && w.kind != wantAbsolute && !resolvesSpecials(meta) {
		return wanted{}, false
	}
	return w, true
}

// resolvesSpecials reports whether the entry's resolved season is the
// specials season 0, whose placements only the mapped run writes.
func resolvesSpecials(meta *EntryInfo) bool { return meta.SeasonKnown && meta.Season == 0 }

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
// starts at seriesStart[i] and keys keys[i]. An edit (editOf) also expects
// each line's series to end at seriesEnd[i], where it ended in the original.
type expect struct {
	keys                 [len(sonarrLines)]string
	seriesStart          [len(sonarrLines)]int
	seriesEnd            [len(sonarrLines)]int
	edit                 bool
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
	if orig.outcome != titleOK {
		return expect{}, false
	}
	e := expect{w: w, tokenStart: start, tokenEnd: end, edit: true}
	for i := range orig.lines {
		l := &orig.lines[i]
		if !l.read || l.rewritten || l.seriesEnd > start {
			return expect{}, false
		}
		e.keys[i], e.seriesStart[i], e.seriesEnd[i] = l.key, l.seriesStart, l.seriesEnd
	}
	return e, true
}

// readsAs reports whether line i reads exactly e: its numbers at e's
// token bytes, the series where e starts it (and, for an edit, ends it),
// ending by the token and keyed as e keys it, and no marker, rewritten span
// or stray number (lineRead).
func (l *lineRead) readsAs(e *expect, i int) bool {
	switch {
	case !l.read || l.marker || l.strayNumber || l.rewritten:
		return false
	case l.tokenStart != e.tokenStart || l.tokenEnd != e.tokenEnd:
		return false
	case l.seriesStart != e.seriesStart[i] || l.seriesEnd > e.tokenStart || l.key != e.keys[i]:
		return false
	case e.edit && l.seriesEnd != e.seriesEnd[i]:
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
	if t.outcome != titleOK {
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
// otherwise, and the journal then edits nothing.
func (t *titleRead) plain() (lineRead, bool) {
	if t.outcome != titleOK {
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

// seasonVeto is what a release's files refute of a whole-season title:
// count, any claim of one or several whole seasons, when they hold at most
// one episode outside season 0 (payload.Episodes.RefutesSeason); seasons,
// any one-season claim, when they name two or more real seasons
// (namesSeasons). Which seasons a multi-season claim names is not checked.
type seasonVeto struct{ count, seasons bool }

// seasonVetoOf is the veto files make (seasonVeto).
func seasonVetoOf(files []seadex.File) seasonVeto {
	return seasonVeto{count: payload.EpisodesOf(files).RefutesSeason(), seasons: namesSeasons(files)}
}

// or is v with o folded in: a veto either holds.
func (v seasonVeto) or(o seasonVeto) seasonVeto {
	return seasonVeto{count: v.count || o.count, seasons: v.seasons || o.seasons}
}

// vetoedBy reports whether t makes a claim v refutes: one or several whole
// seasons under the count veto, one under the seasons veto. No
// harvested title, and no searched title but Radarr's, may serve such a
// claim uncorrected.
func (t *titleRead) vetoedBy(v seasonVeto) bool {
	return v.count && t.readsSeason(true) || v.seasons && t.readsSeason(false)
}

// readsSeason reports whether a line reads t, plainly or not, as one whole
// season, or, with several, as several (lineRead.multiSeason): what Sonarr
// may take a release for. A whole S00 is withheld by the season-0 rule
// (seasonZeroAuthorized) as well; the veto then only adds its report.
func (t *titleRead) readsSeason(several bool) bool {
	if t.outcome != titleOK {
		return false
	}
	for i := range t.lines {
		if l := &t.lines[i]; l.read && (l.kind == placeSeason || several && l.multiSeason) {
			return true
		}
	}
	return false
}

// placesSeasonZero reports whether a line places t on season 0, in any
// form, plainly or not: a placement only a release identity's season-0
// decision may authorize (seasonZeroAuthorized).
func (t *titleRead) placesSeasonZero() bool {
	if t.outcome != titleOK {
		return false
	}
	for i := range t.lines {
		if l := &t.lines[i]; l.read && l.seasonZero {
			return true
		}
	}
	return false
}

// seasonZeroAuthorized is the one rule for a title this app serves as
// written: a finished read that places season 0 nowhere, or, where the
// identity's season-0 decision agreed on run, that both lines read plainly
// as exactly run.
func (t *titleRead) seasonZeroAuthorized(run wanted, agreed bool) bool {
	return t.outcome == titleOK && (!t.placesSeasonZero() || agreed && t.readsPlainly(run))
}

// readsPlainly reports whether both lines read t plainly as w.
func (t *titleRead) readsPlainly(w wanted) bool {
	p, plain := t.plain()
	return plain && p.wanted() == w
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
	if t.outcome != titleOK {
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

// placesByName reports whether both lines place t by one absolute number,
// which may be part of the show's name.
func (t *titleRead) placesByName() bool {
	for i := range t.lines {
		if l := &t.lines[i]; !l.read || l.kind != placeAbsolute || l.first != l.last {
			return false
		}
	}
	return t.outcome == titleOK
}

// takesNumberOf reports whether the number that places title, read as t,
// stands in the name of the show keyed as keys: Sonarr reads "Mob Psycho 100
// III" as episode 100 of Mob Psycho and "86 EIGHTY-SIX" as episode 86 of no show.
func (t *titleRead) takesNumberOf(title string, keys [len(sonarrLines)]string) bool {
	for i := range t.lines {
		l := &t.lines[i]
		number := title[l.tokenStart:l.tokenEnd]
		rest, ok := strings.CutPrefix(keys[i], l.key+number)
		if !ok || number == "" || rest != "" && rest[0] >= '0' && rest[0] <= '9' {
			return false
		}
	}
	return true
}

// keys is the series key each line reads in t, "" where it reads none.
func (t *titleRead) keys() (keys [len(sonarrLines)]string) {
	for i := range t.lines {
		keys[i] = t.lines[i].key
	}
	return keys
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

// readBudget bounds the title reads one unit of work makes: at most reads
// of them, and no reader call, a show title's keys included, started once
// the time the unit's reader calls took leaves less of within than
// titleReadWorstCase. Only the reader calls spend within: the unit's other
// work, a harvest's network wait included, never does. A call past either
// bound is not made: its title is deferred.
type readBudget struct {
	reads  int
	within time.Duration
}

// titleReadWorstCase is a unit's admission reserve: the longest one warm
// reader call can take, two lines, each bounded by the reader's 250 ms set
// budget plus the about 200 ms a match in flight can run past it
// (episode.Read); a set's first call also compiles its rules, unbounded.
const titleReadWorstCase = 2 * (250 + 200) * time.Millisecond

// The read budgets of the units of work: one search reply, whose count
// covers every item the reply can serve (maxItems), so only its time
// decides, and each of a pass's ownership and journal.
var (
	searchReadBudget = readBudget{reads: maxItems, within: time.Second}
	passReadBudget   = readBudget{reads: 20_000, within: 30 * time.Second}
)

// titleCheck reads the titles one unit of work checks (a search reply, a
// pass's ownership, a pass's journal), under its context and its budget.
// spent is the time its reader calls took; skipped counts the calls the
// budget left unmade, interrupted those the reader's own time budget or the
// context cut. keys holds each show title's keys the unit decided, so no
// call is made twice for them. done, set on a reply's check (replyCheck),
// holds its finished reads for reread.
type titleCheck struct {
	ctx         context.Context
	keys        map[string]showKeyed
	done        map[string]titleRead
	budget      readBudget
	spent       time.Duration
	reads       int
	skipped     int
	interrupted int
}

// showKeyed is a show title's keys and the outcome that decided them.
type showKeyed struct {
	keys    [len(sonarrLines)]string
	outcome titleOutcome
}

func newTitleCheck(ctx context.Context, budget readBudget) *titleCheck {
	return &titleCheck{ctx: ctx, budget: budget}
}

// spend reports whether the budget allows one more reader call, a title
// read when read, and counts the call as made or skipped.
func (c *titleCheck) spend(read bool) bool {
	if (read && c.reads >= c.budget.reads) || c.budget.within-c.spent < titleReadWorstCase {
		c.skipped++
		return false
	}
	if read {
		c.reads++
	}
	return true
}

// took charges a reader call that began at began, and counts it as
// interrupted when a line was cut short.
func (c *titleCheck) took(began time.Time, cut bool) {
	c.spent += time.Since(began)
	if cut {
		c.interrupted++
	}
}

// read is title's reading by a reader call the budget admits. Text that fails
// readable is refused before admission, with no call and no charge.
func (c *titleCheck) read(title string) titleRead {
	if !readable(title) {
		return titleRead{outcome: titleRefused}
	}
	if !c.spend(true) {
		return titleRead{outcome: titleDeferred}
	}
	began := time.Now()
	r := readTitle(c.ctx, title)
	c.took(began, r.cut)
	if c.done != nil && r.outcome == titleOK {
		c.done[title] = r
	}
	return r
}

// reread is title's reading, taken from done when the unit finished it before.
func (c *titleCheck) reread(title string) titleRead {
	if r, ok := c.done[title]; ok {
		return r
	}
	return c.read(title)
}

// showKeys is show's keys on both lines, by a reader call the budget admits
// once per show title a unit decides. show is the trimmed show text a
// candidate starts with verbatim, which wireReady passed with it.
func (c *titleCheck) showKeys(show string) ([len(sonarrLines)]string, titleOutcome) {
	if k, ok := c.keys[show]; ok {
		return k.keys, k.outcome
	}
	if !c.spend(false) {
		return [len(sonarrLines)]string{}, titleDeferred
	}
	began := time.Now()
	keys, o, cut := showKeys(c.ctx, show)
	c.took(began, cut)
	if o != titleDeferred {
		if c.keys == nil {
			c.keys = map[string]showKeyed{}
		}
		c.keys[show] = showKeyed{keys: keys, outcome: o}
	}
	return keys, o
}

// outcomeOf is a check's outcome from read r: titleOK when ok holds of it,
// the read's own outcome when the read did not finish.
func outcomeOf(r *titleRead, ok bool) titleOutcome {
	switch {
	case r.outcome != titleOK:
		return r.outcome
	case ok:
		return titleOK
	default:
		return titleRefused
	}
}

// approved is whether title, written to read as e, may be served: both
// lines read it as e. Its caller checks it is ready for the wire
// (wireReady) first, with no read.
func (c *titleCheck) approved(title string, e *expect) titleOutcome {
	r := c.read(title)
	return outcomeOf(&r, r.placedAs(e))
}

// approvedBare is whether title, written with no placement after a series
// title whose keys are keys, may be served: it is unplaced. Its caller
// checks it is ready for the wire (wireReady) first, with no read.
func (c *titleCheck) approvedBare(title string, keys [len(sonarrLines)]string) titleOutcome {
	r := c.read(title)
	return outcomeOf(&r, r.unplaced(keys))
}

// wireReady is the read-free precheck of a title seadex-scout writes (a
// candidate or a harvest edit): it is its own wire text (onWire), within
// readable's limits, and its version number is rev's.
func wireReady(title string, rev release.Revision) bool {
	return onWire(title) && readable(title) && release.ParseTitleRevision(title).Version == rev.Version
}

// onWire reports whether title is served byte for byte as written: the
// feed render's sanitizing (escTo) leaves it unchanged and it fits the
// persisted field cap, so the offsets a check reads are those of the title
// an arr receives.
func onWire(title string) bool {
	return title != "" && len(title) <= maxPersistedFieldBytes && textsafe.Sanitize(title) == title
}

// candidate is one title seadex-scout writes, built with no read: ready is its
// precheck (wireReady), and reads decides a ready one (approved, refused or
// deferred), run only through verdict.
type candidate struct {
	reads func(c *titleCheck) titleOutcome
	title string
	ready bool
}

// verdict is cand's check: a refusal with no read unless it is ready.
func (cand *candidate) verdict(c *titleCheck) titleOutcome {
	if !cand.ready {
		return titleRefused
	}
	return cand.reads(c)
}

// headedCandidate is show's title for t placed as w (headedTitle), approved
// when both lines read it as built after the show's keys.
func headedCandidate(show string, w wanted, t *seadex.Torrent) candidate {
	title := headedTitle(show, w, t)
	return candidate{title: title, ready: wireReady(title, classify.PayloadRevision(t.Files)), reads: func(c *titleCheck) titleOutcome {
		keys, o := c.showKeys(show)
		if o != titleOK {
			return o
		}
		e := headedBy(keys, w, len(show)+1)
		return c.approved(title, &e)
	}}
}

// rssCandidates are the titles a non-film's RSS item may be served under, in
// the order rssTitle tries them: with no show title, the derived title when
// both the census and the file name place it; else the headed title when the
// census pins a placement, then the bare title (the show title and flags, no
// placement token; joinWithRevision decides its revision), approved only
// when it reads unplaced (titleRead.unplaced). A placed title needs
// mayPlace: the release's season-0 decision allows one (s0Decision.mayPlace).
func rssCandidates(t *seadex.Torrent, meta *EntryInfo, mayPlace bool) []candidate {
	show, rev := strings.TrimSpace(meta.Title), classify.PayloadRevision(t.Files)
	w, placed := wantedPlacement(t, meta)
	placed = placed && mayPlace
	if show == "" {
		d := derive(t, meta)
		if !placed || !d.placed {
			return nil
		}
		return []candidate{{title: d.title, ready: wireReady(d.title, rev), reads: func(c *titleCheck) titleOutcome { return c.derivedApproved(&d, w) }}}
	}
	var out []candidate
	if placed {
		out = append(out, headedCandidate(show, w, t))
	}
	bare := joinWithRevision([]string{show}, t)
	return append(out, candidate{title: bare, ready: wireReady(bare, rev), reads: func(c *titleCheck) titleOutcome {
		keys, o := c.showKeys(show)
		if o != titleOK {
			return o
		}
		return c.approvedBare(bare, keys)
	}})
}

// rssTitle is the title this occurrence of t offers its RSS item, with the
// outcome. A film offers its synthesized title unchecked: an item under a
// film's title is listed under Movies alone (foldHolderCategories), and a TV
// request gets it only as its twin (twinsFor). Any other occurrence offers
// the first of its candidates (rssCandidates, with mayPlace) a check approves:
// titleRefused when every one is refused, and titleDeferred at the first
// check that did not finish, whatever a later candidate would read.
func (c *titleCheck) rssTitle(t *seadex.Torrent, meta *EntryInfo, mayPlace bool) (string, titleOutcome) {
	if meta.Kind == KindMovie {
		if title := synthesizeTitle(t, meta); title != "" {
			return title, titleOK
		}
		return "", titleRefused
	}
	for _, cand := range rssCandidates(t, meta, mayPlace) {
		switch cand.verdict(c) {
		case titleOK:
			return cand.title, titleOK
		case titleDeferred:
			return "", titleDeferred
		}
	}
	return "", titleRefused
}

// derivedApproved is whether d, a derived title ready for the wire, reads as
// built: its base is read, and derivedAfter decides on that reading.
func (c *titleCheck) derivedApproved(d *derived, w wanted) titleOutcome {
	orig := c.read(d.base)
	return c.derivedAfter(&orig, d, w)
}

// derivedAfter is whether d reads as built, given orig, its base's reading:
// the placement w the census pins, at the token derive kept or wrote, after
// the series orig reads.
func (c *titleCheck) derivedAfter(orig *titleRead, d *derived, w wanted) titleOutcome {
	e, ok := editOf(orig, w, d.start, d.end)
	if o := outcomeOf(orig, ok); o != titleOK {
		return o
	}
	if d.title == d.base {
		return outcomeOf(orig, orig.placedAs(&e))
	}
	return c.approved(d.title, &e)
}

// swapCandidate is the title a search may serve for t in place of its
// tracker title (searchResultTitle decides when): for a non-film with a show
// title and a census placement, the headed title; else no candidate, which
// verdict refuses with no read.
func swapCandidate(t *seadex.Torrent, meta *EntryInfo) candidate {
	show := strings.TrimSpace(meta.Title)
	w, placed := wantedPlacement(t, meta)
	if show == "" || meta.Kind == KindMovie || !placed {
		return candidate{}
	}
	return headedCandidate(show, w, t)
}

// searchResultTitle is the title curated original res is served under, ok
// false when the reply leaves it out. Radarr gets its tracker title, and so
// does any request when it equals the agreed swap (the pass's own title).
// Otherwise its read decides: unfinished, it is left out; with a season-0
// placement the decision did not authorize (seasonZeroAuthorized, the run
// placed), or a whole-season claim the files refute (vetoedBy), the agreed
// swap stands in, else it is left out; placing
// nothing beside an agreed swap, the swap; else the tracker title.
func (c *titleCheck) searchResultTitle(tracker string, res *searchResult, class requester) (string, bool) {
	agreed, placed := res.agreed, res.placed
	if class == requesterMovies || agreed != "" && tracker == agreed {
		return tracker, true
	}
	r := c.read(tracker)
	switch {
	case r.outcome != titleOK:
		return "", false
	case !r.seasonZeroAuthorized(wanted{kind: wantEpisodes, first: placed.first, last: placed.last}, placed.first > 0),
		r.vetoedBy(res.veto):
		return agreed, agreed != ""
	case agreed != "" && r.placesNothing():
		return agreed, true
	}
	return tracker, true
}

// swapNumbered gives each original that Sonarr places by a number of its
// show's own name (takesNumberOf) its agreed swap. It runs once every tracker
// title of the reply is read: it reads the swap as well, and a tracker title
// the budget leaves unread is left out.
func (c *titleCheck) swapNumbered(served []searchResult) {
	for i := range served {
		res := &served[i]
		if !res.original || res.agreed == "" || res.Title == res.agreed {
			continue
		}
		if r := c.reread(res.Title); r.placesByName() {
			if a := c.reread(res.agreed); r.takesNumberOf(res.Title, a.keys()) {
				res.Title = res.agreed
			}
		}
	}
}
