// Package compare turns matched SeaDex entries into one outcome per library
// copy: a finding, or the code naming why there is none. For each copy it
// classifies the SeaDex "best" releases, keeps those that pass the content
// filters (remux/dual-audio) AND are obtainable (on a public tracker, or on
// AnimeBytes when the operator enables it), and compares the surviving
// recommended release groups against the groups present on the library item.
// Trackers decide only what is announced: a copy holding any best the tag and
// content filters keep, obtainable or not, at its listed revision is at best.
// judgedOutcome decides an older revision or an undecided hold. A newer
// revision is announced only from bests that pass the filters and the toggle.
package compare

import (
	"cmp"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/seadex-scout/internal/align"
	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/filter"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
	"github.com/cplieger/seadex-scout/internal/tracker"
)

// Status is the comparison outcome for a finding.
type Status string

const (
	// StatusBetter means SeaDex recommends a release group the library lacks,
	// obtainable on a tracker the operator uses.
	StatusBetter Status = "better_release"
	// StatusNewerRevision means the library holds a SeaDex best group only at an
	// older revision (v1 against a listed v2, an original against a REPACK):
	// the same group's newer release, obtainable on a tracker the operator uses.
	StatusNewerRevision Status = "newer_revision"
	// StatusMixedGroup means the series' episodes span multiple groups; a manual
	// review nudge rather than a false "better release".
	StatusMixedGroup Status = "mixed_group_manual"
	// StatusIncomplete means the SeaDex entry is incomplete; nothing complete to grab.
	StatusIncomplete Status = "incomplete"
	// StatusTheoretical means the entry only names a theoretical best (not muxed).
	StatusTheoretical Status = "theoretical_best"
	// StatusUnverifiable means the comparison is indeterminate: the release
	// group evidence on exactly one side is unknown (a group-less on-disk
	// file or a group-less SeaDex release, both carried as the release.NoGroup
	// sentinel) and could hide an alignment - so neither a confident aligned
	// silence nor a better_release warning is honest.
	StatusUnverifiable Status = "unverifiable"
)

// findingTier is what a diverged unit already holds, measured against
// everything the entry lists rather than only what is recommended. It separates
// an optional upgrade from an overdue one.
type findingTier string

const (
	// TierAlt means the unit holds a group the entry lists but does not recommend
	// under the operator's filters: a SeaDex alt, or a best the filters exclude.
	TierAlt findingTier = "alt"
	// tierUnlisted means every group the unit holds is known and the entry lists
	// none of them.
	tierUnlisted findingTier = "unlisted"
)

// Finding is one comparison result for a library item. Its identity is
// derived from these fields by internal/finding.
type Finding struct {
	Kind             string
	Reason           string
	Arr              string
	CurrentGroup     string
	RecommendedGroup string
	Tracker          string
	Title            string
	Resolution       string
	Codec            string
	ReleaseURL       string
	ArrURL           string
	InfoHash         string
	// TorrentURL is the headline torrent's URL as SeaDex lists it, which its
	// release identity reads; ReleaseURL is its published link.
	TorrentURL string
	Status     Status
	// Tier is set on a StatusBetter finding only, and stays empty there when
	// unknown group evidence on the listed side leaves it undecided.
	Tier findingTier
	// Scope is the comparison scope the shared decision resolved
	// (align.Decision.Kind, rendered via its String): "season", "movie",
	// "episodes" or "series".
	Scope             string
	RecommendedGroups []string
	// AltGroups is the sorted set of groups the entry lists only as alts:
	// groups of its non-best torrents that no best torrent shares, with a
	// definite AnimeBytes torrent skipped while the toggle is off.
	AltGroups []string
	// Links are the recommended releases' distinct obtainable page URLs,
	// sorted: a release on both Nyaa and AnimeBytes contributes both.
	Links []string
	// CurrentGroups preserves the scoped on-disk group set with its element
	// boundaries as semantic structured data: CurrentGroup is the flattened
	// display join, where ["a,b","c"] and ["a","b,c"] are indistinguishable.
	CurrentGroups []string
	// Episodes are the episodes of Season, 0 or positive, an "episodes"
	// scope judged (align.Decision.Episodes).
	Episodes []int
	// HeadlineRevision is the headline torrent's own revision, set only for a
	// same-group revision gap (StatusNewerRevision, or StatusIncomplete
	// downgraded from it).
	HeadlineRevision release.Revision
	// ReleaseBytes is the size of the download set an upgrade selects, and
	// CurrentBytes the size of the library files that set replaces whole. Each
	// stays zero when it is unknown or the finding is not an upgrade.
	ReleaseBytes int64
	CurrentBytes int64
	AniListID    int
	Season       int
	DualAudio    bool
	// Approx marks a coarse comparison (align.Decision.Approx): an offered
	// bucket held any file, or the whole-series fallback spanned more than one
	// real season or group, so CurrentGroup is an aggregate rather than an exact
	// per-unit attribution. The audit report renders the same fact as "(approx)".
	Approx bool
}

