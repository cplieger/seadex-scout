// Package compare turns matched SeaDex entries into findings. For each entry in
// the library it classifies the SeaDex "best" releases, keeps those that pass
// the content filters (remux/dual-audio) AND are obtainable (on a public
// tracker, or on AnimeBytes when the operator enables it), and compares the
// surviving recommended release groups against the groups present on the
// library item.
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

// ReleaseLink is one obtainable source for a recommended release: the tracker,
// a human-followable URL, and the AnimeBytes evidence the RAW upstream record
// carried. A recommended group present on both a public tracker and AnimeBytes
// yields two links, so a finding can surface both.
type ReleaseLink struct {
	Tracker string
	URL     string
	// AB is the AnimeBytes grade classify.ABEvidence read from the RAW
	// upstream (tracker, URL) pair this link was published from.
	AB tracker.ABEvidence
	// Headline reports whether this link belongs to the HEADLINE candidate's
	// group - the group Finding.RecommendedGroup names.
	Headline bool
}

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

// Finding is one comparison result for a library item. It carries the
// semantic fields the notification layer emits; finding-set identity is the notify
// package's own policy, derived from these fields at the notification boundary.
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
	Status           Status
	// Tier is set on a StatusBetter finding only, and stays empty there when
	// unknown group evidence on the listed side leaves it undecided.
	Tier findingTier
	// MatchedBy names what told the held release: "size", the exact sizes of its
	// files, or "group", the groups' names (align.Decision.BySize).
	MatchedBy string
	// Scope is the comparison scope the shared decision resolved
	// (align.Decision.Kind, rendered via its String): "season", "movie",
	// "episodes" or "series".
	Scope             string
	RecommendedGroups []string
	// AltGroups is the sorted set of groups the entry lists only as alts:
	// groups of its non-best torrents that no best torrent shares, with a
	// definite AnimeBytes torrent skipped while the toggle is off.
	AltGroups []string
	Links     []ReleaseLink
	// CurrentGroups preserves the scoped on-disk group set with its element
	// boundaries as semantic structured data: CurrentGroup is the flattened
	// display join, where ["a,b","c"] and ["a","b,c"] are indistinguishable.
	CurrentGroups []string
	// Episodes are the episodes of Season, 0 or positive, an "episodes"
	// scope judged (align.Decision.Episodes).
	Episodes []int
	// CurrentRevision and RecommendedRevision are set only for a same-group
	// revision gap (StatusNewerRevision, or StatusIncomplete downgraded from
	// it): the newest revision held of the superseded groups and the newest
	// revision SeaDex lists for them (align.Decision).
	CurrentRevision     release.Revision
	RecommendedRevision release.Revision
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
	// obtainability check; public trackers are always considered. Off means
	// AnimeBytes releases are invisible.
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

// Compare produces a finding for every in-library match that has something to
// report, skipping matches not in the library and items already aligned. The
// matcher owns the specials policy: an excluded copy never reaches here.
func (c *Comparer) Compare(matches []match.Match) []Finding {
	var findings []Finding
	for i := range matches {
		m := &matches[i]
		if !m.InLibrary() {
			continue
		}
		if f := c.compareOne(m); f != nil {
			findings = append(findings, *f)
		}
	}
	return findings
}

// candidate pairs a SeaDex torrent with its classified release so the finding
// can carry the torrent's URL and info hash after filtering on the release.
type candidate struct {
	torrent seadex.Torrent
	rel     release.Release
}

