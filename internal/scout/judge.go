package scout

import (
	"context"
	"time"

	"github.com/cplieger/seadex-scout/internal/compare"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
)

// fetched is what a pass's fetch half hands its publish to judge.
type fetched struct {
	staleAt time.Time
	// snap is the library the match ran over; judged is it when the
	// judgement may judge copies SeaDex does not list, else nil.
	snap   *library.Snapshot
	result *match.Result
	idx    *mapping.Index
	judged *library.Snapshot
	listed map[int]bool
	// feed was built over feedLib and feedMemo.
	feed     *indexer.Publication
	feedLib  *library.Snapshot
	feedMemo match.Memo
	entries  []seadex.Entry
	// catalogue, when set, makes the publish rebuild the feed over it inside
	// its own transaction, in place of feed.
	catalogue []seadex.Entry
}

// judgeFetched judges f under pol, the policy the publish's transaction
// holds, read through r; the publish has shown it is the policy f was
// fetched under.
func (s *Scout) judgeFetched(ctx context.Context, r *store.ReadTx, pol *Policy, f *fetched) (judged, error) {
	feed, err := s.feedUnder(ctx, r, pol, f)
	if err != nil {
		return judged{}, err
	}
	clean := splitFailedMatches(f.result.Matches)
	outcomes := pol.comparer(s.log).Compare(clean)
	j := s.judgeUnder(pol, &JudgeInputs{
		Result: f.result, Library: f.judged, Index: f.idx, Listed: f.listed, Outcomes: outcomes,
		Now: s.now(), StaleAt: f.staleAt,
	})
	return judged{j: j, feed: feed, result: f.result, idx: f.idx, policy: *pol, findings: compare.Findings(outcomes)}, nil
}

// feedUnder is f's feed pass as the publish writes it: rebuilt over
// f.catalogue when it names one; f.feed while it was built over the feed r
// holds and under pol's switches, else built again.
func (s *Scout) feedUnder(ctx context.Context, r *store.ReadTx, pol *Policy, f *fetched) (*indexer.Publication, error) {
	if f.catalogue != nil {
		in := storedInputs{catalogue: f.catalogue, library: f.feedLib, memo: f.feedMemo}
		return s.storedFeedIn(ctx, r, pol, &in, f.idx)
	}
	if f.feed == nil {
		return nil, nil
	}
	fresh, err := f.feed.Fresh(r, pol.Switches)
	if err != nil || fresh {
		return f.feed, err
	}
	return f.feed.Redo(ctx, r, pol.feedInfo(f.idx, f.feedLib, f.feedMemo))
}

// storedFeedIn is the feed rebuilt over in's catalogue inside a write, read
// through r once the write put the inputs it judges. It is nil when
// idx is empty, and the write then decides no offering.
func (s *Scout) storedFeedIn(ctx context.Context, r *store.ReadTx, pol *Policy, in *storedInputs, idx *mapping.Index) (*indexer.Publication, error) {
	if idx.Len() == 0 {
		return nil, nil
	}
	return s.feed.RebuildIn(ctx, r, in.catalogue, pol.feedInfo(idx, in.library, in.memo))
}

// storedInputs are the inputs a re-evaluate or a save re-judge judges from.
type storedInputs struct {
	staleAt   time.Time
	library   *library.Snapshot
	cache     *mapping.Cache
	memo      match.Memo
	catalogue []seadex.Entry
	// off are the arrs Connections turns off, whose items library leaves out.
	off []string
}

// unread are the arrs turned on of which no item is stored: a restored store
// holds none until a full check has read the arr, so their copies stand.
func (in *storedInputs) unread() map[string]bool {
	unread := standSet(libraryArrs(nil))
	for _, arr := range in.off {
		delete(unread, arr)
	}
	for i := range in.library.Items {
		delete(unread, in.library.Items[i].Arr)
	}
	return unread
}

// judgeStored judges every copy from in under pol, fetching nothing, with
// the feed rebuilt from in through r. An entry whose title the memo does not
// hold is kept. An empty mapping index would type every entry as anime, so
// it rebuilds no feed and the served one stays.
func (s *Scout) judgeStored(ctx context.Context, r *store.ReadTx, pol *Policy, in *storedInputs) (judged, error) {
	idx := in.cache.Index(pol.Overrides)
	result := pol.matcher(s.matcher).Offline().Match(ctx, in.catalogue, in.library, idx, in.memo)
	if err := ctx.Err(); err != nil {
		return judged{}, err
	}
	var feed *indexer.Publication
	if idx.Len() > 0 {
		var err error
		if feed, err = s.feed.RebuildIn(ctx, r, in.catalogue, pol.feedInfo(idx, in.library, in.memo)); err != nil {
			return judged{}, err
		}
	}
	clean := splitFailedMatches(result.Matches)
	outcomes := pol.comparer(s.log).Compare(clean)
	j := s.judgeUnder(pol, &JudgeInputs{
		Result: &result, Library: in.library, Index: idx, Listed: listedIDs(in.catalogue), Outcomes: outcomes,
		Now: s.now(), StaleAt: in.staleAt,
	})
	j.Prune, j.Stand = true, in.unread()
	return judged{j: j, feed: feed, result: &result, idx: idx, policy: *pol, findings: compare.Findings(outcomes)}, nil
}

// judgeUnder is Judge under pol with the scout's build, recording the
// versions pol was read at.
func (s *Scout) judgeUnder(pol *Policy, in *JudgeInputs) *Judgement {
	in.Build, in.FeedConfigured = s.build, pol.Switches.Configured()
	j := Judge(pol.auditor(), in)
	j.FiltersVersion, j.OverridesVersion = pol.FiltersVersion, pol.OverridesVersion
	j.Ignore = pol.Filters.IgnoreSet()
	return j
}
