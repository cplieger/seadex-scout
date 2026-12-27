package indexer

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/cplieger/seadex-scout/internal/payload"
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
// pack's season or its part of one (packPlacement), else the one episode's
// place by the map (singlePlacement), never season 0.
// ok is false for an entry that is not placeable, and when nothing pins a
// placement renderToken can write.
func wantedPlacement(t *seadex.Torrent, meta *EntryInfo) (wanted, bool) {
	if !placeable(meta) {
		return wanted{}, false
	}
	if resolvesSpecials(meta) {
		first, last, ok := twinRun(t, meta)
		w := wanted{kind: wantEpisodes, season: 0, first: first, last: last}
		if !ok || renderToken(w) == "" {
			return wanted{}, false
		}
		return w, true
	}
	w, ok := regularPlacement(t, meta)
	if !ok || renderToken(w) == "" || w.season == 0 && w.kind != wantAbsolute {
		return wanted{}, false
	}
	return w, true
}

// regularPlacement is wantedPlacement outside season 0: a pack's, else that of
// the one episode the files are.
func regularPlacement(t *seadex.Torrent, meta *EntryInfo) (wanted, bool) {
	e := payload.EpisodesOf(t.Files)
	if wholeEntry(t, meta) {
		return packPlacement(meta, meta.Season, &e)
	}
	if isPack(t) {
		season, ok := packSeasonNumber(t, meta)
		if !ok {
			return wanted{}, false
		}
		return packPlacement(meta, season, &e)
	}
	span, ok := episodeSpan(t.Files)
	if !ok {
		return wanted{}, false
	}
	return singlePlacement(span, meta)
}

// packPlacement is the placement of a pack of season with census e: the season,
// or, for a pack of a part of it, its episodes, since Sonarr would take the whole
// season for held. The part is the entry's of a season other entries share, or
// what the files show of an entry that is the season alone; there a pack whose
// files do not tell is the season. ok is false where they do not tell which of a
// shared season's episodes they are.
func packPlacement(meta *EntryInfo, season int, e *payload.Episodes) (w wanted, ok bool) {
	whole, shared := wanted{kind: wantSeason, season: season}, sharesSeason(meta, season)
	at := make(map[int]int)
	for _, r := range meta.Seasons {
		for n := r.First; r.Season == season && r.Episode > 0 && n <= r.Last; n++ {
			at[n] = r.onTVDB(n)
		}
	}
	own := slices.Compact(slices.Sorted(maps.Values(at)))
	eps := own
	if e.Bound() > 0 {
		numbers, named, stated := numbersOf(e, season)
		if eps = nil; stated {
			eps = partEpisodes(numbers, named, at, own)
		}
		if stated && eps == nil && within(own, numbers) {
			return whole, true
		}
	}
	first, last, run := oneRun(eps)
	if !shared && (!run || len(eps) == len(own)) {
		return whole, true
	}
	return wanted{kind: wantEpisodes, season: season, first: first, last: last}, run
}

// partEpisodes is the TVDB episodes a pack's numbers are, where at gives each
// episode of the entry its own and own is all of them; nil when the numbers do
// not tell. Numbers that name the season (named) are TVDB's before the entry's
// own count, bare ones after it. As many bare ones in one run that are neither
// count the whole series. An episode TVDB joins from two of the entry's is only
// told by all of the entry.
func partEpisodes(numbers []int, named bool, at map[int]int, own []int) []int {
	tvdb, local := within(numbers, own), within(numbers, slices.Collect(maps.Keys(at)))
	_, _, run := oneRun(numbers)
	switch {
	case tvdb && (named || !local):
		return numbers
	case local && len(numbers) == len(at):
		return own
	case local && len(own) == len(at):
		eps := make([]int, len(numbers))
		for i, n := range numbers {
			eps[i] = at[n]
		}
		slices.Sort(eps)
		return eps
	case !named && run && len(numbers) == len(at):
		return own
	}
	return nil
}

