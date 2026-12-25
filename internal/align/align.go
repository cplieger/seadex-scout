// Package align resolves which on-disk release groups a SeaDex entry should be
// compared against (scope) and owns the shared comparison decision over them
// (Decide): file presence before entry state, proven alignment over everything
// group-shaped (unless every held best group is provably an older revision than
// SeaDex lists, which is superseded rather than aligned), unverifiable evidence
// (release.OverlapUnknown: a NoGroup member that could hide the membership
// being tested) before the mixed and diverged claims, mixed only for a
// not-aligned multi-group unit, and the conservative whole-series aggregation
// in which a proven divergence outranks unverifiability and any unverifiable
// season blocks the best claim.
package align

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/release"
)

// specialSeason is the TVDB season number Sonarr files specials under.
const specialSeason = 0

// ScopeKind names the semantic comparison scope resolved for an item: which
// branch of the movie / season / offered / whole-series dispatch fired.
// It travels with the resolved groups in scopeResult so consumers (compare's
// findings and audit's rendered Scope column) branch and label from the one
// decision instead of re-deriving it.
type ScopeKind int

const (
	// ScopeWholeSeries is a whole-series comparison: a Sonarr item with no
	// positive mapped TVDB season and not a special (an absolute-numbered run
	// like One Piece, or a title-only match).
	ScopeWholeSeries ScopeKind = iota
	// ScopeMovie is a Radarr movie compared against its own groups.
	ScopeMovie
	// ScopeSeason is a series scoped to a positive mapped TVDB season (exact).
	ScopeSeason
	// ScopeOffered is a unit the app OFFERS in the feed and does not compare: a
	// film or special whose upstream season is a mapped zero, so it lands in
	// Sonarr's season-0 bucket, which can hold a different work entirely, and
	// the map does not place it on episodes the item lists.
	ScopeOffered
	// ScopeEpisodes is an entry judged on exactly the files on a set of
	// (season, episode) pairs the map places it on, like a mapped season: a
	// film or special filed under season 0 whose season-0 episodes the item
	// lists, an entry that is part of a positive season, placed on some of the
	// episodes the item lists there, or a translated order's set (TranslateOrder).
	ScopeEpisodes
)

// Entry is what one match says about the entry under comparison beyond its
// item: the record, the positive seasons sibling records map
// (mapping.Index.SiblingSeasons), the entry's own season ranges, its
// season-0 episodes, its episodes of its positive season and its aired
// placements on the series (all from mapping.Index.MappingFor). A
// whole-series comparison reads the seasons, the episodes scope reads
// Specials or Episodes, and a series in another order reads Placements.
type Entry struct {
	Record         *mapping.Record
	SiblingSeasons []int
	Seasons        []mapping.SeasonRange
	Specials       []int
	Episodes       []int
	Placements     []mapping.Placement
	// AniListID is the SeaDex entry's own id, not Record.AniListID, which a
	// title-fallback match leaves 0.
	AniListID int
}

// scopeResult is the single scoping decision returned by scope: the semantic
// Kind, the on-disk release groups to compare against, whether the scoped unit
// has any file on disk, and whether the comparison is approximate (an offered
// bucket holding any file, or a whole-series aggregate spanning more than one
// season or group).
type scopeResult struct {
	// Revisions is the held reading per normalized group for a single unit: the
	// item's for a movie, the season's for a mapped season, the held episodes'
	// for placed episodes, nil otherwise.
	Revisions map[string]release.Revision
	Groups    []string
	// Pairs are the placed episodes judged and Missing those of them with no
	// file, on ScopeEpisodes only.
	Pairs   []Pair
	Missing []Pair
	Kind    ScopeKind
	// Season is the season a ScopeSeason result judges.
	Season  int
	HasFile bool
	Approx  bool
}

