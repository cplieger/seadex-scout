package align

import (
	"encoding/json"
	"slices"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
)

// Standing is the file-first group-ladder state of the scoped on-disk unit
// against the SeaDex best and alt group sets: file presence is decided before
// anything else, then proven-best, then unverifiable evidence, then alt, then
// unlisted.
type Standing int

const (
	// StandingNoFile means the scoped unit has no file on disk (for a
	// whole-series comparison: no real season carries files).
	StandingNoFile Standing = iota
	// StandingUnverified means the comparison is unverifiable: the
	// release-group evidence on exactly one side is unknown (release.NoGroup)
	// and could hide the very membership being tested, so neither alignment
	// nor divergence is proven. Also covers a proven-divergent best comparison
	// whose alt placement is indeterminate (read this as "the verdict cannot
	// be determined", not "nothing is known") and a placeholder whose file
	// state could not be read at all (library.Item.Comparable false).
	StandingUnverified
	// StandingBest means a known best group, or by its files' sizes a best
	// release, is proven present on the scoped unit, a group at a revision at
	// least as new as the one SeaDex lists or with revision evidence missing on
	// either side.
	StandingBest
	// StandingBestSuperseded means a known best group is proven present, but
	// for every best group the unit holds, the newest revision held is provably
	// older than the newest one SeaDex lists for it (release.RevisionBehind): an
	// upgrade within the same group.
	StandingBestSuperseded
	// StandingAlt means a known alt group, or by its files' sizes an alt, is
	// proven present on the scoped unit, the best comparison having proven
	// divergent (all evidence known, no best group on disk).
	StandingAlt
	// StandingUnlisted means every group on both sides is known evidence and
	// the unit's groups match neither prepared set: a proven divergence.
	StandingUnlisted
)

// Outcome is the linearized comparison decision shared by the daemon's
// compare pass and the audit report, in the one branch order both flows
// follow: a copy its series' order does not place first, then a withheld
// comparison (both decided before files are read), then file presence
// before the entry state (no file beats the no-best nudge), the no-best
// fallback before any group comparison, proven alignment over everything
// group-shaped, unverifiable evidence before the mixed and diverged claims,
// and mixed over the single-group divergence.
type Outcome int

const (
	// OutcomeNoFile means there is nothing on disk to judge. The daemon stays
	// silent (report-by-exception); the audit records no_file.
	OutcomeNoFile Outcome = iota
	// OutcomeWithheld means the comparison is not made because the item's
	// placement of the entry is not trusted (Decision.Withheld says why).
	// Neither consumer reads a Standing or a group beside it: the daemon stays
	// silent and the audit records withheld.
	OutcomeWithheld
	// OutcomeNotPlaced means the series' own episode order does not place the
	// entry (Decision.Translated's Cause says why), so no file is judged:
	// the daemon stays silent and the audit records unattributed.
	OutcomeNotPlaced
	// OutcomeNoBest means the prepared best set is empty, so there is no
	// group comparison to act on; the entry state (classify.Fallback) decides
	// the nudge each consumer emits.
	OutcomeNoBest
	// OutcomeAligned means a known best group is proven present.
	OutcomeAligned
	// OutcomeSuperseded means the unit holds a best group only at an older
	// revision than SeaDex lists: the actionable same-group upgrade.
	OutcomeSuperseded
	// OutcomeUnverifiable means the comparison is indeterminate: unknown group
	// evidence on one side could hide an alignment, so the daemon emits an
	// informational finding and the audit records unverified.
	OutcomeUnverifiable
	// OutcomeMixed means the unit is not aligned and its group evidence spans more
	// than one member, so no single current group can be attributed - a
	// manual-review nudge rather than a false divergence.
	OutcomeMixed
	// OutcomeDiverged means the unit is provenly not aligned with a single
	// attributable group state: the actionable divergence.
	OutcomeDiverged
)

// WithholdReason names why a comparison was withheld.
type WithholdReason int

const (
	// WithheldNone means the comparison was not withheld.
	WithheldNone WithholdReason = iota
	// WithheldAniList means Sonarr's AniList ids for the series exclude the
	// entry.
	WithheldAniList
)

// String names the reason for an operator: "anilist", or "" for none.
func (r WithholdReason) String() string {
	switch r {
	case WithheldAniList:
		return "anilist"
	default:
		return ""
	}
}

// MarshalJSON encodes the reason as its String() name.
func (r WithholdReason) MarshalJSON() ([]byte, error) {
	return json.Marshal(r.String())
}

