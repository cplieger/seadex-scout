package compare

import (
	"slices"

	"github.com/cplieger/seadex-scout/internal/align"
	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/filter"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// NoAction is why a compared copy carries no finding.
type NoAction string

const (
	// noneAtBest means the copy holds a best at its listed revision, whatever
	// filter or tracker keeps that best out; or the entry lists no best.
	noneAtBest NoAction = "none_at_best"
	// noneFiltered means one of the operator's filters, named in
	// [Outcome.Filter], hides a better release: a best the copy does not hold,
	// or a newer revision of a group it holds.
	noneFiltered NoAction = "none_filtered"
	// noneUnobtainable means the better release, another group's best or a newer
	// revision of a group the copy holds, is only on a tracker the app cannot
	// announce.
	noneUnobtainable NoAction = "none_unobtainable"
	// noneNotJudged means the comparison stopped before a verdict, for the reason
	// in [Outcome.NotJudged].
	noneNotJudged NoAction = "none_not_judged"
)

// Filter names the operator filter that hid a better release.
type Filter string

// The filters, in the order the comparer applies them.
const (
	filterTag        Filter = "tag"
	filterRemux      Filter = "remux"
	filterDualAudio  Filter = "dual_audio"
	filterAnimeBytes Filter = "animebytes"
)

// NotJudged is why a copy's comparison stopped before a verdict.
type NotJudged string

const (
	// notJudgedNoFile means the copy holds no file in the judged scope.
	notJudgedNoFile NotJudged = "no_file"
	// notJudgedWithheld means Sonarr's AniList ids exclude the entry.
	notJudgedWithheld NotJudged = "withheld"
	// notJudgedNotPlaced means the copy's files cannot be placed on the entry's
	// episodes (an offered season bucket).
	notJudgedNotPlaced NotJudged = "not_placed"
)

// Option is one best or alt torrent SeaDex lists for the entry, with its size
// and the size of the copy's files it would replace whole. Each size is 0 when
// unknown. Torrent is SeaDex's record of it, Filtered says that the owner's tags keep it out
// of the judgement, and Obtainable that it can be had from a tracker they use.
type Option struct {
	Torrent      *seadex.Torrent
	Group        string
	Tracker      string
	URL          string
	Bytes        int64
	CurrentBytes int64
	Best         bool
	Filtered     bool
	Obtainable   bool
}

// Outcome is the comparison of one in-library copy: exactly one of Finding and
// NoAction is set.
type Outcome struct {
	Finding *Finding
	// Unplaced is set for a copy its series' order leaves unplaced: each best the
	// filters keep, as a Finding with no status, in the order a headline is chosen.
	Unplaced  []Finding
	NoAction  NoAction
	Filter    Filter
	NotJudged NotJudged
	Arr       string
	// Options are every best and alt the entry lists, in SeaDex's order, with a
	// definite AnimeBytes torrent left out while AnimeBytes is off.
	Options []Option
	// HiddenBests counts the best ones among those left out.
	HiddenBests int
	AniListID   int
	Approx      bool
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
func silentOutcome(m *match.Match, bests []candidate, heldAtBest bool) (NoAction, Filter) {
	if len(bests) == 0 {
		return noneAtBest, ""
	}
	// Judged against every best, whatever keeps one out of recommended, so a copy
	// on a best gets none_at_best rather than a code saying a better release exists.
	every := align.Listing{
		Downloads: episodeSpans(bests), Best: groupSet(bests), BestRevisions: bestRevisions(bests),
		BestSizes: classify.FileSizes(torrentsOf(bests)), Sizes: classify.FileSizes(m.Entry.Torrents),
	}
	ed := align.Decide(m.Item, m.AlignEntry(), &every)
	if ed.Outcome == align.OutcomeAligned {
		return noneAtBest, ""
	}
	if by := hidingFilter(bests, &ed, heldAtBest); by != "" {
		return noneFiltered, by
	}
	if slices.ContainsFunc(ed.From, func(i int) bool { return bests[i].kept }) {
		// One that can be had has some of the episodes at least, and the copy is at
		// best among those the filters keep.
		return noneAtBest, ""
	}
	return noneUnobtainable, ""
}

// hidingFilter returns the first filter, in torrent order, that hid a best
// better than the copy ed decides, or "" when no filter hid one: a torrent of
// one of ed's superseded groups only above that group's own held revision,
// and another group's best only when heldAtBest is false. Of a copy partly at
// best, the bests with its other episodes are better.
func hidingFilter(bests []candidate, ed *align.Decision, heldAtBest bool) Filter {
	better := func(i int) bool {
		if ed.PartlyBest {
			return slices.Contains(ed.From, i)
		}
		if held, superseded := ed.SupersededHeld[release.NormalizeGroup(bests[i].rel.Group)]; superseded {
			return release.RevisionBehind(held, bests[i].rel.Revision)
		}
		if heldAtBest {
			// The copy holds a best the filters keep, so only a filter hiding a
			// superseded group's newer revision explains the silence; another
			// best's filter does not.
			return false
		}
		return true
	}
	for i := range bests {
		if bests[i].by != "" && better(i) {
			return bests[i].by
		}
	}
	return ""
}

// contentFilter returns the first tag or content filter that hides t, or ""
// when none does.
func (c *Comparer) contentFilter(t *seadex.Torrent, rel *release.Release) Filter {
	// The operator's tag exclusions for this surface, asked per occurrence: only
	// the torrent whose own tags are excluded drops out, unlike the feed's
	// identity-wide closure in internal/indexer's splitCurationWarned.
	switch {
	case c.tags.Excludes(t.Tags, tagfilter.SurfaceFindings):
		return filterTag
	case !filter.KeepNonTracker(rel, filter.Options{ExcludeRemux: c.opts.ExcludeRemux}):
		return filterRemux
	case !filter.KeepNonTracker(rel, c.opts):
		return filterDualAudio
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
		o := Option{
			Torrent: t, Group: cand.rel.Group, Tracker: cand.rel.Tracker, URL: classify.PublishURL(t), Best: t.IsBest,
			Filtered: c.tags.Excludes(t.Tags, tagfilter.SurfaceReport), Obtainable: classify.Obtainable(&cand.rel, t, c.animeBytes),
		}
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