// --- Comparison flow ---

// Comparer produces findings from matches under a fixed filter policy.
type Comparer struct {
	log        *slog.Logger
	tags       tagfilter.Filter
	opts       filter.Options
	animeBytes bool
}

// Config configures a Comparer.
type Config struct {
	// Logger receives the Debug record of each comparison withheld for AniList;
	// nil means slog.Default().
	Logger *slog.Logger
	// TagFilter is the operator's filters.exclude_tags policy, asked about the
	// findings surface. Its zero value - the default - excludes nothing, so a
	// release SeaDex tags Broken produces a finding like any other.
	TagFilter tagfilter.Filter
	Filter    filter.Options
	// AnimeBytes includes AnimeBytes (private tracker) releases in the
	// obtainability check; public trackers are always considered. Off means no
	// AnimeBytes release is announced or shown in an option or alt list, though
	// a copy holding one at its listed revision is still at best and the tier
	// still counts it.
	AnimeBytes bool
}

// New builds a Comparer from cfg.
func New(cfg Config) *Comparer {
	return &Comparer{
		log:        cmp.Or(cfg.Logger, slog.Default()),
		tags:       cfg.TagFilter,
		opts:       cfg.Filter,
		animeBytes: cfg.AnimeBytes,
	}
}

// Compare returns one outcome per in-library match, in match order, and none
// for a match not in the library. The matcher owns the specials policy: an
// excluded copy never reaches here.
func (c *Comparer) Compare(matches []match.Match) []Outcome {
	var outcomes []Outcome
	for i := range matches {
		if m := &matches[i]; m.InLibrary() {
			outcomes = append(outcomes, c.compareOne(m))
		}
	}
	return outcomes
}

// candidate pairs a SeaDex torrent with its classified release so the finding
// can carry the torrent's URL and info hash after filtering on the release, and
// with its fate ([Comparer.bests]).
type candidate struct {
	by       Filter
	torrent  seadex.Torrent
	rel      release.Release
	holdable bool
	kept     bool
}

// compareOne compares one matched, in-library entry.
func (c *Comparer) compareOne(m *match.Match) Outcome {
	entry := &m.Entry
	bests := c.bests(entry, m.Arr == library.ArrRadarr)
	recommended := only(bests, func(b *candidate) bool { return b.kept })
	holdable := only(bests, func(b *candidate) bool { return b.holdable })
	// The daemon only distinguishes best-vs-not, so alt is nil: an on-disk unit
	// told by its groups and lacking a recommended one reads as unlisted (not
	// aligned).
	listing := align.Listing{
		Best: groupSet(recommended), BestRevisions: bestRevisions(recommended),
		// A held best counts whatever its tracker, so the sizes are every holdable
		// best's, here as in held.
		BestSizes: classify.FileSizes(torrentsOf(holdable)), Sizes: listedSizes(entry, holdable),
		Downloads: episodeSpans(recommended),
	}
	holding := listing
	holding.Best, holding.BestRevisions = groupSet(holdable), bestRevisions(holdable)
	d, held := align.Decide(m.Item, m.AlignEntry(), &listing), align.Decide(m.Item, m.AlignEntry(), &holding)
	if held.PartlyBest {
		d, listing, recommended = held, holding, at(recommended, held.From)
	}
	o := Outcome{Arr: m.Arr, AniListID: entry.AniListID, Approx: d.Approx, HiddenBests: c.hiddenBests(entry)}
	// The gate must stay ahead of the outcome switch: an offered kind linearizes
	// to OutcomeUnverifiable, or to OutcomeNoBest on an empty best set, and that
	// arm's emptyResult would publish a theoretical_best row carrying a bucket
	// group the app cannot attribute to this entry.
	if d.Kind == align.ScopeOffered || d.Outcome == align.OutcomeNotPlaced {
		o.NoAction, o.NotJudged = NoneNotJudged, NotJudgedNotPlaced
		o.Options = c.options(m, &d, false)
		if d.Outcome == align.OutcomeNotPlaced && d.Translated.Cause != align.NotPlaced {
			o.Unplaced = ranked(recommended)
		}
		return o
	}
	if d.Withheld == align.WithheldAniList {
		c.log.Debug("comparison withheld: Sonarr's AniList ids exclude this entry",
			"anilist_id", entry.AniListID, "series", logattr.Text(m.Item.Title), "series_anilist_ids", m.Item.AniListIDs)
	}
	switch d.Outcome {
	case align.OutcomeNoFile:
		o.NoAction, o.NotJudged = NoneNotJudged, NotJudgedNoFile
		o.Options = c.options(m, &d, false)
		return o
	case align.OutcomeWithheld:
		o.NoAction, o.NotJudged = NoneNotJudged, NotJudgedWithheld
		o.Options = c.options(m, &d, false)
		return o
	case align.OutcomeNotPlaced, align.OutcomeNoBest, align.OutcomeAligned, align.OutcomeSuperseded, align.OutcomeUnverifiable, align.OutcomeMixed, align.OutcomeDiverged:
	}
	o.Options = c.options(m, &d, true)
	heldAtBest := d.Outcome == align.OutcomeAligned
	if !heldAtBest {
		var judged align.Outcome
		judged, heldAtBest = judgedOutcome(&d, &held)
		switch judged {
		case align.OutcomeAligned:
		case d.Outcome:
			o.Finding = c.finding(m, &d, &listing, recommended)
		default:
			doubt := d
			doubt.Outcome = judged
			o.Finding = c.finding(m, &doubt, &listing, recommended)
		}
	}
	if o.Finding == nil {
		o.NoAction, o.Filter = silentOutcome(m, bests, heldAtBest)
	}
	return o
}