// Listing is the SeaDex side of one comparison.
type Listing struct {
	// BestRevisions is the NEWEST revision SeaDex lists for each normalized
	// best group (classify.BestRevisions). A group missing from it reads as an
	// unknown revision, which never claims an upgrade.
	BestRevisions map[string]release.Revision
	// BestSizes holds the size of every file of the best releases, and Sizes that
	// of every release the unit may be told as (classify.FileSizes). They decide
	// ahead of the groups (sizeStanding).
	BestSizes map[int64]bool
	Sizes     map[int64]bool
	// Downloads holds, for each release that could be recommended, the episodes it
	// surely has a file for (classify.EpisodeSpans); its order is the caller's.
	Downloads [][]payload.EpisodeSpan
	Best      []string
	Alt       []string
}

// Decision is the shared comparison decision for one matched (item, record):
// the resolved scope kind, the groups the unit was judged against (the scoped
// set, or the whole-series union), the file-first group-ladder Standing, the
// linearized Outcome, whether the comparison is approximate, and whether the
// prepared best set was empty.
type Decision struct {
	// Groups is the group set the unit was judged against - the scoped set or
	// the whole-series union - and is always owned by the caller: Decide never
	// returns a slice aliasing the library snapshot, whichever branch fired.
	Groups []string
	// From is set only with PartlyBest: the places in Listing.Downloads of the
	// releases that have every one of Pairs.
	From []int
	// SupersededGroups, SupersededHeld, HeldRevision and ListedRevision are set
	// only for StandingBestSuperseded: the sorted normalized best groups held at
	// an older revision, each one's held revision as Decide compared it, the
	// NEWEST revision held across them, and the NEWEST revision SeaDex lists
	// across them. A per-group question reads SupersededHeld, never the
	// aggregates.
	SupersededGroups []string
	SupersededHeld   map[string]release.Revision
	// Pairs and MissingPairs are set only for ScopeEpisodes: the episodes
	// judged, sorted, and the entry's placed ones with no file. Episodes and
	// MissingEpisodes are their episode numbers when every pair is in Season.
	Pairs           []Pair
	MissingPairs    []Pair
	Episodes        []int
	MissingEpisodes []int
	// Translated is the entry's translation onto a series Sonarr numbers in
	// another order (Translate), nil for a copy judged in aired order.
	Translated *Translation
	// Held is the files of the judged unit, caller-owned like Groups.
	Held           Held
	HeldRevision   release.Revision
	ListedRevision release.Revision
	Kind           ScopeKind
	Standing       Standing
	Outcome        Outcome
	// Season is the shared non-negative TVDB season label both consumers stamp on
	// their output: the season a ScopeSeason comparison judges, the placed
	// episodes' one season for ScopeEpisodes, else 0.
	Season int
	// Withheld is set only on OutcomeWithheld.
	Withheld WithholdReason
	Approx   bool
	NoBest   bool
	// BySize reports that file sizes decided the Standing, not the groups' names.
	BySize bool
	// PartlyBest reports that the unit's other files are from a best release: the
	// decision is about the rest, on ScopeEpisodes with their Pairs and Groups.
	PartlyBest bool
}

// Decide resolves the one comparison decision the daemon's compare pass and the
// audit report both project their vocabulary from. A series Sonarr numbers in
// another order is judged on the entry's translation (Translate), and is not
// placed when that fails. Otherwise Seasons (the entry's TVDB ranges) bound a
// whole-series comparison when present, else SiblingSeasons are dropped from
// it; Specials or Episodes decide the episodes scope. A comparison
// Withholding names a reason for is withheld with its scope kind and season,
// whatever the item's files hold.
func Decide(item *library.Item, e *Entry, listing *Listing) Decision {
	noBest := len(listing.Best) == 0
	t := Translate(item, e)
	if reason := withholding(item, e, t); reason != WithheldNone {
		d := Decision{Outcome: OutcomeWithheld, Withheld: reason, NoBest: noBest}
		d.Kind, d.Season = RecordSeason(e.Record)
		if t != nil && t.Cause == Placed {
			d.Kind, d.Season, d.Translated = t.Kind, t.Season, t
		}
		return d
	}
	if t != nil && t.Cause != Placed {
		return unplaced(item, t, noBest)
	}
	scoped, known := scope(item, e.Record, e.Specials, e.Episodes), !OrderUnread(item)
	if t != nil {
		scoped, known = translatedScope(item, t)
	}
	d := Decision{Kind: scoped.Kind, NoBest: noBest, Translated: t}
	d.setScope(&scoped)
	switch {
	case !item.Comparable() || !known:
		// A placeholder's file state is MISSING, not empty (library.Item.Failed: a
		// series whose episode fetch failed, or a movie Radarr reports a file for
		// while sending no MovieFile payload), as is that of a series in another
		// order whose episode list is unread or whose translated pairs' files are.
		d.Standing = StandingUnverified
	case scoped.Kind == ScopeOffered:
		d.Groups, d.Approx, d.Held = slices.Clone(scoped.Groups), scoped.Approx, scoped.Held.clone()
		// HasFile keeps precedence over the kind: an EMPTY bucket proves absence
		// without attributing anything, so no_file stays the honest answer where
		// unverified would throw that proof away.
		if !scoped.HasFile {
			d.Standing = StandingNoFile
			break
		}
		d.Standing = StandingUnverified
	case scoped.Kind == ScopeWholeSeries:
		d.judgeSeries(item, e, listing)
	default:
		d.judgeUnit(item, e, &scoped, listing)
	}
	groups := len(d.Groups)
	if d.BySize || d.PartlyBest {
		// Each file is told by itself, however many groups made them.
		groups = 1
	}
	d.Outcome = outcomeOf(d.Standing, groups, d.NoBest)
	return d
}