// RecordSeason resolves, from a mapping record ALONE, which season the record pins
// and which scope kind pins it: a mapped zero is offered, an absent season is a
// whole-series comparison, a positive season keeps its season.
//
// The dispatch input is the season's PRESENCE, because an absent season and a
// mapped zero mean opposite things upstream and both leave SeasonTvdb 0. A
// positive season is never overridden: FLCL has no season 0.
func RecordSeason(rec *mapping.Record) (kind ScopeKind, season int) {
	switch rec.SeasonPresence() {
	case mapping.SeasonPresent:
		if rec.HasMappedSeason() {
			return ScopeSeason, rec.SeasonTvdb
		}
		return ScopeOffered, specialSeason
	case mapping.SeasonAbsent:
		return ScopeWholeSeries, 0
	}
	// Unknown has no placement to read: a positive season still pins that
	// season, and anything else is the whole series. It never returns offered,
	// which mapping.Record.SonarrSpecial's equivalence rests on.
	if rec.HasMappedSeason() {
		return ScopeSeason, rec.SeasonTvdb
	}
	return ScopeWholeSeries, 0
}

// scope resolves the comparison scope of a matched entry once, for every
// consumer: the semantic Kind plus the on-disk release groups, file presence,
// and approximation flag that go with it. specials are the entry's placed
// season-0 episodes, episodes its placed episodes of its positive season.
func scope(item *library.Item, rec *mapping.Record, specials, episodes []int) scopeResult {
	// The ARR decides the movie scope, ahead of anything the record says: a
	// Radarr item is a movie even when a broken upstream mapping carries a
	// season for it.
	if item.Arr == library.ArrRadarr {
		return scopeResult{
			Kind: ScopeMovie, Groups: item.Groups, HasFile: item.HasFile, Revisions: item.Revisions,
		}
	}
	switch kind, season := RecordSeason(rec); kind {
	case ScopeSeason:
		if placed, ok := partOfSeason(item, season, episodes); ok {
			return placed
		}
		// Group presence doubles as file presence here and in the specials branch:
		// release.Classify falls back to the literal NOGRP for a group-less file.
		return seasonScope(item, season)
	case ScopeOffered:
		if placed, ok := episodesScope(item, pairsOf(specialSeason, specials)); ok {
			return placed
		}
		// The bucket is read for what it HOLDS, never to attribute a file to this
		// entry, so Approx means "never attributed" and must stay true for a
		// SINGLE-group bucket too: that one escapes every multi-group guard.
		g := item.SeasonGroups[season]
		return scopeResult{Kind: ScopeOffered, Groups: g, HasFile: len(g) > 0, Approx: len(g) > 0}
	default:
		// Everything left is a whole-series comparison with no single-unit scope;
		// Decide resolves it by conservative per-real-season aggregation.
		return scopeResult{Kind: ScopeWholeSeries}
	}
}

// seasonScope judges every file of the positive season.
func seasonScope(item *library.Item, season int) scopeResult {
	g := item.SeasonGroups[season]
	return scopeResult{
		Kind: ScopeSeason, Season: season, Groups: g, HasFile: len(g) > 0, Revisions: item.SeasonRevisions[season],
	}
}

// translatedScope judges a placed translation's files: a promoted season's,
// or those on its pairs. Every pair is an episode Sonarr lists, so one with
// no file reads missing; false when a pair's file state is unknown.
func translatedScope(item *library.Item, t *Translation) (scopeResult, bool) {
	if t.Kind == ScopeSeason {
		_, listed := item.Listed[t.Season] // absent when a file on it was not read
		return seasonScope(item, t.Season), listed
	}
	scoped, known := pairsScope(t.Pairs, func(p Pair) (library.ListedEpisode, bool) {
		if p.Season == specialSeason {
			return item.Specials[p.Episode], !item.SpecialsUnknown()
		}
		listed, ok := item.Listed[p.Season]
		return listed[p.Episode], ok
	})
	if !known {
		return scopeResult{Kind: ScopeEpisodes, Pairs: t.Pairs}, false
	}
	return scoped, true
}