// finding returns the judged copy's finding, or nil when there is nothing to
// report.
func (c *Comparer) finding(m *match.Match, d *align.Decision, listing *align.Listing, recommended []candidate) *Finding {
	entry, recGroups := &m.Entry, groupSet(recommended)
	base := baseFinding(m, d)
	listed, alt := c.listedGroups(entry)
	base.AltGroups = alt
	switch d.Outcome {
	case align.OutcomeNoBest:
		return emptyResult(entry, &base)
	case align.OutcomeSuperseded:
		pool := supersededPool(d, recommended, listing.BestRevisions)
		return sized(m, d, pool, supersededResult(entry, &base, pool))
	case align.OutcomeUnverifiable:
		fillBest(&base, recommended, recGroups)
		return finalize(&base, StatusUnverifiable)
	case align.OutcomeMixed:
		fillBest(&base, recommended, recGroups)
		return finalize(&base, StatusMixedGroup)
	case align.OutcomeDiverged:
		f := betterResult(entry, &base, recommended, recGroups)
		if f.Status == StatusBetter {
			f.Tier = tierOf(m, listing, listed)
		}
		return sized(m, d, recommended, f)
	default:
		// Every Outcome the shared linearization produces is handled above.
		fillBest(&base, recommended, recGroups)
		return finalize(&base, StatusUnverifiable)
	}
}

// bests classifies the entry's SeaDex "best" torrents, each once, for a film's
// copy with film set, and decides the fate of each. holdable says it passes the
// tag and content filters, whatever its tracker or link; kept that it can be had
// too (a public tracker, or AnimeBytes when enabled). by names the first filter
// that hid one that is not kept, "" when it cannot be had with every filter
// lifted.
func (c *Comparer) bests(entry *seadex.Entry, film bool) []candidate {
	var out []candidate
	for i := range entry.Torrents {
		t := &entry.Torrents[i]
		if !t.IsBest {
			continue
		}
		b := candidate{torrent: *t, rel: classify.Torrent(entry, t, film)}
		b.by = c.contentFilter(t, &b.rel)
		b.holdable = b.by == ""
		// The one AnimeBytes visibility gate on this path: Obtainable reads the raw
		// upstream URL (t.URL, never the published link), so an AB-hosted or
		// AB-labelled release is invisible with the toggle off.
		b.kept = b.holdable && classify.Obtainable(&b.rel, t, c.animeBytes)
		// A filter is named only when the release is obtainable with every filter
		// lifted, so an unknown tracker is never blamed on the operator.
		switch {
		case b.kept:
		case !classify.Obtainable(&b.rel, t, true):
			b.by = ""
		case b.holdable:
			b.by = FilterAnimeBytes
		}
		out = append(out, b)
	}
	return out
}

