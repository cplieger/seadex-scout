package scout

import (
	"cmp"
	"context"
	"slices"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/seadexapi"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// The degraded reasons of an entry re-check that wrote nothing.
const (
	reasonItemReadFailed  = "item-read-failed"
	reasonMappingUnusable = "mapping-unusable"
	reasonSeaDexEmpty     = "seadex-zero-entries"
)

// recheck is the entry re-check of ids: it fetches their SeaDex records, reads
// by id the stored arr items they match, and publishes both with the run's
// finish and a judgement, under the stored mapping, of those entries' copies
// and every copy naming a re-read item (its entry judged from the stored
// record). An item the arr answers not found for loses its row and every copy
// naming it, with their dismissals; every other copy outside the judgement
// stays as it was. An item that could not be read is judged from its stored row,
// and the re-check is degraded. A SeaDex failure, no item read, or no stored
// mapping writes nothing. It reports whether the pass was healthy.
func (s *Scout) recheck(ctx context.Context, ids []int) bool {
	st, err := s.load(ctx)
	if err != nil {
		if ctx.Err() == nil {
			warnUnlogged(s.log, "scan.state.unread", "what is stored could not be read, so the entries are not checked again", err)
		}
		return false
	}
	idx := st.Mapping.Index(st.Policy.Overrides)
	if idx.Len() == 0 {
		return s.recheckDegraded(reasonMappingUnusable)
	}
	s.req.Reached(passes.PhaseFetchingEntries)
	entries, err := s.seadex.FetchEntries(ctx, seadexapi.Options{Mode: seadexapi.FetchIDs, AniListIDs: ids})
	if ctx.Err() != nil {
		return true
	}
	if err != nil {
		return s.recheckDegraded(reasonSeaDexFetchFailed, attrError, logSafeUpstreamError(err))
	}
	matcher := st.Policy.matcher(s.matcher)
	s.req.Reached(passes.PhaseReadingItems)
	first := matcher.Match(ctx, entries, &st.Library, idx, st.Memo)
	if ctx.Err() != nil {
		return true
	}
	refs := matchedItems(&first)
	st.ReadFrom = s.now()
	reads := s.library.WalkItems(ctx, refs)
	if ctx.Err() != nil {
		return true
	}
	st.Read = readWhole(reads)
	lib, gone, failed := refreshItems(&st.Library, reads)
	if lib == nil {
		return s.recheckDegraded(reasonItemReadFailed, degradedWalkAttrs(failed.Ref.Arr, failed.Err)...)
	}
	s.req.Reached(passes.PhaseMatching)
	result := matcher.Offline().Match(ctx, entries, lib, idx, first.Memo)
	if ctx.Err() != nil {
		return true
	}
	st.Catalogue = &CatalogueFetch{FetchedAt: s.now(), Entries: entries, Window: true}
	st.Memo = result.Memo
	st.Library.Items = withoutItems(st.Library.Items, gone)
	st.Reread, st.Gone = refs, gone
	f := &fetched{
		result: &result, idx: idx, entries: entries, snap: lib,
		feedLib: &st.Library, feedMemo: result.Memo,
	}
	if len(st.StoredCatalogue) > 0 {
		f.catalogue = withEntries(st.StoredCatalogue, entries)
	}
	stored := st.StoredCatalogue
	st.Finish = s.recheckFinish(failed)
	st.Finish.Counts = passes.Counts{Items: len(reads)}
	var out judged
	st.Judge = func(ctx context.Context, r *store.ReadTx, pol *Policy, att *State) (err error) {
		g, err := widen(ctx, matcher, f, namedEntries(stored, att.RereadCopies, ids))
		if err != nil {
			return err
		}
		if out, err = s.judgeFetched(ctx, r, pol, g); err != nil {
			return err
		}
		att.Judgement, att.Feed = out.j, out.feed
		att.Finish.Counts.Judged, att.Finish.Counts.Findings = len(out.j.Copies), len(out.findings)
		return nil
	}
	saved := s.publish(ctx, &st, nil)
	s.logComplete("scan.recheck.completed", "entries", len(ids), "items_read", len(reads), "items_gone", len(gone), "findings", len(out.findings))
	return saved
}

// widen is f matched again with extra, the stored records of the other
// entries whose copies name a re-read item, added to its entries; f itself
// when extra is empty.
func widen(ctx context.Context, m *match.Matcher, f *fetched, extra []seadex.Entry) (*fetched, error) {
	if len(extra) == 0 {
		return f, nil
	}
	wide := *f
	wide.entries = append(slices.Clone(f.entries), extra...)
	res := m.Offline().Match(ctx, wide.entries, f.snap, f.idx, f.result.Memo)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	wide.result = &res
	return &wide, nil
}

// recheckFinish is the finish of a re-check that judges what it read, degraded
// when failed, its first failed read, is not nil.
func (s *Scout) recheckFinish(failed *arrwalk.ItemRead) *passes.Finish {
	f := s.finishOf(passes.ResultOK, "")
	if failed != nil {
		s.recheckDegraded(reasonItemReadFailed, degradedWalkAttrs(failed.Ref.Arr, failed.Err)...)
		f = s.finishOf(passes.ResultDegraded, reasonItemReadFailed)
	}
	f.Compared = true
	return f
}

// recheckDegraded makes the entry re-check degraded by reason.
func (s *Scout) recheckDegraded(reason string, attrs ...any) bool {
	s.degraded = reason
	s.log.Warn("scan.recheck.degraded", append([]any{attrReason, reason}, attrs...)...)
	return true
}

// matchedItems are the library items res's matches and hidden copies name,
// each once, in first-named order.
func matchedItems(res *match.Result) []arrwalk.ItemRef {
	var refs []arrwalk.ItemRef
	add := func(it *library.Item) {
		ref := arrwalk.ItemRef{Arr: it.Arr, ID: it.ArrID}
		if !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
	}
	for i := range res.Matches {
		if m := &res.Matches[i]; m.InLibrary() {
			add(m.Item)
		}
	}
	for i := range res.Hidden {
		add(res.Hidden[i].Item)
	}
	return refs
}

// readWhole are the items of reads the arr answered whole.
func readWhole(reads []arrwalk.ItemRead) []arrwalk.ItemRef {
	var refs []arrwalk.ItemRef
	for i := range reads {
		if rd := &reads[i]; rd.Kept && rd.Item.ReadWhole() {
			refs = append(refs, rd.Ref)
		}
	}
	return refs
}

// refreshItems puts each item reads kept into lib in place of its stored
// row, and returns the library to judge: lib without the items the arr no
// longer has or arr_tags excludes. gone are the items the arr answered not
// found for. failed is the first read that failed, nil for none; the item of a
// failed read keeps its stored row, and when every read failed rest is nil.
func refreshItems(lib *library.Snapshot, reads []arrwalk.ItemRead) (rest *library.Snapshot, gone []arrwalk.ItemRef, failed *arrwalk.ItemRead) {
	var dropped []arrwalk.ItemRef
	answered := len(reads) == 0
	for i := range reads {
		rd := &reads[i]
		if rd.Err != nil {
			failed = cmp.Or(failed, rd)
			continue
		}
		answered = true
		if !rd.Kept {
			dropped = append(dropped, rd.Ref)
			if !rd.Found {
				gone = append(gone, rd.Ref)
			}
			continue
		}
		at := slices.IndexFunc(lib.Items, func(it library.Item) bool { return it.Arr == rd.Ref.Arr && it.ArrID == rd.Ref.ID })
		if at >= 0 {
			lib.Items[at] = rd.Item
		}
	}
	if !answered {
		return nil, nil, failed
	}
	out := *lib
	out.Items = withoutItems(lib.Items, dropped)
	return &out, gone, failed
}

// withoutItems is a copy of items without the ones refs name.
func withoutItems(items []library.Item, refs []arrwalk.ItemRef) []library.Item {
	return slices.DeleteFunc(slices.Clone(items), func(it library.Item) bool {
		return slices.Contains(refs, arrwalk.ItemRef{Arr: it.Arr, ID: it.ArrID})
	})
}

// namedEntries are the entries of stored that a copy of keys belongs to,
// but for ids' own.
func namedEntries(stored []seadex.Entry, keys []view.Key, ids []int) []seadex.Entry {
	var out []seadex.Entry
	for i := range stored {
		id := stored[i].AniListID
		if !slices.Contains(ids, id) && slices.ContainsFunc(keys, func(k view.Key) bool { return k.AniListID == id }) {
			out = append(out, stored[i])
		}
	}
	return out
}

// withEntries is stored with each of entries in place of its stored row,
// in AniList id order, as the catalogue table holds it.
func withEntries(stored, entries []seadex.Entry) []seadex.Entry {
	out := slices.DeleteFunc(slices.Clone(stored), func(e seadex.Entry) bool {
		return slices.ContainsFunc(entries, func(f seadex.Entry) bool { return f.AniListID == e.AniListID })
	})
	out = append(out, entries...)
	slices.SortFunc(out, func(a, b seadex.Entry) int { return cmp.Compare(a.AniListID, b.AniListID) })
	return out
}
