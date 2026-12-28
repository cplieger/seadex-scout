package compare

import (
	"maps"
	"slices"

	"github.com/cplieger/seadex-scout/internal/align"
	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/filter"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// NoAction is why a compared copy carries no finding.
type NoAction string

const (
	// NoneAtBest means the copy holds a best at its listed revision, whatever
	// filter or tracker keeps that best out; or the entry lists no best.
	NoneAtBest NoAction = "none_at_best"
	// NoneFiltered means one of the operator's filters, named in
	// [Outcome.Filter], hides a better release: a best the copy does not hold,
	// or a newer revision of a group it holds.
	NoneFiltered NoAction = "none_filtered"
	// NoneUnobtainable means the better release, another group's best or a newer
	// revision of a group the copy holds, is only on a tracker the app cannot
	// announce.
	NoneUnobtainable NoAction = "none_unobtainable"
	// NoneNotJudged means the comparison stopped before a verdict, for the reason
	// in [Outcome.NotJudged].
	NoneNotJudged NoAction = "none_not_judged"
)

// Filter names the operator filter that hid a better release.
type Filter string

// The filters, in the order the comparer applies them.
const (
	FilterTag        Filter = "tag"
	FilterRemux      Filter = "remux"
	FilterDualAudio  Filter = "dual_audio"
	FilterAnimeBytes Filter = "animebytes"
)

// NotJudged is why a copy's comparison stopped before a verdict.
type NotJudged string

const (
	// NotJudgedNoFile means the copy holds no file in the judged scope.
	NotJudgedNoFile NotJudged = "no_file"
	// NotJudgedWithheld means Sonarr's AniList ids exclude the entry.
	NotJudgedWithheld NotJudged = "withheld"
	// NotJudgedNotPlaced means the copy's files cannot be placed on the entry's
	// episodes (an offered season bucket).
	NotJudgedNotPlaced NotJudged = "not_placed"
)

// Option is one best or alt torrent SeaDex lists for the entry, with its size
// and the size of the copy's files it would replace whole. Each size is 0 when
// unknown.
type Option struct {
	Group        string
	Tracker      string
	URL          string
	Bytes        int64
	CurrentBytes int64
	Best         bool
}

// Outcome is the comparison of one in-library copy: exactly one of Finding and
// NoAction is set.
type Outcome struct {
	Finding   *Finding
	NoAction  NoAction
	Filter    Filter
	NotJudged NotJudged
	Arr       string
	// Options are every best and alt the entry lists, in SeaDex's order, with a
	// definite AnimeBytes torrent left out while AnimeBytes is off.
	Options   []Option
	AniListID int
	Approx    bool
}

// Code is the copy's action code: the finding's status, or the no-action code.
func (o *Outcome) Code() string {
	if o.Finding != nil {
		return string(o.Finding.Status)
	}
	return string(o.NoAction)
}

// Findings returns the findings of outcomes, in order, nil when none has one.
func Findings(outcomes []Outcome) []Finding {
	var out []Finding
	for i := range outcomes {
		if f := outcomes[i].Finding; f != nil {
			out = append(out, *f)
		}
	}
	return out
}

// silentOutcome names why compareOne found nothing to report on a judged
// copy. heldAtBest reports that the copy holds a best the filters keep at its
// listed revision.
func (c *Comparer) silentOutcome(m *match.Match, heldAtBest bool) (NoAction, Filter) {
	revisions := classify.BestRevisions(m.Entry.Torrents)
	if len(revisions) == 0 {
		return NoneAtBest, ""
	}
	// Judged against every best, whatever keeps one out of recommended, so a copy
	// on a best gets none_at_best rather than a code saying a better release exists.
	bests := slices.DeleteFunc(slices.Clone(m.Entry.Torrents), func(t seadex.Torrent) bool { return !t.IsBest })
	downloads := make([][]payload.EpisodeSpan, len(m.Entry.Torrents))
	for i := range m.Entry.Torrents {
		if t := &m.Entry.Torrents[i]; t.IsBest {
			downloads[i] = classify.EpisodeSpans(t)
		}
	}
	every := align.Listing{
		Downloads: downloads,
		Best:      slices.Sorted(maps.Keys(revisions)), BestRevisions: revisions,
		BestSizes: classify.FileSizes(bests), Sizes: classify.FileSizes(m.Entry.Torrents),
	}
	ed := align.Decide(m.Item, m.AlignEntry(), &every)
	if ed.Outcome == align.OutcomeAligned {
		return NoneAtBest, ""
	}
	if by := c.hidingFilter(&m.Entry, &ed, heldAtBest); by != "" {
		return NoneFiltered, by
	}
	if slices.ContainsFunc(ed.From, func(i int) bool { _, _, kept := c.bestFate(&m.Entry, &m.Entry.Torrents[i]); return kept }) {
		// One that can be had has some of the episodes at least, and the copy is at
		// best among those the filters keep.
		return NoneAtBest, ""
	}
	return NoneUnobtainable, ""
}

// hidingFilter returns the first filter, in torrent order, that hid a best
// better than the copy ed decides, or "" when no filter hid one: a torrent of
// one of ed's superseded groups only above that group's own held revision,
// and another group's best only when heldAtBest is false. Of a copy partly at
// best, the bests with its other episodes are better.
func (c *Comparer) hidingFilter(entry *seadex.Entry, ed *align.Decision, heldAtBest bool) Filter {
	better := func(i int, t *seadex.Torrent) bool {
		if ed.PartlyBest {
			return slices.Contains(ed.From, i)
		}
		if held, superseded := ed.SupersededHeld[release.NormalizeGroup(t.ReleaseGroup)]; superseded {
			return release.RevisionBehind(held, classify.PayloadRevision(t.Files))
		}
		if heldAtBest {
			// The copy holds a best the filters keep, so only a filter hiding a
			// superseded group's newer revision explains the silence; another
			// best's filter does not.
			return false
		}
		return true
	}
	for i := range entry.Torrents {
		t := &entry.Torrents[i]
		if !t.IsBest || !better(i, t) {
			continue
		}
		if _, by, _ := c.bestFate(entry, t); by != "" {
			return by
		}
	}
	return ""
}

// bestFate decides one best torrent t: kept means [Comparer.recommended] keeps
// it, and otherwise by names the first filter that hid it, or is "" when the
// release cannot be obtained with every filter lifted.
func (c *Comparer) bestFate(entry *seadex.Entry, t *seadex.Torrent) (rel release.Release, by Filter, kept bool) {
	rel = classify.Torrent(entry, t)
	by = c.contentFilter(t, &rel)
	// The one AnimeBytes visibility gate on this path: Obtainable reads the raw
	// upstream URL (t.URL, never the published link), so an AB-hosted or
	// AB-labelled release is invisible with the toggle off.
	if by == "" && !classify.Obtainable(&rel, t, c.animeBytes) {
		by = FilterAnimeBytes
	}
	if by == "" {
		return rel, "", true
	}
	// A filter is named only when the release is obtainable with every filter
	// lifted, so an unknown tracker is never blamed on the operator.
	if !classify.Obtainable(&rel, t, true) {
		by = ""
	}
	return rel, by, false
}

// contentFilter returns the first tag or content filter that hides t, or ""
// when none does.
func (c *Comparer) contentFilter(t *seadex.Torrent, rel *release.Release) Filter {
	// The operator's tag exclusions for this surface, asked per occurrence: only
	// the torrent whose own tags are excluded drops out, unlike the feed's
	// identity-wide closure in internal/indexer's splitCurationWarned.
	switch {
	case c.tags.Excludes(t.Tags, tagfilter.SurfaceFindings):
		return FilterTag
	case !filter.KeepNonTracker(rel, filter.Options{ExcludeRemux: c.opts.ExcludeRemux}):
		return FilterRemux
	case !filter.KeepNonTracker(rel, c.opts):
		return FilterDualAudio
	default:
		return ""
	}
}

// options lists every torrent the entry lists as an [Option]. judged false
// leaves CurrentBytes unset, since a copy not compared has no files the entry
// is known to replace.
func (c *Comparer) options(m *match.Match, d *align.Decision, judged bool) []Option {
	entry := &m.Entry
	var out []Option
	for i := range entry.Torrents {
		t := &entry.Torrents[i]
		if c.hiddenByToggle(t) {
			continue
		}
		cand := candidate{rel: classify.Labels(t), torrent: *t}
		o := Option{Group: cand.rel.Group, Tracker: cand.rel.Tracker, URL: classify.PublishURL(t), Best: t.IsBest}
		set, ok := downloadSet([]candidate{cand})
		if !ok {
			out = append(out, o)
			continue
		}
		if total, ok := downloadBytes(set); ok {
			o.Bytes = total
		}
		if judged {
			if current, ok := replacedBytes(m, d, set); ok {
				o.CurrentBytes = current
			}
		}
		out = append(out, o)
	}
	return out
}