func only(pool []candidate, keep func(*candidate) bool) []candidate {
	var out []candidate
	for i := range pool {
		if keep(&pool[i]) {
			out = append(out, pool[i])
		}
	}
	return out
}

// judgedOutcome returns the outcome the copy's finding is built from once
// every best the filters keep counts as one the copy may hold, whatever its
// tracker: OutcomeAligned for no finding, d's own outcome, or
// OutcomeUnverifiable when doubt from a best the app cannot announce leaves d,
// the decision on the announceable bests, with no confident answer. An older
// revision of a best counts only when no best can be announced, since a best
// the copy does not hold is then still a better release. heldAtBest reports
// that the copy holds one of those bests at its listed revision.
func judgedOutcome(d, held *align.Decision) (outcome align.Outcome, heldAtBest bool) {
	switch held.Outcome {
	case align.OutcomeAligned:
		return align.OutcomeAligned, true
	case align.OutcomeUnverifiable:
		// fillBest needs a recommended best, which d NoBest lacks.
		if d.Outcome == align.OutcomeNoBest {
			return align.OutcomeAligned, false
		}
		return align.OutcomeUnverifiable, false
	case align.OutcomeSuperseded:
		if d.Outcome == align.OutcomeNoBest {
			return align.OutcomeAligned, false
		}
	case align.OutcomeNoFile, align.OutcomeWithheld, align.OutcomeNotPlaced, align.OutcomeNoBest, align.OutcomeMixed, align.OutcomeDiverged:
	}
	return d.Outcome, false
}

// bestRevisions is [classify.NewestRevisions] over cands, so a
// listing's revisions come from the same bests as its groups: the caller's
// candidate set is the listing, and a torrent it did not pass cannot supersede.
func bestRevisions(cands []candidate) map[string]release.Revision {
	rels := make([]release.Release, len(cands))
	for i := range cands {
		rels[i] = cands[i].rel
	}
	return classify.NewestRevisions(rels)
}

func torrentsOf(pool []candidate) []seadex.Torrent {
	torrents := make([]seadex.Torrent, len(pool))
	for i := range pool {
		torrents[i] = pool[i].torrent
	}
	return torrents
}

func episodeSpans(pool []candidate) [][]payload.EpisodeSpan {
	out := make([][]payload.EpisodeSpan, len(pool))
	for i := range pool {
		out[i] = classify.EpisodeSpans(&pool[i].torrent)
	}
	return out
}

func at(pool []candidate, places []int) []candidate {
	out := make([]candidate, len(places))
	for i, place := range places {
		out[i] = pool[place]
	}
	return out
}

// listedSizes is the size of every file of the entry's alts and of holdable. A
// best the filters leave out is neither, so a copy of it is told by its group.
func listedSizes(entry *seadex.Entry, holdable []candidate) map[int64]bool {
	alts := slices.DeleteFunc(slices.Clone(entry.Torrents), func(t seadex.Torrent) bool { return t.IsBest })
	sizes := classify.FileSizes(alts)
	maps.Copy(sizes, classify.FileSizes(torrentsOf(holdable)))
	return sizes
}

// tierOf decides Finding.Tier by judging the unit a second time, with every
// group the entry lists as the alt rung (the recommended ones among them change
// nothing, since the best rung is judged first). It is a separate decision
// because the alt rung can change the first one: an untagged (NOGRP) alt turns a
// proven divergence into an unverifiable comparison, which would change the
// emission.
func tierOf(m *match.Match, best *align.Listing, listed []string) findingTier {
	listing := align.Listing{Best: best.Best, Alt: listed, BestSizes: best.BestSizes, Sizes: best.Sizes, Downloads: best.Downloads}
	switch align.Decide(m.Item, m.AlignEntry(), &listing).Standing {
	case align.StandingAlt:
		return TierAlt
	case align.StandingUnlisted:
		return tierUnlisted
	default:
		return ""
	}
}