// judgeSeries judges a whole series. An absolute-numbered run has no per-season
// mapping, so its single whole-series recommendation is judged against every
// real season on disk, conservatively: best only when every filed season
// provenly carries a best release.
func (d *Decision) judgeSeries(item *library.Item, e *Entry, listing *Listing) {
	s := summarizeWholeSeries(item, listing, e.SiblingSeasons, e.Seasons)
	d.Groups, d.Approx, d.Held = s.Groups, s.Approx, seasonsHeld(item, s.seasons)
	if d.Standing, d.BySize = seriesBySize(item, s.seasons, listing); d.BySize {
		return
	}
	d.Standing = wholeSeriesStanding(&s)
	if d.Standing == StandingBestSuperseded {
		d.setSuperseded(s.superseded, s.held, listing)
	}
}

// judgeUnit judges a single unit by its files' sizes, else by their groups. One its
// groups put at best is judged on its other files when they are upgradable; not a
// season another entry also maps, since they can be that entry's, and not a series in
// another order, whose numbers are not those in a release's names.
func (d *Decision) judgeUnit(item *library.Item, e *Entry, scoped *scopeResult, listing *Listing) {
	// Cloned at the edge: scope() takes the single-unit groups verbatim from
	// the library snapshot a concurrent daemon cycle owns and rebuilds, so
	// the exported Decision must not be a window into it.
	d.Groups, d.Approx, d.Held = slices.Clone(scoped.Groups), scoped.Approx, scoped.Held.clone()
	if d.Standing, d.BySize = unitBySize(item, &scoped.Held, listing); d.BySize {
		return
	}
	var behind []string
	d.Standing, behind = unitStanding(scoped, listing)
	switch {
	case d.Standing == StandingBestSuperseded:
		d.setSuperseded(behind, scoped.Revisions, listing)
		return
	case d.Standing != StandingBest, d.Kind == ScopeSeason && slices.Contains(e.SiblingSeasons, d.Season):
		return
	case d.Translated != nil:
		d.Standing = seasonsStanding(item, scoped.Held.Episodes, listing)
		return
	}
	if up, ok := upgradable(item, scoped, listing); ok {
		missing := d.MissingPairs
		d.PartlyBest, d.From, d.Standing, d.BySize = true, up.from, up.standing, up.bySize
		d.Kind, d.Groups, d.Held = up.scoped.Kind, up.scoped.Groups, up.scoped.Held.clone()
		d.setPairs(up.scoped.Pairs, missing)
	}
}

// seasonsStanding is the standing of an entry its groups put at best whose placed
// episodes can lie in several seasons: that of the first season holding no best group,
// since one season at best says nothing of the others.
func seasonsStanding(item *library.Item, held []Pair, listing *Listing) Standing {
	for len(held) > 0 {
		season := held[0].Season
		of := slices.DeleteFunc(slices.Clone(held), func(p Pair) bool { return p.Season != season })
		held = slices.DeleteFunc(slices.Clone(held), func(p Pair) bool { return p.Season == season })
		part, _ := episodesScope(item, of)
		if standing, _ := unitStanding(&part, listing); standing != StandingBest && standing != StandingBestSuperseded {
			return standing
		}
	}
	return StandingBest
}

