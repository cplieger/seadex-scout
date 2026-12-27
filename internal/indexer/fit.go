package indexer

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// titlePolicyVersion is the stamp on every feed row and owner record
// (journalItem.TitlePolicy, ownedRelease.TitlePolicy). An older build serves
// only what carries it, so it stays in the file; this one hides nothing.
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
	case wholeEntry(t, meta):
		e := payload.EpisodesOf(t.Files)
		w = packPlacement(meta, meta.Season, &e)
	case isPack(t):
		s, ok := packSeasonNumber(t, meta)
		if !ok {
			return wanted{}, false
		}
		e := payload.EpisodesOf(t.Files)
		w = packPlacement(meta, s, &e)
	default:
		span, ok := episodeSpan(t.Files)
		if !ok {
			return wanted{}, false
		}
		if w, ok = singlePlacement(span, meta); !ok {
			return wanted{}, false
		}
	}
	if renderToken(w) == "" || w.season == 0 && w.kind != wantAbsolute && !resolvesSpecials(meta) {
		return wanted{}, false
	}
	return w, true
}

// packPlacement is the placement of a pack of season with census e: the episodes
// the map gives the entry where the season has others too, since Sonarr would
// take the whole season for held, and the files are as many episodes in one run,
// wherever they count from; else the season.
func packPlacement(meta *EntryInfo, season int, e *payload.Episodes) wanted {
	w := wanted{kind: wantSeason, season: season}
	part, eps := false, make(map[int]bool)
	for _, r := range meta.Seasons {
		if r.Season != season {
			continue
		}
		if r.Episode == 0 {
			return w
		}
		part = part || r.Part
		for n := r.First; n <= r.Last; n++ {
			eps[r.onTVDB(n)] = true
		}
	}
	first, last, ok := oneRun(eps)
	if !part || !ok || e.Bound() > 0 && episodesIn(e) != len(eps) {
		return w
	}
	return wanted{kind: wantEpisodes, season: season, first: first, last: last}
}

// episodesIn is the number of episodes e's files are, 0 unless their numbers
// are one unbroken run outside season 0.
func episodesIn(e *payload.Episodes) int {
	spans, ok := e.Spans()
	if !ok {
		return 0
	}
	eps := make(map[int]bool)
	for _, sp := range spans {
		for n := sp.First; sp.Season != 0 && n <= sp.Last; n++ {
			eps[n] = true
		}
	}
	if _, _, ok := oneRun(eps); !ok {
		return 0
	}
	return len(eps)
}

// oneRun is the first and last of numbers with none missing between them.
func oneRun(numbers map[int]bool) (first, last int, ok bool) {
	if len(numbers) == 0 {
		return 0, 0, false
	}
	all := slices.Sorted(maps.Keys(numbers))
	first, last = all[0], all[len(all)-1]
	return first, last, last-first+1 == len(all)
}

// singlePlacement is the placement of the one episode span states. A number of
// the entry's own, which counts its episodes from 1, becomes the map's, on the
// resolved season alone where there is one; a number that is the map's already,
// and a bare one the entry does not reach, which counts the whole series, stay.
// ok is false for a bare number of a later season the map gives no episode for:
// Sonarr would read it as the first season's.
func singlePlacement(span payload.EpisodeSpan, meta *EntryInfo) (w wanted, ok bool) {
	bare := span.Season == payload.AbsoluteSeason
	w = wanted{kind: wantEpisodes, season: span.Season, first: span.First, last: span.Last}
	if bare {
		w.kind, w.season = wantAbsolute, 0
	} else if meta.SeasonKnown {
		w.season = meta.Season
	}
	ranges := meta.Seasons
	if meta.SeasonKnown {
		ranges = slices.DeleteFunc(slices.Clone(ranges), func(r SeasonRange) bool { return r.Season != meta.Season })
	}
	if !bare && (!meta.SeasonKnown || slices.ContainsFunc(ranges, func(r SeasonRange) bool { return r.holds(span) })) {
		return w, true
	}
	i := slices.IndexFunc(ranges, func(r SeasonRange) bool { return r.contains(span.First, span.Last) })
	if i >= 0 && ranges[i].Episode > 0 {
		r := ranges[i]
		return wanted{kind: wantEpisodes, season: r.Season, first: r.onTVDB(span.First), last: r.onTVDB(span.Last)}, true
	}
	season := meta.Season
	if i >= 0 {
		season = ranges[i].Season
	}
	return w, !bare || season <= 1 || i < 0 && len(ranges) > 0
}

// onTVDB is the TVDB episode of entry episode n.
func (r SeasonRange) onTVDB(n int) int { return r.Episode + n - r.First }

// holds reports whether span already states TVDB episodes of the range.
func (r SeasonRange) holds(span payload.EpisodeSpan) bool {
	return r.Episode > 0 && span.Season == r.Season && r.Episode <= span.First && span.Last <= r.onTVDB(r.Last)
}

// ownPlace is a season or episode token this app writes (renderToken), a bare
// number apart, which may count the series.
var ownPlace = regexp.MustCompile(`\sS\d{2,}(?:E\d{2,}(?:-E\d{2,})?)?(?:\s|$)`)