// compareOne compares one matched, in-library entry and returns a finding, or
// nil when there is nothing to report.
func (c *Comparer) compareOne(m *match.Match) *Finding {
	entry := &m.Entry
	recommended, holdable := c.recommended(entry), c.holdable(entry)
	// The daemon only distinguishes best-vs-not, so alt is nil: an on-disk unit
	// told by its groups and lacking a recommended one reads as unlisted (not
	// aligned).
	listing := align.Listing{
		Best: groupSet(recommended), BestRevisions: classify.BestRevisions(entry),
		// A held best counts whatever its tracker, so the sizes are every holdable
		// best's, here as in held.
		BestSizes: classify.FileSizes(torrentsOf(holdable)), Sizes: listedSizes(entry, holdable),
		BestEpisodes: classify.EpisodeSpans(torrentsOf(recommended)),
	}
	holding := listing
	holding.Best = groupSet(holdable)
	d, held := align.Decide(m.Item, m.AlignEntry(), &listing), align.Decide(m.Item, m.AlignEntry(), &holding)
	if held.PartlyBest {
		d, listing, recommended = held, holding, withEpisodes(m.Item, &held, recommended)
	}
	recGroups := groupSet(recommended)
	// The gate must stay ahead of the outcome switch: an offered kind linearizes
	// to OutcomeUnverifiable, or to OutcomeNoBest on an empty best set, and that
	// arm's emptyResult would publish a theoretical_best row carrying a bucket
	// group the app cannot attribute to this entry.
	if d.Kind == align.ScopeOffered {
		return nil
	}
	if d.Withheld == align.WithheldAniList {
		c.log.Debug("comparison withheld: Sonarr's AniList ids exclude this entry",
			"anilist_id", entry.AniListID, "series", logattr.Cap(m.Item.Title), "series_anilist_ids", m.Item.AniListIDs)
	}
	if d.Outcome == align.OutcomeNoFile || d.Outcome == align.OutcomeWithheld || d.Outcome == align.OutcomeAligned {
		return nil
	}
	if f, decided := c.judgeHeld(m, &d, &held, recommended); decided {
		return f
	}
	base := baseFinding(m, &d)
	listed, alt := c.listedGroups(entry)
	base.AltGroups = alt
	switch d.Outcome {
	case align.OutcomeNoBest:
		return emptyResult(entry, &base)
	case align.OutcomeSuperseded:
		pool, exact := supersededPool(&d, recommended, listing.BestRevisions)
		f := supersededResult(entry, &base, &d, pool)
		if !exact {
			return f
		}
		return sized(m, &d, pool, f)
	case align.OutcomeUnverifiable:
		fillBest(&base, recommended, recGroups)
		return finalize(&base, StatusUnverifiable)
	case align.OutcomeMixed:
		fillBest(&base, recommended, recGroups)
		return finalize(&base, StatusMixedGroup)
	case align.OutcomeDiverged:
		f := betterResult(entry, &base, recommended, recGroups)
		if f.Status == StatusBetter {
			f.Tier = tierOf(m, &listing, listed)
		}
		return sized(m, &d, recommended, f)
	default:
		// Every Outcome the shared linearization produces is handled above.
		fillBest(&base, recommended, recGroups)
		return finalize(&base, StatusUnverifiable)
	}
}

func torrentsOf(pool []candidate) []seadex.Torrent {
	torrents := make([]seadex.Torrent, len(pool))
	for i := range pool {
		torrents[i] = pool[i].torrent
	}
	return torrents
}