// Withholding names why Decide withholds e's comparison on item, WithheldNone
// when it makes it: Sonarr's AniList ids excluding the entry withhold a
// season or whole-series one, a translated season included. The ids are
// series metadata a failed placeholder keeps, so they hold there too, except
// that an entry placed on episodes of its season is not withheld on a
// placeholder: the listing it lacks could place it on part of the season,
// which is exempt. A copy its series' order does not place is withheld as its aired
// placement would be, and one whose order is unread is not.
func Withholding(item *library.Item, e *Entry) WithholdReason {
	return withholding(item, e, Translate(item, e))
}

// withholding is Withholding over t, item's Translate.
func withholding(item *library.Item, e *Entry, t *Translation) WithholdReason {
	switch {
	case !aniListExcludes(item, e.AniListID), OrderUnread(item):
		return WithheldNone
	case t != nil && t.Cause == Placed && t.Kind == ScopeSeason:
		return WithheldAniList
	case t != nil && t.Cause == Placed:
		return WithheldNone
	}
	switch scope(item, e.Record, e.Specials, e.Episodes).Kind {
	case ScopeWholeSeries:
		return WithheldAniList
	case ScopeSeason:
		if item.Comparable() || len(e.Episodes) == 0 {
			return WithheldAniList
		}
	case ScopeMovie, ScopeOffered, ScopeEpisodes:
	}
	return WithheldNone
}

// aniListExcludes reports whether Sonarr links item to AniList entries that
// do not include id. An empty list excludes nothing.
func aniListExcludes(item *library.Item, id int) bool {
	return len(item.AniListIDs) > 0 && !slices.Contains(item.AniListIDs, id)
}

// setSuperseded records which groups are behind, each one's reading in held
// (the map supersededGroups compared), and the two revisions the claim
// compares.
func (d *Decision) setSuperseded(groups []string, held map[string]release.Revision, listing *Listing) {
	d.SupersededGroups = slices.Sorted(slices.Values(groups))
	d.SupersededHeld = make(map[string]release.Revision, len(d.SupersededGroups))
	heldRevs := make([]release.Revision, len(d.SupersededGroups))
	listed := make([]release.Revision, len(d.SupersededGroups))
	for i, group := range d.SupersededGroups {
		d.SupersededHeld[group] = held[group]
		heldRevs[i] = held[group]
		listed[i] = listing.BestRevisions[group]
	}
	d.HeldRevision = release.NewestRevision(heldRevs...)
	d.ListedRevision = release.NewestRevision(listed...)
}

func (d *Decision) setScope(scoped *scopeResult) {
	switch scoped.Kind {
	case ScopeSeason:
		d.Season = scoped.Season
	case ScopeEpisodes:
		d.setPairs(scoped.Pairs, scoped.Missing)
	case ScopeWholeSeries, ScopeMovie, ScopeOffered:
	}
}

// setPairs records the judged pairs, labelled by their season and episode
// numbers when they share one season.
func (d *Decision) setPairs(pairs, missing []Pair) {
	d.Pairs, d.MissingPairs = slices.Clone(pairs), slices.Clone(missing)
	if season := pairs[0].Season; !slices.ContainsFunc(pairs, func(p Pair) bool { return p.Season != season }) {
		d.Season = season
		d.Episodes, d.MissingEpisodes = episodeNumbers(pairs), episodeNumbers(missing)
	}
}

// episodeNumbers is the episode numbers of pairs, nil for none.
func episodeNumbers(pairs []Pair) []int {
	if len(pairs) == 0 {
		return nil
	}
	out := make([]int, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, p.Episode)
	}
	return out
}

// unitStanding derives the group-ladder standing of a single-unit scope (a
// movie, a mapped season or placed episodes; the offered kind takes its own
// arm in Decide ahead of this): file presence first, then the current groups
// matched against the best then the alt sets under the three-valued
// release.GroupsOverlap. It also returns the superseded groups when the
// standing is StandingBestSuperseded.
func unitStanding(scoped *scopeResult, listing *Listing) (standing Standing, behind []string) {
	switch {
	case !scoped.HasFile:
		return StandingNoFile, nil
	case len(scoped.Groups) == 0:
		return StandingUnverified, nil
	}
	return groupStanding(scoped.Groups, scoped.Revisions, listing)
}

// groupStanding is groupLadder plus the revision check: a proven best match
// is superseded only when every held best group is behind (supersededGroups),
// and the behind groups come back with it.
func groupStanding(current []string, held map[string]release.Revision, listing *Listing) (standing Standing, behind []string) {
	standing = groupLadder(current, listing)
	if standing != StandingBest {
		return standing, nil
	}
	if behind = supersededGroups(current, held, listing); len(behind) > 0 {
		return StandingBestSuperseded, behind
	}
	return StandingBest, nil
}