// stands reports whether a title this app wrote says all Sonarr needs, a place
// and a quality. No tracker title takes its place then: of 3,800 releases real
// Sonarrs read (December 2026), its names landed right on 3,253 and wrong on
// 17, the trackers' on 2,311 and 40.
func stands(title string) bool {
	return ownPlace.MatchString(title) && release.StatesQuality(title)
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

// expect is the reading an edit (editOf) expects of the title it wrote: w, its
// numbers at bytes [tokenStart, tokenEnd), after a series that line i starts at
// seriesStart[i], ends at seriesEnd[i] and keys keys[i], as in the original.
type expect struct {
	keys                 [len(sonarrLines)]string
	seriesStart          [len(sonarrLines)]int
	seriesEnd            [len(sonarrLines)]int
	w                    wanted
	tokenStart, tokenEnd int
}

// editOf is the expectation of a title made from orig by writing w's
// numbers at bytes [start, end), after the series each line reads in orig,
// which the edit leaves where it was. ok is false unless both lines read
// orig, with offsets, and its series ends by start.
func editOf(orig *titleRead, w wanted, start, end int) (expect, bool) {
	if orig.outcome != titleOK {
		return expect{}, false
	}
	e := expect{w: w, tokenStart: start, tokenEnd: end}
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
// token bytes, the series where e starts and ends it, ending by the token and keyed as e keys it, and no marker, rewritten span
// or stray number (lineRead).
func (l *lineRead) readsAs(e *expect, i int) bool {
	switch {
	case !l.read || l.marker || l.strayNumber || l.rewritten:
		return false
	case l.tokenStart != e.tokenStart || l.tokenEnd != e.tokenEnd:
		return false
	case l.seriesStart != e.seriesStart[i] || l.seriesEnd > e.tokenStart || l.key != e.keys[i]:
		return false
	case l.seriesEnd != e.seriesEnd[i]:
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
// seasons under the count veto, one under the seasons veto. No harvested
// title serves such a claim uncorrected, and a searched one only where the
// holders agree on no swap title.
func (t *titleRead) vetoedBy(v seasonVeto) bool {
	return v.count && t.readsSeason(true) || v.seasons && t.readsSeason(false)
}

// readsSeason reports whether a line reads t, plainly or not, as one whole
// season, or, with several, as several (lineRead.multiSeason): what Sonarr
// may take a release for.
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

// seasonZeroAuthorized is the season-0 rule for a tracker's title: a finished read that places season 0 nowhere, or, where the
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

// readBudget bounds the title reads one unit of work makes: at most reads
// of them, and no reader call started once
// the time the unit's reader calls took leaves less of within than
// titleReadWorstCase. Only the reader calls spend within: the unit's other
// work, a harvest's network wait included, never does. A call past either
// bound is not made (titleDeferred).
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
// decides, and a pass's harvested titles.
var (
	searchReadBudget = readBudget{reads: maxItems, within: time.Second}
	passReadBudget   = readBudget{reads: 20_000, within: 30 * time.Second}
)

// titleCheck reads the titles one unit of work checks (a search reply, a
// pass's harvested titles), under its context and its budget. spent is the
// time its reader calls took; skipped counts the calls the budget left unmade,
// interrupted those the reader's own time budget or the context cut. done, set
// on a reply's check (replyCheck), holds its finished reads for reread.
type titleCheck struct {
	ctx         context.Context
	done        map[string]titleRead
	budget      readBudget
	spent       time.Duration
	reads       int
	skipped     int
	interrupted int
}

func newTitleCheck(ctx context.Context, budget readBudget) *titleCheck {
	return &titleCheck{ctx: ctx, budget: budget}
}

// spend reports whether the budget allows one more reader call, and counts the
// call as made or skipped.
func (c *titleCheck) spend() bool {
	if c.reads >= c.budget.reads || c.budget.within-c.spent < titleReadWorstCase {
		c.skipped++
		return false
	}
	c.reads++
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
	if !c.spend() {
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

// wireReady is the read-free precheck of a harvest edit: it is its own wire text (onWire), within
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

// swapTitle is the title a search may serve for t in place of its tracker
// title (searchResultTitle decides when): for a non-film with a show title and
// a proven placement, that show and placement; else "".
func swapTitle(t *seadex.Torrent, meta *EntryInfo) string {
	show := strings.TrimSpace(meta.Title)
	w, placed := wantedPlacement(t, meta)
	if show == "" || meta.Kind == KindMovie || !placed {
		return ""
	}
	return fitsRow(headedTitle(show, w, t))
}

// fitsRow is title, "" when it is over the persisted field cap.
func fitsRow(title string) string {
	if len(title) > maxPersistedFieldBytes {
		return ""
	}
	return title
}

// searchResultTitle is the title curated original res is served under. It is
// the tracker's, unless the holders agree on a swap title and the tracker's
// has no finished reading, places nothing, places season 0 otherwise than as
// the identity's agreed run (seasonZeroAuthorized) or claims a whole season
// the files refute (vetoedBy). Radarr always gets the tracker's.
func (c *titleCheck) searchResultTitle(tracker string, res *searchResult, class requester) string {
	agreed, placed := res.agreed, res.placed
	if class == requesterMovies || agreed == "" || tracker == agreed {
		return tracker
	}
	if stands(agreed) {
		return agreed
	}
	r := c.read(tracker)
	run := wanted{kind: wantEpisodes, first: placed.first, last: placed.last}
	if r.placesNothing() || r.vetoedBy(res.veto) || !r.seasonZeroAuthorized(run, placed.first > 0) {
		return agreed
	}
	return tracker
}

// swapNumbered gives each original that Sonarr places by a number of its
// show's own name (takesNumberOf) its agreed swap. It runs once every tracker
// title of the reply is read, since it reads the swap as well.
func (c *titleCheck) swapNumbered(served []searchResult) {
	for i := range served {
		res := &served[i]
		if !res.original || res.agreed == "" || res.Title == res.agreed {
			continue
		}
		if r := c.reread(res.Title); r.placesByName() {
			if a := c.reread(res.agreed); a.outcome == titleDeferred || r.takesNumberOf(res.Title, a.keys()) {
				res.Title = res.agreed
			}
		}
	}
}