// withEpisodes is the candidates of pool that surely have one of d's episodes: of a
// season partly at best, another best release may be the one already held.
func withEpisodes(item *library.Item, d *align.Decision, pool []candidate) []candidate {
	var out []candidate
	for i := range pool {
		of := align.Listing{BestEpisodes: classify.EpisodeSpans(torrentsOf(pool[i : i+1]))}
		if slices.ContainsFunc(d.Episodes, func(ep int) bool { return of.HasEpisode(item, d.Season, ep) }) {
			out = append(out, pool[i])
		}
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

// recommended classifies the entry's SeaDex "best" torrents and returns those
// the operator could act on: not excluded by the operator's tag policy
// (filters.exclude_tags, which by default excludes nothing), passing the
// content filters (remux policy, dual-audio) AND obtainable (a public
// tracker, or AnimeBytes when enabled).
func (c *Comparer) recommended(entry *seadex.Entry) []candidate {
	var out []candidate
	for i := range entry.Torrents {
		t := &entry.Torrents[i]
		if !t.IsBest {
			continue
		}
		// The operator's configured tag exclusions for THIS surface, asked
		// per occurrence: only the torrent whose own tags are excluded drops
		// out, unlike the feed's identity-wide closure in
		// internal/indexer's splitCurationWarned.
		if c.tags.Excludes(t.Tags, tagfilter.SurfaceFindings) {
			continue
		}
		rel := classify.Torrent(entry, t)
		if !filter.KeepNonTracker(&rel, c.opts) {
			continue
		}
		// The ONE AnimeBytes visibility gate on this path: Obtainable applies
		// filter.Obtainable to the RAW upstream URL (t.URL, never the published
		// link) in both its public and its private arm, so an AB-hosted or
		// AB-labelled release is invisible with the toggle off.
		if !classify.Obtainable(&rel, t, c.animeBytes) {
			continue
		}
		out = append(out, candidate{rel: rel, torrent: *t})
	}
	return out
}

// judgeHeld reads held, the copy judged against every best the tag and content
// filters keep, because a held best counts whatever its tracker: the AnimeBytes
// switch and a missing link decide only what is announced. decided is false when
// the announceable decision d stands.
func (c *Comparer) judgeHeld(m *match.Match, d, held *align.Decision, recommended []candidate) (f *Finding, decided bool) {
	switch {
	case held.Outcome == align.OutcomeAligned:
		return nil, true
	case held.Outcome == align.OutcomeUnverifiable && d.Outcome != align.OutcomeUnverifiable:
		if len(recommended) == 0 {
			return nil, true
		}
		base := baseFinding(m, d)
		base.MatchedBy = held.MatchedBy()
		_, base.AltGroups = c.listedGroups(&m.Entry)
		fillBest(&base, recommended, groupSet(recommended))
		return finalize(&base, StatusUnverifiable), true
	case held.Outcome == align.OutcomeSuperseded && len(recommended) == 0:
		return nil, true
	}
	return nil, false
}

// holdable is every SeaDex best the tag and content filters keep, whatever
// its tracker or link: the set a copy may already hold.
func (c *Comparer) holdable(entry *seadex.Entry) []candidate {
	var out []candidate
	for i := range entry.Torrents {
		t := &entry.Torrents[i]
		if !t.IsBest || c.tags.Excludes(t.Tags, tagfilter.SurfaceFindings) {
			continue
		}
		rel := classify.Torrent(entry, t)
		if !filter.KeepNonTracker(&rel, c.opts) {
			continue
		}
		out = append(out, candidate{rel: rel, torrent: *t})
	}
	return out
}

// tierOf decides Finding.Tier by judging the unit a second time, with every
// group the entry lists as the alt rung (the recommended ones among them change
// nothing, since the best rung is judged first). It is a separate decision
// because the alt rung can change the first one: an untagged (NOGRP) alt turns a
// proven divergence into an unverifiable comparison, which would change the
// emission.
func tierOf(m *match.Match, best *align.Listing, listed []string) findingTier {
	listing := align.Listing{Best: best.Best, Alt: listed, BestSizes: best.BestSizes, Sizes: best.Sizes, BestEpisodes: best.BestEpisodes}
	switch align.Decide(m.Item, m.AlignEntry(), &listing).Standing {
	case align.StandingAlt:
		return TierAlt
	case align.StandingUnlisted:
		return tierUnlisted
	default:
		return ""
	}
}

// listedGroups returns the distinct normalized groups of the entry's torrents
// (listed) and, sorted, those listed only by non-best torrents (alt). It
// applies no content, tag or obtainability filter, since it describes what
// SeaDex lists rather than what to get. listed counts every tracker, so the
// tier sees a held AnimeBytes release; alt leaves a group out while the
// toggle is off and only a definite AnimeBytes torrent lists it, as the
// report does.
func (c *Comparer) listedGroups(entry *seadex.Entry) (listed, alt []string) {
	best := make(map[string]bool, len(entry.Torrents))
	shown := make(map[string]bool, len(entry.Torrents))
	for i := range entry.Torrents {
		t := &entry.Torrents[i]
		g := release.NormalizeGroup(classify.Listing(t).Group)
		isBest, seen := best[g]
		if !seen {
			listed = append(listed, g)
		}
		best[g] = isBest || t.IsBest
		shown[g] = shown[g] || c.animeBytes || classify.ABEvidence(t) != tracker.ABDefinite
	}
	for _, g := range listed {
		if !best[g] && shown[g] {
			alt = append(alt, g)
		}
	}
	slices.Sort(alt)
	return listed, alt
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
// release. listed reads every best torrent, obtainable or not: a group with no
// recommended candidate at its listed revision keeps them all and exact is
// false, as the pool then does not stand for the newer download. The pool is
// never empty: SupersededGroups is a subset of groupSet(recommended).
func supersededPool(d *align.Decision, recommended []candidate, listed map[string]release.Revision) (pool []candidate, exact bool) {
	atListed := make(map[string]bool, len(d.SupersededGroups))
	for i := range recommended {
		group := release.NormalizeGroup(recommended[i].rel.Group)
		if recommended[i].rel.Revision == listed[group] {
			atListed[group] = true
		}
	}
	exact = true
	for _, group := range d.SupersededGroups {
		exact = exact && atListed[group]
	}
	for i := range recommended {
		group := release.NormalizeGroup(recommended[i].rel.Group)
		if !slices.Contains(d.SupersededGroups, group) || (atListed[group] && recommended[i].rel.Revision != listed[group]) {
			continue
		}
		pool = append(pool, recommended[i])
	}
	return pool, exact
}

// supersededResult finalizes a same-group revision finding over the
// supersededPool. An incomplete entry downgrades to the incomplete nudge, as
// betterResult does.
func supersededResult(entry *seadex.Entry, base *Finding, d *align.Decision, pool []candidate) *Finding {
	status := StatusNewerRevision
	if entry.Incomplete {
		status = StatusIncomplete
	}
	fillBest(base, pool, groupSet(pool))
	base.CurrentRevision = d.HeldRevision
	base.RecommendedRevision = d.ListedRevision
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
// finding's CurrentGroup (and the dedupe key notify derives from it) never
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
		MatchedBy:     d.MatchedBy(),
		Approx:        d.Approx,
	}
}

// fillBest sets the recommended-release fields from the headline candidate of
// pool (highest resolution, public tracker preferred) plus the full group set
// and every obtainable link, so a release on both Nyaa and AnimeBytes surfaces
// both.
func fillBest(f *Finding, pool []candidate, recGroups []string) {
	rep := representative(pool)
	fillFromCandidate(f, &rep)
	f.RecommendedGroups = recGroups
	f.Links = obtainableLinks(pool, release.NormalizeGroup(rep.rel.Group))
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
	f.ReleaseURL = classify.PublishURL(&cand.torrent)
	f.DualAudio = cand.rel.DualAudio
}

// obtainableLinks returns the distinct (tracker, URL) links across the pool,
// deduped, ordered headlineGroup-first and then by (URL, tracker). This is
// what lets a finding surface both a Nyaa and an AnimeBytes link for the same
// recommended release.
func obtainableLinks(pool []candidate, headlineGroup string) []ReleaseLink {
	sources := sourcedLinks(pool, headlineGroup)
	slices.SortFunc(sources, compareSourcedLinks)
	links := make([]ReleaseLink, 0, len(sources))
	for i := range sources {
		link := sources[i].link
		// Carry the rank to the consumer as data, not just as slice order:
		// notify.trackerURLs selects per tracker class, so order alone loses
		// the affinity (see ReleaseLink.Headline).
		link.Headline = sources[i].rank == 0
		links = append(links, link)
	}
	return links
}

// sourcedLink is one obtainable link plus its headline rank (0 = a source of
// the headline candidate's group, 1 = any other source), the key
// obtainableLinks' total order sorts on.
type sourcedLink struct {
	link ReleaseLink
	rank int
}

// sourcedLinks collects the pool's distinct URL-carrying links in first-seen
// order, each ranked headline-first.
func sourcedLinks(pool []candidate, headlineGroup string) []sourcedLink {
	// Keyed on the link IDENTITY (tracker + URL) only: ReleaseLink.Headline
	// is producer affinity, not identity, so it must never take part in the
	// dedupe - obtainableLinks assigns it after this collection runs. The AB
	// grade is evidence about the record, not identity either, and is merged
	// (strongest wins) rather than keyed on.
	type linkKey struct{ tracker, url string }
	seen := make(map[linkKey]int, len(pool))
	sources := make([]sourcedLink, 0, len(pool))
	for i := range pool {
		u := classify.PublishURL(&pool[i].torrent)
		if u == "" {
			continue
		}
		link := ReleaseLink{
			Tracker: pool[i].rel.Tracker,
			URL:     u,
			// Graded from the RAW record, never from u: see ReleaseLink.AB.
			AB: classify.ABEvidence(&pool[i].torrent),
		}
		rank := 1
		if release.NormalizeGroup(pool[i].rel.Group) == headlineGroup {
			rank = 0
		}
		key := linkKey{tracker: link.Tracker, url: link.URL}
		if idx, dup := seen[key]; dup {
			sources[idx].rank = min(sources[idx].rank, rank)
			// Two records can publish the same (tracker, URL) from different
			// raw values, so the surviving link keeps the STRONGEST AnimeBytes
			// evidence any of them carried - the same fail-closed direction
			// the AB gates take, rather than letting record order decide
			// whether the link is announced as AnimeBytes.
			sources[idx].link.AB = max(sources[idx].link.AB, link.AB)
			continue
		}
		seen[key] = len(sources)
		sources = append(sources, sourcedLink{link: link, rank: rank})
	}
	return sources
}

// compareSourcedLinks orders collected links headline-group-first, then by URL,
// then by tracker - the deterministic total order obtainableLinks documents.
func compareSourcedLinks(a, b sourcedLink) int {
	if a.rank != b.rank {
		if a.rank < b.rank {
			return -1
		}
		return 1
	}
	if c := strings.Compare(a.link.URL, b.link.URL); c != 0 {
		return c
	}
	return strings.Compare(a.link.Tracker, b.link.Tracker)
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