// groupLadder is the shared tri-state group ladder over a non-empty filed
// unit's current groups, revisions aside: the best rung first (a proven match
// wins, an unverifiable comparison short-circuits before the alt rung), then
// the alt rung under the same rules, and only an all-known matchless unit is
// unlisted.
func groupLadder(current []string, listing *Listing) Standing {
	switch release.GroupsOverlap(current, listing.Best) {
	case release.OverlapKnown:
		return StandingBest
	case release.OverlapUnknown:
		return StandingUnverified
	}
	switch release.GroupsOverlap(current, listing.Alt) {
	case release.OverlapKnown:
		return StandingAlt
	case release.OverlapUnknown:
		return StandingUnverified
	}
	return StandingUnlisted
}

// supersededGroups returns the normalized best groups the unit holds when EVERY
// one of them is provably an older revision than SeaDex lists, else nil. One
// current best group keeps the unit aligned, and an unlisted group riding along
// does not block the claim: the attributable group is known. NoGroup is never
// a best group here.
func supersededGroups(current []string, held map[string]release.Revision, listing *Listing) []string {
	best := make(map[string]struct{}, len(listing.Best))
	for _, group := range listing.Best {
		best[release.NormalizeGroup(group)] = struct{}{}
	}
	delete(best, release.NormalizeGroup(release.NoGroup))
	var behind []string
	for _, group := range current {
		normalized := release.NormalizeGroup(group)
		if _, ok := best[normalized]; !ok || slices.Contains(behind, normalized) {
			continue
		}
		if !release.RevisionBehind(held[normalized], listing.BestRevisions[normalized]) {
			return nil
		}
		behind = append(behind, normalized)
	}
	return behind
}

// wholeSeriesStanding collapses the per-real-season aggregate to the most
// conservative standing.
func wholeSeriesStanding(s *summary) Standing {
	switch {
	case s.Seasons == 0:
		return StandingNoFile
	case s.AnyUnlisted:
		return StandingUnlisted
	case s.AnyAlt:
		return StandingAlt
	case len(s.superseded) > 0:
		return StandingBestSuperseded
	case s.AnyUnverified:
		return StandingUnverified
	default:
		return StandingBest
	}
}

// unplaced is the decision on an item whose order t leaves the entry unplaced in.
func unplaced(item *library.Item, t *Translation, noBest bool) Decision {
	if holdsNothing(item) {
		return Decision{Kind: ScopeEpisodes, Standing: StandingNoFile, Outcome: OutcomeNoFile, NoBest: noBest}
	}
	return Decision{Kind: ScopeEpisodes, Standing: StandingUnverified, Outcome: OutcomeNotPlaced, Translated: t, NoBest: noBest}
}

// holdsNothing reports a series proven to have no file: Sonarr sent none, and its
// episode list, read whole, names none.
func holdsNothing(item *library.Item) bool {
	if item.HasFile || item.Failed || item.SpecialsFileUnknown {
		return false
	}
	for season := range item.EpisodeTVDB {
		if _, read := item.Listed[season]; season > 0 && !read {
			return false
		}
	}
	return true
}

// outcomeOf linearizes a standing into the shared branch order: file presence
// beats the no-best nudge, no-best beats any group comparison, proven
// alignment beats everything group-shaped, a proven same-group revision gap
// comes next (its group is attributable), an unverifiable comparison beats
// both the mixed nudge and the divergence claim (neither may be asserted on
// unknown evidence), and mixed (a not-aligned unit whose group evidence -
// including the unknown sentinel in a whole-series union - spans more than
// one member) beats the single-group divergence.
func outcomeOf(st Standing, groupCount int, noBest bool) Outcome {
	switch {
	case st == StandingNoFile:
		return OutcomeNoFile
	case noBest:
		return OutcomeNoBest
	case st == StandingBest:
		return OutcomeAligned
	case st == StandingBestSuperseded:
		return OutcomeSuperseded
	case st == StandingUnverified:
		return OutcomeUnverifiable
	case groupCount > 1 && (st == StandingAlt || st == StandingUnlisted):
		return OutcomeMixed
	case st == StandingAlt || st == StandingUnlisted:
		return OutcomeDiverged
	default:
		// Every Standing the ladder produces is handled above.
		return OutcomeUnverifiable
	}
}