// partOfSeason scopes an entry to its placed episodes of season when they
// are a proper part of the episodes the item lists there. An equal set is the
// season itself, and an unknown listing, or a placed episode the item does
// not list, leaves the season scope: nothing then shows which files are this
// entry's.
func partOfSeason(item *library.Item, season int, episodes []int) (scopeResult, bool) {
	if len(episodes) == 0 || len(episodes) >= len(item.Listed[season]) {
		return scopeResult{}, false
	}
	return episodesScope(item, pairsOf(season, episodes))
}

// episodesScope judges the files on the placed pairs, false when there are
// none or the item lists one of them not at all, its season's episodes
// unread included: a file Sonarr cannot import there must not be asked for.
func episodesScope(item *library.Item, placed []Pair) (scopeResult, bool) {
	return pairsScope(placed, listedIn(item))
}

// pairsScope is episodesScope over lookup's answer for each pair, false
// when there are none or lookup lists one of them not at all.
func pairsScope(placed []Pair, lookup func(Pair) (library.ListedEpisode, bool)) (scopeResult, bool) {
	if len(placed) == 0 {
		return scopeResult{}, false
	}
	res := scopeResult{Kind: ScopeEpisodes, Pairs: placed}
	readings := make(map[string][]release.Revision)
	for _, p := range placed {
		held, listed := lookup(p)
		switch {
		case !listed:
			return scopeResult{}, false
		case !held.HasFile:
			res.Missing = append(res.Missing, p)
			continue
		}
		res.HasFile = true
		if _, seen := readings[held.Group]; !seen {
			res.Groups = append(res.Groups, held.Group)
		}
		readings[held.Group] = append(readings[held.Group], held.Revision)
	}
	slices.Sort(res.Groups)
	if res.HasFile {
		res.Revisions = make(map[string]release.Revision, len(readings))
		for group, revs := range readings {
			res.Revisions[group] = release.NewestRevision(revs...)
		}
	}
	return res, true
}

// listedIn looks up the episode item lists at a pair: season 0's in
// Specials, a positive season's in Listed.
func listedIn(item *library.Item) func(Pair) (library.ListedEpisode, bool) {
	return func(p Pair) (library.ListedEpisode, bool) {
		if p.Season == specialSeason {
			held, ok := item.Specials[p.Episode]
			return held, ok
		}
		held, ok := item.Listed[p.Season][p.Episode]
		return held, ok
	}
}

// pairsOf is episodes of season as pairs.
func pairsOf(season int, episodes []int) []Pair {
	out := make([]Pair, 0, len(episodes))
	for _, ep := range episodes {
		out = append(out, Pair{Season: season, Episode: ep})
	}
	return out
}

// Pair is one episode of a Sonarr series, by its season and episode number.
type Pair struct {
	Season  int
	Episode int
}

func comparePairs(a, b Pair) int {
	return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.Episode, b.Episode))
}

// SeriesEpisode is one episode a Sonarr series lists in its chosen order,
// with the TVDB episode id Sonarr keeps on it, 0 when Sonarr has none.
type SeriesEpisode struct {
	Season  int
	Episode int
	TVDBID  int
}

// PlaceCause says why a copy could not be placed on its series' episodes.
type PlaceCause int

const (
	// Placed means every placement resolved.
	Placed PlaceCause = iota
	// NotPlaced means the entry lands on no episode of the series.
	NotPlaced
	// OrderNoMappingID means animap gives no TVDB episode id for a placement.
	OrderNoMappingID
	// OrderNoSonarrID means an id is not in the series' listing while Sonarr
	// lists some episode of it with id 0: a refresh in Sonarr fixes it.
	OrderNoSonarrID
	// OrderNotInOrder means an id is not in the listing although every listed
	// episode has one: TheTVDB built the order from other episode records.
	OrderNotInOrder
)

// String is the cause's wire name, "" for Placed.
func (c PlaceCause) String() string {
	switch c {
	case NotPlaced:
		return "not_placed"
	case OrderNoMappingID:
		return "order_no_mapping_id"
	case OrderNoSonarrID:
		return "order_no_sonarr_id"
	case OrderNotInOrder:
		return "order_not_in_order"
	default:
		return ""
	}
}

// Numbering says whether a translated copy's pairs are its aired placement's.
type Numbering int

