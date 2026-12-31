// Package audit judges each library copy against SeaDex: the verdict and
// qualifier per copy the publish stores, plus not_on_seadex for recognised
// anime no SeaDex entry covers.
package audit

import (
	"slices"

	"github.com/cplieger/seadex-scout/internal/align"
	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// Verdict is the SeaDex-alignment classification of a library item's release.
type Verdict string

const (
	// VerdictBest means the on-disk release matches a SeaDex isBest release.
	VerdictBest Verdict = "have_best"
	// verdictAlt means the on-disk release matches a listed non-best (alt) release.
	verdictAlt Verdict = "have_alt"
	// VerdictOlderRevision means the on-disk release is a SeaDex best group, but
	// only at an older revision than SeaDex lists for it (v1 against v2, an
	// original against a REPACK): the same group's newer release is listed.
	VerdictOlderRevision Verdict = "have_older_revision"
	// VerdictUnlisted means the on-disk release matches nothing SeaDex lists.
	VerdictUnlisted Verdict = "have_unlisted"
	// VerdictNoFile means the item (or the mapped season) has no file on disk.
	VerdictNoFile Verdict = "no_file"
	// VerdictUnverified means the item has files on disk but the comparison is
	// unverifiable: the release-group evidence on exactly one side is unknown
	// (an untagged release, NOGRP), or the library walk could not read this
	// item's file data at all, so neither alignment nor a divergence can
	// honestly be claimed.
	VerdictUnverified Verdict = "unverified"
	// VerdictUnattributed means the item has files on disk but the app does not
	// compare this entry: it is an OFFERED unit, a film or special filed in
	// Sonarr's season-0 bucket that the map does not place on episodes the item
	// lists. The bucket's groups are reported for what it holds; the feed still
	// serves the entry.
	VerdictUnattributed Verdict = "unattributed"
	// VerdictNotOnSeaDex means the item is in the library and recognized as anime
	// (present in the mapping) but SeaDex lists no entry for it.
	VerdictNotOnSeaDex Verdict = "not_on_seadex"
	// verdictWithheld means the app does not compare this entry because it does
	// not trust where the entry sits in the item; CopyVerdict.Withheld says why.
	verdictWithheld Verdict = "withheld"
)

// Qualifier annotates a copy's verdict with the daemon's finding vocabulary for
// the same (item, entry). It annotates; it never forks the verdict enum.
type Qualifier string

const (
	// QualifierMixed marks a copy where the daemon would emit mixed_group_manual:
	// the scoped on-disk groups span more than one group and none is a SeaDex best.
	QualifierMixed Qualifier = "mixed"
	// QualifierTheoretical marks a copy whose SeaDex entry names only a theoretical
	// best (no isBest torrents), so nothing concrete is listed to compare against.
	QualifierTheoretical Qualifier = "theoretical"
	// QualifierIncomplete marks a copy whose SeaDex entry is incomplete: it lists no
	// isBest torrents, or a listed best is not aligned with the on-disk group.
	QualifierIncomplete Qualifier = "incomplete"
)

// Config configures an Auditor.
type Config struct {
	// TagFilter is the operator's filters.exclude_tags policy, asked about the
	// report surface. Its zero value excludes nothing.
	TagFilter tagfilter.Filter
	// ExcludeSpecials keeps a special record's TVDB id out of the not_on_seadex
	// catalogue (match.NewCatalogue); the matcher already left its copy out.
	ExcludeSpecials bool
	AnimeBytes      bool
}

// Auditor judges matches into verdicts.
type Auditor struct {
	tags              tagfilter.Filter
	excludeSpecials   bool
	includeAnimeBytes bool
}

// New builds an Auditor from cfg.
func New(cfg Config) *Auditor {
	return &Auditor{
		tags:              cfg.TagFilter,
		excludeSpecials:   cfg.ExcludeSpecials,
		includeAnimeBytes: cfg.AnimeBytes,
	}
}

// CopyVerdict is one copy's verdict: a matched copy's, with Match set, or a
// not_on_seadex item's, with Match nil.
type CopyVerdict struct {
	Match *match.Match
	Item  *library.Item
	// Translated is the copy's translation onto a series Sonarr numbers in
	// another order (align.Decision.Translated), nil in aired order.
	Translated *align.Translation
	// Monitored is what align.Monitored answers for the copy.
	Monitored *bool
	Verdict   Verdict
	Qualifier Qualifier
	Groups    []string
	// Pairs is an episodes scope's placed episodes by season
	// (align.Decision.Pairs).
	Pairs []align.Pair
	// Missing are those of Pairs without a file (align.Decision.MissingPairs).
	Missing []align.Pair
	// Listed is the newest revision SeaDex lists of the best groups held at an
	// older one (align.Decision.ListedRevision).
	Listed release.Revision
	// Held is the files of the unit the verdict judged (align.Held).
	Held     align.Held
	Withheld align.WithholdReason
	Scope    align.ScopeKind
	Season   int
	// BySize marks a verdict the exact file sizes gave, not the groups' names.
	BySize bool
}

// Verdicts is the verdict per copy: one per in-library match, then one per
// uncovered item, in that order. Each element points into matches or
// snap.Items. snap and idx may be nil, which yields no uncovered items.
func (a *Auditor) Verdicts(matches []match.Match, snap *library.Snapshot, idx *mapping.Index) []CopyVerdict {
	out := make([]CopyVerdict, 0, len(matches))
	covered := make(map[string]struct{})
	for i := range matches {
		m := &matches[i]
		if !m.InLibrary() {
			continue
		}
		claimCoverage(m, covered)
		out = append(out, a.assess(m))
	}
	for _, it := range uncoveredItems(snap, idx, covered, a.excludeSpecials) {
		held, groups := align.ItemHeld(it)
		out = append(out, CopyVerdict{
			Item: it, Verdict: VerdictNotOnSeaDex, Scope: align.ItemKind(it), Groups: groups, Held: held,
			Monitored: align.Monitored(it, &align.Entry{}, &align.Decision{Kind: align.ItemKind(it)}),
		})
	}
	return out
}

// claimCoverage adds the items m's comparison covers to covered.
func claimCoverage(m *match.Match, covered map[string]struct{}) {
	// Coverage is a property of the COMPARISON, not of the link.
	if align.ClaimsCoverage(m.Item, &m.Record) {
		covered[m.Item.Key()] = struct{}{}
	}
	if u := m.Uncompared; u != nil && align.ClaimsCoverage(u, &m.Record) {
		covered[u.Key()] = struct{}{}
	}
}

// uncoveredItems are the library items that are recognized anime (present
// in the mapping) but no SeaDex match covers.
func uncoveredItems(snap *library.Snapshot, idx *mapping.Index, covered map[string]struct{}, excludeSpecials bool) []*library.Item {
	if snap == nil {
		return nil
	}
	cat := match.NewCatalogue(idx, excludeSpecials)
	var out []*library.Item
	for i := range snap.Items {
		it := &snap.Items[i]
		if _, ok := covered[it.Key()]; ok {
			continue
		}
		if cat.Has(it) {
			out = append(out, it)
		}
	}
	return out
}

// assess judges one match: resolve the shared comparison decision
// (align.Decide) over the entry's listed groups, and render it as verdict and
// qualifier.
func (a *Auditor) assess(m *match.Match) CopyVerdict {
	best, alt, bests, alts := a.listedSets(&m.Entry)
	// Every best counts, also one that cannot be had: the copy's action says what
	// keeps it out.
	downloads := make([][]payload.EpisodeSpan, len(bests))
	for i := range bests {
		downloads[i] = classify.EpisodeSpans(&bests[i])
	}
	var rels []release.Release
	for i := range m.Entry.Torrents {
		if t := &m.Entry.Torrents[i]; t.IsBest {
			rels = append(rels, classify.Files(t, m.Arr == library.ArrRadarr))
		}
	}
	listing := align.Listing{
		Best: best, Alt: alt, BestRevisions: classify.NewestRevisions(rels),
		BestSizes: classify.FileSizes(bests), Sizes: classify.FileSizes(slices.Concat(bests, alts)),
		Downloads: downloads,
	}
	d := align.Decide(m.Item, m.AlignEntry(), &listing)
	// align.Decision.Groups is caller-owned, so the verdict takes it without cloning.
	return CopyVerdict{
		Match: m, Item: m.Item, Translated: d.Translated,
		Verdict:   verdictFor(&d, !m.Item.Comparable()),
		Qualifier: rowQualifier(&m.Entry, &d, a.announceableBest(&m.Entry)),
		Groups:    d.Groups, Pairs: d.Pairs, Missing: d.MissingPairs, Listed: d.ListedRevision,
		Held: d.Held, Withheld: d.Withheld, Scope: d.Kind, Season: d.Season, BySize: d.BySize,
		Monitored: align.Monitored(m.Item, m.AlignEntry(), &d),
	}
}

// verdictFor renders the shared decision core's group-ladder standing in the
// audit's verdict vocabulary. A withheld or not-placed outcome carries no
// standing and goes first; a copy not placed is unattributed. Every standing
// maps 1:1 except unverified, split by origin: an OFFERED unit whose file data
// was read is unattributed (the app does not compare it), while a NOGRP side or
// a placeholder whose files could not be read (groupsUnknown, which also tells
// an unreadable film from an offered one, whose decisions are identical) stays
// unverified.
func verdictFor(d *align.Decision, groupsUnknown bool) Verdict {
	switch d.Outcome {
	case align.OutcomeWithheld:
		return verdictWithheld
	case align.OutcomeNotPlaced:
		return VerdictUnattributed
	case align.OutcomeNoFile, align.OutcomeNoBest, align.OutcomeAligned, align.OutcomeSuperseded, align.OutcomeUnverifiable, align.OutcomeMixed, align.OutcomeDiverged:
	}
	switch d.Standing {
	case align.StandingNoFile:
		return VerdictNoFile
	case align.StandingUnverified:
		if d.Kind == align.ScopeOffered && !groupsUnknown {
			return VerdictUnattributed
		}
		return VerdictUnverified
	case align.StandingBest:
		return VerdictBest
	case align.StandingBestSuperseded:
		return VerdictOlderRevision
	case align.StandingAlt:
		return verdictAlt
	case align.StandingUnlisted:
		return VerdictUnlisted
	default:
		return VerdictUnlisted
	}
}

// rowQualifier derives the daemon-vocabulary qualifier for a copy from the shared
// decision. With no best listed at all (d.NoBest, read independently of the
// outcome), or none announceable on a copy that neither holds nor may hold one,
// the classify.Fallback precedence picks theoretical or incomplete, as the
// daemon's emptyResult does. An aligned, withheld or not-placed copy is never
// qualified, nor is an unverifiable copy of an entry that lists a best (the
// daemon's finding, if any, is unverifiable), nor a held older revision when
// no best can be announced (the daemon gives it no finding).
func rowQualifier(entry *seadex.Entry, d *align.Decision, announceable bool) Qualifier {
	if d.Outcome == align.OutcomeWithheld || d.Outcome == align.OutcomeNotPlaced {
		return ""
	}
	if d.NoBest || (!announceable && !holdsOrMayHold(d)) {
		switch classify.Fallback(entry) {
		case classify.FallbackTheoretical:
			return QualifierTheoretical
		case classify.FallbackIncomplete:
			return QualifierIncomplete
		}
		return ""
	}
	switch {
	case d.Outcome == align.OutcomeMixed:
		return QualifierMixed
	case (d.Outcome == align.OutcomeDiverged || d.Outcome == align.OutcomeSuperseded) && entry.Incomplete && announceable:
		return QualifierIncomplete
	default:
		return ""
	}
}

// holdsOrMayHold reports whether d places a best on the unit or cannot rule one
// out: aligned, partly so, a held best's older revision, or unverifiable.
func holdsOrMayHold(d *align.Decision) bool {
	if d.PartlyBest {
		return true
	}
	switch d.Outcome {
	case align.OutcomeAligned, align.OutcomeSuperseded, align.OutcomeUnverifiable:
		return true
	default:
		return false
	}
}

// listedSets returns the distinct normalized groups of the entry's best and alt
// torrents, the verdict's two rungs, and those torrents, whatever their tracker,
// link or the AnimeBytes toggle: trackers decide what is announced, never what
// a copy holds. Only a best the report tag policy excludes leaves the best rung.
func (a *Auditor) listedSets(entry *seadex.Entry) (best, alt []string, bests, alts []seadex.Torrent) {
	bestSeen, altSeen := map[string]struct{}{}, map[string]struct{}{}
	for i := range entry.Torrents {
		t := &entry.Torrents[i]
		g := release.NormalizeGroup(t.ReleaseGroup)
		switch {
		case !t.IsBest:
			addUnique(altSeen, &alt, g)
			alts = append(alts, *t)
		case !a.tags.Excludes(t.Tags, tagfilter.SurfaceReport):
			addUnique(bestSeen, &best, g)
			bests = append(bests, *t)
		}
	}
	return best, alt, bests, alts
}

// announceableBest reports whether any listed best can be announced: kept by
// the report tag policy and obtainable under the AnimeBytes toggle.
func (a *Auditor) announceableBest(entry *seadex.Entry) bool {
	for i := range entry.Torrents {
		t := &entry.Torrents[i]
		if !t.IsBest || a.tags.Excludes(t.Tags, tagfilter.SurfaceReport) {
			continue
		}
		if rel := classify.Labels(t); classify.Obtainable(&rel, t, a.includeAnimeBytes) {
			return true
		}
	}
	return false
}

// addUnique appends g to out if not already seen.
func addUnique(seen map[string]struct{}, out *[]string, g string) {
	if _, ok := seen[g]; ok {
		return
	}
	seen[g] = struct{}{}
	*out = append(*out, g)
}
