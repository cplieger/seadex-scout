package scout

import (
	"context"
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// rereadLibrary reads the titles whose files changed since the library was
// last read and compares them anew, so a finding an import settles goes away
// with the next quick check. Whatever keeps it from that is left to the next
// full check.
func (s *Scout) rereadLibrary(ctx context.Context) {
	start := time.Now()
	changed, err := s.library.Reread(ctx, s.libraryRead)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("changed titles could not be read; the next check tries again", "error", logSafeUpstreamError(err))
		}
		return
	}
	if len(changed) == 0 {
		s.libraryRead = start
		return
	}
	st := s.loadState(ctx)
	mapCache, idx, mapErr := s.loadMapping(ctx, &st)
	if s.cat == nil || !mapUsable(mapErr) {
		return
	}
	entries, err := s.cat.entries()
	if err != nil {
		s.log.Warn("held seadex catalogue could not be read; changed titles wait for the next full pass", "error", err)
		return
	}
	st.Mapping = mapCache
	st.Library.Items = withItems(st.Library.Items, changed)

	only := library.Snapshot{Items: changed}
	touched := entriesOf(entries, s.matcher.Match(ctx, entries, &only, idx, st.Memo))
	if len(touched) == 0 && ctx.Err() == nil {
		s.libraryRead = start
		return
	}
	result := s.matcher.Match(ctx, touched, &st.Library, idx, st.Memo)
	if ctx.Err() != nil {
		return
	}
	compared, failedItems := splitFailedMatches(result.Matches)
	findings := s.comparer.Compare(compared)
	s.notifier.ReportScoped(findings, evaluatedIDs(&result), preserved(failedItems, &result))
	st.Memo = result.Memo
	s.save(ctx, &st)
	s.libraryRead = start
	s.log.Info("changed titles read again", "titles", len(changed), "seadex_entries", len(touched), "findings", len(findings))
}

// withItems is items with each of changed in the place of its older reading,
// or at the end when it is new.
func withItems(items, changed []library.Item) []library.Item {
	at := make(map[string]int, len(items))
	for i := range items {
		at[items[i].Key()] = i
	}
	out := slices.Clone(items)
	for i := range changed {
		if j, ok := at[changed[i].Key()]; ok {
			out[j] = changed[i]
		} else {
			out = append(out, changed[i])
		}
	}
	return out
}

// entriesOf are the entries res found in the library.
func entriesOf(entries []seadex.Entry, res match.Result) []seadex.Entry {
	ids := evaluatedIDs(&res)
	var out []seadex.Entry
	for i := range entries {
		if _, ok := ids[entries[i].AniListID]; ok {
			out = append(out, entries[i])
		}
	}
	return out
}