const (
	// NumberingNone is an untranslated copy's.
	NumberingNone Numbering = iota
	// NumberingSame means the translated pairs equal the aired pairs as a set,
	// so the feed's aired label names exactly the copy's episodes in Sonarr.
	NumberingSame
	// NumberingDiffers means they do not.
	NumberingDiffers
)

// String is the numbering's wire name, "" for NumberingNone.
func (n Numbering) String() string {
	switch n {
	case NumberingSame:
		return "same"
	case NumberingDiffers:
		return "differs"
	default:
		return ""
	}
}

// Translation is an entry's scope in its series' own episode order. Pairs
// (sorted), Kind and Numbering are set only when Cause is Placed, Season only
// on ScopeSeason. Found of Total counts the distinct aired episodes the entry
// lands on whose TVDB episode id the listing holds.
type Translation struct {
	Pairs     []Pair
	Kind      ScopeKind
	Season    int
	Numbering Numbering
	Cause     PlaceCause
	Found     int
	Total     int
}

// TranslateOrder places an entry on a Sonarr series by TVDB episode id,
// listed being every episode the series lists in its chosen order, season 0
// included, and placed the entry's placements on that series. Placements on
// one aired episode count once. When every id resolves, the pairs are one
// episode set with no season-shape rule, promoted to ScopeSeason when they
// are every listed episode of one positive season; otherwise the Cause names
// the first of not_placed, order_no_mapping_id, order_no_sonarr_id and
// order_not_in_order that holds.
func TranslateOrder(listed []SeriesEpisode, placed []mapping.Placement) Translation {
	byID, sonarrLacksID := listingIDs(listed)
	seen := make(map[Pair]struct{}, len(placed))
	var aired, pairs []Pair
	mappingLacksID := false
	for _, p := range placed {
		at := Pair{Season: p.Season, Episode: p.Episode}
		if _, dup := seen[at]; dup {
			continue
		}
		seen[at] = struct{}{}
		aired = append(aired, at)
		if p.TVDBID == 0 {
			mappingLacksID = true
		} else if to, ok := byID[p.TVDBID]; ok {
			pairs = append(pairs, to)
		}
	}
	t := Translation{Found: len(pairs), Total: len(aired)}
	switch {
	case t.Total == 0:
		t.Cause = NotPlaced
	case mappingLacksID:
		t.Cause = OrderNoMappingID
	case t.Found < t.Total && sonarrLacksID:
		t.Cause = OrderNoSonarrID
	case t.Found < t.Total:
		t.Cause = OrderNotInOrder
	}
	if t.Cause != Placed {
		return t
	}
	// Two aired episodes animap gives one id would otherwise count one
	// Sonarr episode twice in the set.
	slices.SortFunc(pairs, comparePairs)
	t.Pairs = slices.Compact(pairs)
	t.Kind = ScopeEpisodes
	if season, ok := wholeSeason(listed, t.Pairs); ok {
		t.Kind, t.Season = ScopeSeason, season
	}
	slices.SortFunc(aired, comparePairs)
	t.Numbering = NumberingDiffers
	if slices.Equal(t.Pairs, aired) {
		t.Numbering = NumberingSame
	}
	return t
}

// Special reports whether every pair is in season 0, so the copy is a
// special in its series' order; false for a translation that did not place.
func (t *Translation) Special() bool {
	return len(t.Pairs) > 0 && !slices.ContainsFunc(t.Pairs, func(p Pair) bool { return p.Season != specialSeason })
}

// Translate is e's translation onto item's own episode order, nil when item
// is judged in aired order: a movie, a series in aired order, or one in
// another order whose episode list is unread, which cannot translate
// (OrderUnread).
func Translate(item *library.Item, e *Entry) *Translation {
	if item.Order == nil || item.EpisodeTVDB == nil {
		return nil
	}
	t := TranslateOrder(seriesEpisodes(item), e.Placements)
	return &t
}

// OrderUnread reports whether item is a series in another order than the
// aired one whose episode list was not read: its files cannot be placed in
// that order, so it is judged as a placeholder is.
func OrderUnread(item *library.Item) bool {
	return item.Order != nil && item.EpisodeTVDB == nil
}

