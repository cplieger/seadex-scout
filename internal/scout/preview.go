package scout

import (
	"context"
	"slices"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/view"
)

// Preview is a draft override's judgement of its entry: each copy as the
// stored overrides judge it and as the draft does, by key. A copy the
// judgement keeps from its last state is a view.Copy of shape kept alone.
type Preview struct {
	Before map[view.Key]view.Copy
	After  map[view.Key]view.Copy
}

// PreviewOverride judges draft's entry from the stored inputs twice in one
// read, under the stored overrides and with draft in place of the entry's
// own, fetching and writing nothing. With no stored catalogue both sides
// are empty.
func (s *Scout) PreviewOverride(ctx context.Context, st *StoreState, draft *mapping.Record) (Preview, error) {
	p := Preview{Before: map[view.Key]view.Copy{}, After: map[view.Key]view.Copy{}}
	err := st.db.View(ctx, func(r *bolttable.ReadTx) error {
		in, found, err := st.storedInputs(r)
		if err != nil || !found {
			return err
		}
		pol, err := st.policy(r, nil, policyHeld)
		if err != nil {
			return err
		}
		now := s.now()
		if p.Before, err = s.judgeEntry(ctx, &pol, &in, draft.AniListID, now); err != nil {
			return err
		}
		drafted := pol
		drafted.Overrides = append(slices.DeleteFunc(slices.Clone(pol.Overrides), func(o mapping.Record) bool {
			return o.AniListID == draft.AniListID
		}), *draft)
		p.After, err = s.judgeEntry(ctx, &drafted, &in, draft.AniListID, now)
		return err
	})
	return p, err
}

// judgeEntry judges entry id's copies from in under pol: the whole stored
// catalogue against the whole stored library, as rejudge judges, so an item
// another listed entry covers gives id no not_on_seadex copy.
func (s *Scout) judgeEntry(ctx context.Context, pol *Policy, in *storedInputs, id int, now time.Time) (map[view.Key]view.Copy, error) {
	idx := in.cache.Index(pol.Overrides)
	result := pol.matcher(s.matcher).Offline().Match(ctx, in.catalogue, in.library, idx, in.memo)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	j := s.judgeUnder(pol, &JudgeInputs{
		Result: &result, Library: in.library, Index: idx, Listed: listedIDs(in.catalogue),
		Outcomes: pol.comparer(s.log).Compare(splitFailedMatches(result.Matches)),
		Now:      now, StaleAt: in.staleAt, FeedConfigured: s.feedConfigured(),
	})
	out := map[view.Key]view.Copy{}
	for k := range j.Copies {
		if k.AniListID == id {
			out[k] = j.Copies[k]
		}
	}
	kept := view.Copy{Shape: view.ShapeKept}
	for k := range j.Kept {
		if k.AniListID == id {
			out[k] = kept
		}
	}
	if _, ok := j.KeptIDs[id]; ok {
		for _, arr := range []string{library.ArrSonarr, library.ArrRadarr} {
			out[view.Key{Arr: arr, AniListID: id}] = kept
		}
	}
	return out, nil
}