// listedGroups returns the distinct normalized groups of every torrent the
// entry lists (listed), which the tier reads, and, sorted, those listed only by
// non-best torrents (alt), which a finding shows. Neither applies a content,
// tag or obtainability filter, since both describe what SeaDex lists; alt
// alone skips a torrent the AnimeBytes toggle hides.
func (c *Comparer) listedGroups(entry *seadex.Entry) (listed, alt []string) {
	best := make(map[string]bool, len(entry.Torrents))
	var shown []string
	for i := range entry.Torrents {
		t := &entry.Torrents[i]
		g := release.NormalizeGroup(t.ReleaseGroup)
		if !slices.Contains(listed, g) {
			listed = append(listed, g)
		}
		if c.hiddenByToggle(t) {
			continue
		}
		isBest, seen := best[g]
		if !seen {
			shown = append(shown, g)
		}
		best[g] = isBest || t.IsBest
	}
	for _, g := range shown {
		if !best[g] {
			alt = append(alt, g)
		}
	}
	slices.Sort(alt)
	return listed, alt
}

// hiddenByToggle reports whether the AnimeBytes toggle leaves t out of what a
// copy's outcome lists: a definite AnimeBytes torrent while the toggle is off.
func (c *Comparer) hiddenByToggle(t *seadex.Torrent) bool {
	return !c.animeBytes && classify.ABEvidence(t) == tracker.ABDefinite
}

// hiddenBests counts the best releases of entry that hiddenByToggle leaves out.
func (c *Comparer) hiddenBests(entry *seadex.Entry) (n int) {
	for i := range entry.Torrents {
		if t := &entry.Torrents[i]; t.IsBest && c.hiddenByToggle(t) {
			n++
		}
	}
	return n
}

// betterResult finalizes a diverged finding: a better release the operator
// can obtain and lacks, downgraded to an incomplete info nudge when the entry
// is incomplete (nothing complete to grab).
func betterResult(entry *seadex.Entry, base *Finding, recommended []candidate, recGroups []string) *Finding {
	status := StatusBetter
	if entry.Incomplete {
		status = StatusIncomplete
	}
	fillBest(base, recommended, recGroups)
	return finalize(base, status)
}

// supersededPool narrows the recommended candidates to the superseded groups,
// so the recommendation names the group the operator already holds, and each
// group to its candidates at the revision listed for it, so it names the newer
// release. listed is bestRevisions(recommended), so the pool is never empty
// and holds only torrents at their group's listed revision.
func supersededPool(d *align.Decision, recommended []candidate, listed map[string]release.Revision) []candidate {
	var pool []candidate
	for i := range recommended {
		group := release.NormalizeGroup(recommended[i].rel.Group)
		if slices.Contains(d.SupersededGroups, group) && recommended[i].rel.Revision == listed[group] {
			pool = append(pool, recommended[i])
		}
	}
	return pool
}

// supersededResult finalizes a same-group revision finding over the
// supersededPool. An incomplete entry downgrades to the incomplete nudge, as
// betterResult does.
func supersededResult(entry *seadex.Entry, base *Finding, pool []candidate) *Finding {
	status := StatusNewerRevision
	if entry.Incomplete {
		status = StatusIncomplete
	}
	base.HeadlineRevision = fillBest(base, pool, groupSet(pool)).rel.Revision
	return finalize(base, status)
}

// emptyResult decides the finding when no recommended release survives the
// content and obtainability filters: a theoretical-best-only or incomplete
// entry is an info nudge, everything else (nothing the operator can get) is
// silent. The precedence lives in classify.Fallback, shared with the audit
// report's rowQualifier so the two flows cannot drift.
func emptyResult(entry *seadex.Entry, base *Finding) *Finding {
	switch classify.Fallback(entry) {
	case classify.FallbackTheoretical:
		return finalize(base, StatusTheoretical)
	case classify.FallbackIncomplete:
		return finalize(base, StatusIncomplete)
	default:
		return nil
	}
}

// baseFinding seeds a finding with the item identity fields, using the groups
// and season the shared decision judged/attributed the unit against
// (align.Decision.Groups: the mapped season's groups, or the whole-series
// union; align.Decision.Season: the shared season label) - so a season-scoped
// finding's CurrentGroup (and the finding identity derived from it) never
// leaks whole-series groups, and the season attribution cannot drift from
// the audit report's.
func baseFinding(m *match.Match, d *align.Decision) Finding {
	return Finding{
		Title:         m.Item.Title,
		Arr:           m.Arr,
		ArrURL:        m.Item.ArrURL,
		CurrentGroup:  strings.Join(d.Groups, ","),
		CurrentGroups: d.Groups,
		AniListID:     m.Entry.AniListID,
		Season:        d.Season,
		Episodes:      d.Episodes,
		Scope:         d.Kind.String(),
		Approx:        d.Approx,
	}
}