// seriesEpisodes is every episode item lists, ordered by season and
// episode, so a TVDB episode id Sonarr repeats resolves the same way on
// every pass.
func seriesEpisodes(item *library.Item) []SeriesEpisode {
	var out []SeriesEpisode
	for season, eps := range item.EpisodeTVDB {
		for ep, id := range eps {
			out = append(out, SeriesEpisode{Season: season, Episode: ep, TVDBID: id})
		}
	}
	slices.SortFunc(out, func(a, b SeriesEpisode) int {
		return comparePairs(Pair{Season: a.Season, Episode: a.Episode}, Pair{Season: b.Season, Episode: b.Episode})
	})
	return out
}

// listingIDs indexes listed by TVDB episode id, the first episode keeping a
// repeated id, and reports whether any listed episode has id 0.
func listingIDs(listed []SeriesEpisode) (byID map[int]Pair, lacksID bool) {
	byID = make(map[int]Pair, len(listed))
	for _, ep := range listed {
		if ep.TVDBID == 0 {
			lacksID = true
			continue
		}
		if _, dup := byID[ep.TVDBID]; !dup {
			byID[ep.TVDBID] = Pair{Season: ep.Season, Episode: ep.Episode}
		}
	}
	return byID, lacksID
}

// wholeSeason reports the positive season whose every listed episode the
// sorted pairs are; season 0 is never promoted.
func wholeSeason(listed []SeriesEpisode, pairs []Pair) (int, bool) {
	season := pairs[0].Season
	if season == specialSeason || pairs[len(pairs)-1].Season != season {
		return 0, false
	}
	inSeason := make(map[int]struct{})
	for _, ep := range listed {
		if ep.Season == season {
			inSeason[ep.Episode] = struct{}{}
		}
	}
	if len(inSeason) != len(pairs) {
		return 0, false
	}
	return season, true
}

// String names the scope kind for an operator-facing label: "movie",
// "season", "offered", "episodes", or "series" for a whole-series comparison.
// It is the one home of that vocabulary, shared by the daemon's finding line
// and the audit report's scope cell (which adds the season NUMBER for
// ScopeSeason and the episodes for ScopeEpisodes).
func (k ScopeKind) String() string {
	switch k {
	case ScopeMovie:
		return "movie"
	case ScopeSeason:
		return "season"
	case ScopeOffered:
		return "offered"
	case ScopeEpisodes:
		return "episodes"
	default:
		return "series"
	}
}

// MarshalJSON encodes the kind as its String() name, so a machine-readable
// consumer reads the same vocabulary a human does instead of an integer whose
// meaning is this file's iota order.
//
// The type owns its own encoding deliberately.
func (k ScopeKind) MarshalJSON() ([]byte, error) {
	return json.Marshal(k.String())
}

// ClaimsCoverage reports whether this (item, record) pair may stand in for
// SeaDex covering the item's files: all but a season-0 film or special, which
// answers at most for its own episodes, never for the series.
//
// It must resolve the SCOPE rather than read the record: scope's arr-first early
// return keeps a Radarr-owned film with a mapped zero comparable as a movie, so a
// record-keyed predicate would strip its coverage. No file state is read, so a
// partial walk changes no answer.
func ClaimsCoverage(item *library.Item, rec *mapping.Record) bool {
	return scope(item, rec, nil, nil).Kind != ScopeOffered
}

// PlacedInSeries reports whether the map places e on some unit of the Sonarr
// series its record's TVDB id names. It is false for an entry offered on
// season 0 with no placed episode, whose bucket can hold another work, and for
// an entry with a Radarr route placed on no season: a film is one work TVDB
// files under a parent series, so the parent's seasons are not its file.
func PlacedInSeries(e *Entry) bool {
	switch kind, _ := RecordSeason(e.Record); kind {
	case ScopeOffered:
		return len(e.Specials) > 0
	case ScopeWholeSeries:
		return !e.Record.RadarrRoute() || len(e.Seasons) > 0
	default:
		return true
	}
}