// within reports whether every number of a is in b.
func within(a, b []int) bool {
	return !slices.ContainsFunc(a, func(n int) bool { return !slices.Contains(b, n) })
}

// numbersOf is the episode numbers the regular files of census e state, and
// whether they name season. ok is false when a file states none, or when two
// name different seasons or only one names any, which count two ways.
func numbersOf(e *payload.Episodes, season int) (numbers []int, named, ok bool) {
	spans, ok := e.Spans()
	spans = slices.DeleteFunc(slices.Clone(spans), func(sp payload.EpisodeSpan) bool { return sp.Season == 0 })
	for _, sp := range spans {
		ok = ok && sp.Season == spans[0].Season
		for n := sp.First; n <= sp.Last; n++ {
			numbers = append(numbers, n)
		}
	}
	slices.Sort(numbers)
	return slices.Compact(numbers), len(spans) > 0 && spans[0].Season == season, ok && len(spans) > 0
}

// oneRun is the first and last of ascending numbers, ok when none is missing
// between them.
func oneRun(numbers []int) (first, last int, ok bool) {
	if len(numbers) == 0 {
		return 0, 0, false
	}
	first, last = numbers[0], numbers[len(numbers)-1]
	return first, last, last-first+1 == len(numbers)
}

// singlePlacement is the placement of the one episode span states. A number of
// the entry's own, which counts its episodes from 1, becomes the map's, on the
// resolved season alone where there is one; a number that is the map's already
// stays, and so does a bare one neither count reaches, which is the whole
// series'.
// ok is false for a bare number the map puts on two seasons, or gives no episode
// for within the entry's count or in a later season: Sonarr would read it as
// the first season's.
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
	r, seasons := reached(ranges, span)
	switch {
	case seasons == 1 && r.Episode > 0:
		return wanted{kind: wantEpisodes, season: r.Season, first: r.onTVDB(span.First), last: r.onTVDB(span.Last)}, true
	case !bare:
		return w, true
	case seasons > 0:
		return w, seasons == 1 && r.Season == 1
	case slices.ContainsFunc(meta.Seasons, func(r SeasonRange) bool { return span.First <= r.Last }):
		return w, false
	}
	return aboveTheEntry(w, meta, ranges)
}

// aboveTheEntry is the placement of a bare number w above the entry's own
// count: TVDB's on the resolved season when a range holds it, else the whole
// series', which only a mapped entry or the first season can have.
func aboveTheEntry(w wanted, meta *EntryInfo, ranges []SeasonRange) (wanted, bool) {
	on := payload.EpisodeSpan{Season: meta.Season, First: w.first, Last: w.last}
	if meta.SeasonKnown && slices.ContainsFunc(ranges, func(r SeasonRange) bool { return r.holds(on) }) {
		return wanted{kind: wantEpisodes, season: on.Season, first: on.First, last: on.Last}, true
	}
	return w, len(ranges) > 0 || meta.Season <= 1
}

// reached is the first of ranges that holds the entry's episodes span, and how
// many seasons such ranges are on, 2 for more than one.
func reached(ranges []SeasonRange, span payload.EpisodeSpan) (r SeasonRange, seasons int) {
	for _, next := range ranges {
		switch {
		case !next.contains(span.First, span.Last):
		case seasons == 0:
			r, seasons = next, 1
		case next.Season != r.Season:
			return r, 2
		}
	}
	return r, seasons
}

// onTVDB is the TVDB episode of entry episode n.
func (r SeasonRange) onTVDB(n int) int { return r.Episode + n - r.First }

// holds reports whether span already states TVDB episodes of the range.
func (r SeasonRange) holds(span payload.EpisodeSpan) bool {
	return r.Episode > 0 && span.Season == r.Season && r.Episode <= span.First && span.Last <= r.onTVDB(r.Last)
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

// swapTitle is the title a search serves Sonarr for t in place of its tracker
// title (servedTitle): for a non-film with a show title and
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