// fillBest sets the recommended-release fields from the headline candidate of
// pool (highest resolution, public tracker preferred) plus the full group set
// and every obtainable page URL, and returns that headline.
func fillBest(f *Finding, pool []candidate, recGroups []string) candidate {
	rep := representative(pool)
	fillFromCandidate(f, &rep)
	f.RecommendedGroups = recGroups
	f.Links = sourceURLs(pool)
	return rep
}

// fillFromCandidate copies a candidate's release + torrent fields onto a finding.
func fillFromCandidate(f *Finding, cand *candidate) {
	f.RecommendedGroup = cand.rel.Group
	f.Tracker = cand.rel.Tracker
	f.Resolution = cand.rel.Resolution
	f.Codec = cand.rel.Codec
	f.Kind = string(cand.rel.Kind)
	f.Reason = cand.rel.Reason
	f.InfoHash = cand.torrent.InfoHash
	f.TorrentURL = cand.torrent.URL
	f.ReleaseURL = classify.PublishURL(&cand.torrent)
	f.DualAudio = cand.rel.DualAudio
}

// sourceURLs returns the pool's distinct published page URLs, sorted, so the
// set never depends on SeaDex's torrent order.
func sourceURLs(pool []candidate) []string {
	urls := make([]string, 0, len(pool))
	for i := range pool {
		if u := classify.PublishURL(&pool[i].torrent); u != "" {
			urls = append(urls, u)
		}
	}
	slices.Sort(urls)
	return slices.Compact(urls)
}

// finalize sets a finding's status.
func finalize(f *Finding, status Status) *Finding {
	f.Status = status
	return f
}

// --- Headline candidate selection ---

// representative picks the headline recommended release: highest resolution,
// then a public tracker, then the stable content key (never upstream order).
// It assumes len(pool) > 0.
func representative(pool []candidate) candidate {
	bestIdx := 0
	for i := 1; i < len(pool); i++ {
		if betterCandidate(&pool[i], &pool[bestIdx]) {
			bestIdx = i
		}
	}
	return pool[bestIdx]
}

// ranked is each of pool as a Finding with no status, in headline order.
func ranked(pool []candidate) []Finding {
	order := make([]*candidate, len(pool))
	for i := range pool {
		order[i] = &pool[i]
	}
	slices.SortStableFunc(order, func(a, b *candidate) int {
		switch {
		case betterCandidate(a, b):
			return -1
		case betterCandidate(b, a):
			return 1
		}
		return 0
	})
	out := make([]Finding, len(order))
	for i, c := range order {
		fillFromCandidate(&out[i], c)
	}
	return out
}

// betterCandidate reports whether a should outrank b as the headline
// recommendation (higher resolution, then public-over-private tracker, then
// the candidates' stable content keys, computed only when the ranks tie).
func betterCandidate(a, b *candidate) bool {
	ra, rb := release.ResolutionRank(a.rel.Resolution), release.ResolutionRank(b.rel.Resolution)
	if ra != rb {
		return ra > rb
	}
	aPublic := a.rel.TrackerType == tracker.Public
	bPublic := b.rel.TrackerType == tracker.Public
	if aPublic != bPublic {
		return aPublic
	}
	return candidateStableKey(a) < candidateStableKey(b)
}

// candidateStableKey is the deterministic content identity that breaks
// equal-rank headline ties independently of upstream order: the same
// candidate set always selects the same representative, whatever order
// PocketBase returned the torrents relation in.
func candidateStableKey(c *candidate) string {
	return keyenc.Join(
		release.NormalizeGroup(c.rel.Group),
		strings.ToLower(strings.TrimSpace(c.rel.Tracker)),
		strings.ToLower(strings.TrimSpace(c.rel.Resolution)),
		strings.ToLower(strings.TrimSpace(c.rel.Codec)),
		string(c.rel.Kind),
		c.rel.Reason,
		strings.TrimSpace(c.torrent.InfoHash),
		strings.TrimSpace(classify.PublishURL(&c.torrent)),
		strconv.FormatBool(c.rel.DualAudio),
	)
}

// groupSet returns the sorted distinct normalized groups of the given releases.
func groupSet(cands []candidate) []string {
	seen := make(map[string]struct{}, len(cands))
	var groups []string
	for i := range cands {
		g := release.NormalizeGroup(cands[i].rel.Group)
		if _, dup := seen[g]; dup {
			continue
		}
		seen[g] = struct{}{}
		groups = append(groups, g)
	}
	slices.Sort(groups)
	return groups
}