// HoldsFile reports whether item may hold e's file on the unit Decide judges
// it on, false when that unit provably holds none. A placeholder, a series
// in another order that is unread or does not translate, and a withheld
// comparison hold one whatever the placement: their files are unknown, not
// placed or not trusted to be e's. A translated copy holds one when its
// translated scope does. Otherwise a Sonarr series e is not PlacedInSeries
// holds none, and unread season-0 episodes of a specials placement hold one.
func HoldsFile(item *library.Item, e *Entry) bool {
	if !item.Comparable() || OrderUnread(item) {
		return true
	}
	t := Translate(item, e)
	switch {
	case withholding(item, e, t) != WithheldNone, t != nil && t.Cause != Placed:
		return true
	case t != nil:
		scoped, known := translatedScope(item, t)
		return !known || scoped.HasFile
	case item.Arr == library.ArrRadarr:
		return item.HasFile
	case !PlacedInSeries(e):
		return false
	case len(e.Specials) > 0:
		return item.SpecialsUnknown() || slices.ContainsFunc(e.Specials, func(ep int) bool { return item.Specials[ep].HasFile })
	}
	if scoped := scope(item, e.Record, nil, e.Episodes); scoped.Kind != ScopeWholeSeries {
		return scoped.HasFile
	}
	return summarizeWholeSeries(item, &Listing{}, e.SiblingSeasons, e.Seasons).Seasons > 0
}

// ItemKind resolves the comparison scope kind of a library item that has no
// SeaDex-associated mapping record (an item enumerated by the audit's reverse
// catalogue, not matched to a SeaDex entry): a Radarr movie scopes to the
// movie, a Sonarr series has no per-season mapping and reads as the
// whole-series comparison.
func ItemKind(item *library.Item) ScopeKind {
	return scope(item, &mapping.Record{}, nil, nil).Kind
}

// summary is the per-real-season aggregate summarizeWholeSeries collects: the
// sorted, deduped union of on-disk groups; how many real seasons (season 0
// excluded) carried files; and whether any of those seasons matched an
// alt-only group, proved unlisted, or was unverifiable (unknown group evidence
// on one side of its comparison).
type summary struct {
	Groups []string
	// superseded is the set of best groups held behind the listing once each
	// group's held revision is folded across the counted seasons, and held
	// the folded reading per best group.
	superseded  []string
	held        map[string]release.Revision
	Seasons     int
	AnyAlt      bool
	AnyUnlisted bool
	// AnyUnverified marks at least one filed real season whose comparison was
	// indeterminate, which blocks the whole-series best claim without proving a downgrade.
	AnyUnverified bool
	// Approx marks the comparison approximate when the aggregate spans more than one
	// season or group, so the single recommendation applies to a coarse aggregate.
	Approx bool
}

// summarizeWholeSeries walks the item's real seasons (season 0 excluded), unions
// their on-disk groups (sorted, deduped), and classifies each filed season under
// release.GroupsOverlap for wholeSeriesStanding to collapse. Which of those
// seasons are THIS entry's is ownSeason's single-source call. Reachable edge: an
// item whose every season belongs to siblings sums to ZERO seasons.
func summarizeWholeSeries(item *library.Item, listing *Listing, siblingSeasons []int, seasons []mapping.SeasonRange) summary {
	var units []seasonUnit
	for season, groups := range item.SeasonGroups {
		if season != specialSeason && len(groups) > 0 && ownSeason(season, siblingSeasons, seasons) {
			units = append(units, seasonUnit{groups: groups, revisions: item.SeasonRevisions[season]})
		}
	}
	return summarize(units, listing)
}

// seasonUnit is what one season holds for an entry.
type seasonUnit struct {
	revisions map[string]release.Revision
	groups    []string
}

