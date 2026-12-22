package indexer

import (
	"cmp"
	"slices"
	"strings"

	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/seadex-scout/internal/classify"
)

// s0Decision is one release identity's season-0 decision, made once per
// pass over its holders (passEvidence.seasonZero); no surface writes or
// passes on a season-0 placement it does not authorize. specials: a holder's
// Sonarr scope is season 0. agreed: every holder is on it with a Sonarr
// route (placeable), one mapped run its files are the whole of (twinRun),
// one TVDB series and one series title, over one payload; run and twin are
// then that run and its one Sonarr title. A specials identity that does not
// agree places nothing.
type s0Decision struct {
	series   string
	twin     candidate
	run      wanted
	tvdbID   int
	outcome  titleOutcome
	specials bool
	agreed   bool
	checked  bool
}

// mayPlace reports whether the identity's titles may carry an app-made
// placement at all: any identity that is not a special, and a special whose
// holders agree on its run, which is then the only placement written.
func (d *s0Decision) mayPlace() bool { return !d.specials || d.agreed }

// decideSeasonZero is the decision over holders, ambiguous when the identity
// names two payloads (two info hashes).
func decideSeasonZero(holders []curatedRef, ambiguous bool, infoFor EntryInfoFunc) *s0Decision {
	d := &s0Decision{}
	agreed := len(holders) > 0 && !ambiguous
	for i, ref := range holders {
		info := infoFor.ref(ref.entry.AniListID)
		first, last, ok := twinRun(ref.torrent, info)
		w := wanted{kind: wantEpisodes, first: first, last: last}
		series := strings.TrimSpace(info.SeriesTitle)
		d.specials = d.specials || resolvesSpecials(info)
		agreed = agreed && ok && resolvesSpecials(info) && info.TwinSeason == 0 && placeable(info) && series != "" &&
			(i == 0 || w == d.run && info.TvdbID == d.tvdbID && series == d.series)
		d.run, d.tvdbID, d.series = w, info.TvdbID, series
	}
	if !d.specials || !agreed {
		return &s0Decision{specials: d.specials}
	}
	d.agreed = true
	d.twin = canonicalTwin(holders, d.series, d.run)
	return d
}

// canonicalTwin is the one Sonarr title of an agreed special: the series,
// the run and the release flags of the holder that sorts first (holderOrder,
// then its own title), except Dual Audio and the release group, which it
// keeps only where every holder states the same, never taking one holder's.
// It is ready for the wire only where it is for every holder's files
// (wireReady): a title states one revision.
func canonicalTwin(holders []curatedRef, series string, run wanted) candidate {
	t := *slices.MinFunc(holders, func(a, b curatedRef) int {
		return cmp.Or(holderOrder(a, b), cmp.Compare(headedTitle(series, run, a.torrent), headedTitle(series, run, b.torrent)))
	}).torrent
	for _, ref := range holders {
		t.DualAudio = t.DualAudio && ref.torrent.DualAudio
		if strings.TrimSpace(ref.torrent.ReleaseGroup) != strings.TrimSpace(t.ReleaseGroup) {
			t.ReleaseGroup = ""
		}
	}
	cand := headedCandidate(series, run, &t)
	for _, ref := range holders {
		cand.ready = cand.ready && wireReady(cand.title, classify.PayloadRevision(ref.torrent.Files))
	}
	return cand
}

// holderOrder orders an identity's holders by catalogue facts alone, so the
// canonical holder does not depend on the order a pass fetched them in.
func holderOrder(a, b curatedRef) int {
	return cmp.Or(
		cmp.Compare(a.entry.AniListID, b.entry.AniListID),
		cmp.Compare(a.torrent.URL, b.torrent.URL),
		cmp.Compare(a.torrent.InfoHash, b.torrent.InfoHash),
		cmp.Compare(a.torrent.Tracker, b.torrent.Tracker),
	)
}

// twinOf is the agreed special's twin title and its outcome for this pass:
// the canonical title's check, made once per pass under the ownership's
// budget, refused with no read when the title is not ready for the wire,
// else taken from earlier passes' finished checks (memo). While the check is
// deferred the title is the candidate's, for an undecided record.
func (d *s0Decision) twinOf(c *titleCheck, memo map[string]titleOutcome) (string, titleOutcome) {
	if d.agreed && !d.checked {
		d.checked = true
		o, kept := memo[d.memoKey()]
		switch {
		case !d.twin.ready:
			d.outcome = titleRefused
		case kept:
			d.outcome = o
		default:
			d.outcome = d.twin.verdict(c)
		}
	}
	return d.settledTwin()
}

// settledTwin is the twin twinOf made, read with no check, as the journal
// reads it after the ownership: no twin when none was made, which the
// ownership leaves only where its vote vetoed the twin.
func (d *s0Decision) settledTwin() (string, titleOutcome) {
	if !d.agreed || !d.checked || d.outcome == titleRefused {
		return "", titleRefused
	}
	return d.twin.title, d.outcome
}

// memoKey is the key of the decision's twin check in the memo: its series
// and its title, all the check reads.
func (d *s0Decision) memoKey() string { return keyenc.Join(d.series, d.twin.title) }

// finishedSpecials is the memo of the next pass: the twin checks this pass
// finished.
func finishedSpecials(decisions map[string]*s0Decision) map[string]titleOutcome {
	memo := make(map[string]titleOutcome, len(decisions))
	for _, d := range decisions {
		if d.checked && d.outcome != titleDeferred {
			memo[d.memoKey()] = d.outcome
		}
	}
	return memo
}