// pairUnits is what each season holds of pairs, sorted; a season without a
// file on any of them is left out. ok is false for pairs of one season alone,
// which are one unit.
func pairUnits(item *library.Item, pairs []Pair) (units []seasonUnit, ok bool) {
	if pairs[0].Season == pairs[len(pairs)-1].Season {
		return nil, false
	}
	for len(pairs) > 0 {
		n := slices.IndexFunc(pairs, func(p Pair) bool { return p.Season != pairs[0].Season })
		if n < 0 {
			n = len(pairs)
		}
		if scoped, known := pairsScope(pairs[:n], listedIn(item)); known && scoped.HasFile {
			units = append(units, seasonUnit{groups: scoped.Groups, revisions: scoped.Revisions})
		}
		pairs = pairs[n:]
	}
	return units, true
}

// summarize judges each unit by itself, so that one good season does not
// answer for another.
func summarize(units []seasonUnit, listing *Listing) summary {
	seen := make(map[string]struct{})
	var s summary
	var bestGroups []string
	readings := make(map[string][]release.Revision)
	for _, u := range units {
		s.Seasons++
		s.Groups = appendMissingGroups(s.Groups, seen, u.groups)
		switch groupLadder(u.groups, listing) {
		case StandingAlt:
			s.AnyAlt = true
		case StandingUnlisted:
			s.AnyUnlisted = true
		case StandingUnverified:
			s.AnyUnverified = true
		case StandingBest:
			bestGroups = append(bestGroups, u.groups...)
			for _, group := range u.groups {
				normalized := release.NormalizeGroup(group)
				readings[normalized] = append(readings[normalized], u.revisions[normalized])
			}
		case StandingNoFile, StandingBestSuperseded:
			// unreachable: a unit holds a file and groupLadder never reads
			// revisions
		}
	}
	// The listing's newest revision spans the whole entry, so a season with no
	// reissued episode must not read behind it on its own: the held side is
	// folded across the counted seasons first.
	s.held = make(map[string]release.Revision, len(readings))
	for group, revs := range readings {
		s.held[group] = release.NewestRevision(revs...)
	}
	s.superseded = supersededGroups(bestGroups, s.held, listing)
	slices.Sort(s.Groups)
	s.Approx = s.Seasons > 1 || len(s.Groups) > 1
	return s
}

// ownSeason reports whether a filed real season belongs to the entry under
// comparison: named by one of the entry's own ranges when it has any, else not
// claimed by a sibling record.
func ownSeason(season int, siblingSeasons []int, seasons []mapping.SeasonRange) bool {
	if len(seasons) > 0 {
		return slices.ContainsFunc(seasons, func(r mapping.SeasonRange) bool { return r.Season == season })
	}
	return !slices.Contains(siblingSeasons, season)
}

// appendMissingGroups appends each group not already in seen to out, recording
// it in seen, and returns the grown slice.
func appendMissingGroups(out []string, seen map[string]struct{}, groups []string) []string {
	for _, group := range groups {
		if _, dup := seen[group]; dup {
			continue
		}
		seen[group] = struct{}{}
		out = append(out, group)
	}
	return out
}

// PairLabel renders sorted pairs for an operator, runs collapsed: [0:9 0:10
// 1:3] is "S00E09-E10, S01E03". It is "" for none.
func PairLabel(pairs []Pair) string {
	var parts []string
	for i := 0; i < len(pairs); {
		j := i
		for j+1 < len(pairs) && pairs[j+1] == (Pair{Season: pairs[j].Season, Episode: pairs[j].Episode + 1}) {
			j++
		}
		part := fmt.Sprintf("S%02dE%02d", pairs[i].Season, pairs[i].Episode)
		if j > i {
			part += fmt.Sprintf("-E%02d", pairs[j].Episode)
		}
		parts = append(parts, part)
		i = j + 1
	}
	return strings.Join(parts, ", ")
}

// Unread reports whether item is a series in another order whose episodes e
// stands on were not read this time: the episode list, or the file on one of
// them. Nothing is known then, which is not "maybe": an earlier result stays.
func Unread(item *library.Item, e *Entry) bool {
	if OrderUnread(item) {
		return true
	}
	t := Translate(item, e)
	if t == nil || t.Cause != Placed {
		return false
	}
	_, known := translatedScope(item, t)
	return !known
}
