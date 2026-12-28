package scout

import (
	"context"
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/state"
)

// imports are the titles read anew since the library was last read whole,
// because Sonarr or Radarr imported or deleted a file of theirs. They are held
// in memory alone: a new process begins with a full pass.
type imports struct {
	items   map[string]library.Item
	history map[string]arrwalk.History
	// waiting are the keys of items no pass has compared yet.
	waiting map[string]bool
}

// newImports starts over from a library read whole at read.
func newImports(read time.Time) imports {
	return imports{
		items: map[string]library.Item{}, waiting: map[string]bool{},
		history: map[string]arrwalk.History{library.ArrSonarr: {Read: read}, library.ArrRadarr: {Read: read}},
	}
}

// readImports reads what each arr changed since the tick before. One that
// does not answer is asked for the same again by the next tick.
func (s *Scout) readImports(ctx context.Context) {
	for _, arr := range s.library.EnabledArrs() {
		items, history, err := s.library.Reread(ctx, arr, s.imports.history[arr])
		if err != nil {
			if ctx.Err() == nil {
				s.log.Warn("imports could not be read; the next check tries again", "arr", arr, "error", logSafeUpstreamError(err))
			}
			continue
		}
		s.imports.history[arr] = history
		for i := range items {
			key := items[i].Key()
			s.imports.items[key], s.imports.waiting[key] = items[i], true
		}
	}
}

// loadTickState is the stored state with the imports in its library.
func (s *Scout) loadTickState(ctx context.Context) state.State {
	st := s.loadState(ctx)
	if len(s.imports.items) == 0 {
		return st
	}
	items := slices.Clone(st.Library.Items)
	placed := make(map[string]bool, len(s.imports.items))
	for i := range items {
		if it, ok := s.imports.items[items[i].Key()]; ok {
			items[i], placed[it.Key()] = it, true
		}
	}
	for key, it := range s.imports.items {
		if !placed[key] {
			items = append(items, it)
		}
	}
	st.Library.Items = items
	return st
}

// importedEntries are the entries of the imports no pass has compared yet, as
// the held catalogue has them; the caller made sure that it is current. ok is
// false when it cannot be read, and the imports wait on.
func (s *Scout) importedEntries(ctx context.Context, st *state.State, idx *mapping.Index) (found []seadex.Entry, ok bool) {
	if len(s.imports.waiting) == 0 {
		return nil, true
	}
	entries, err := s.cat.entries()
	if err != nil {
		s.log.Warn("held seadex catalogue could not be read; imports wait for the next full pass", "error", err)
		return nil, false
	}
	var only library.Snapshot
	for key := range s.imports.waiting {
		only.Items = append(only.Items, s.imports.items[key])
	}
	res := s.matcher.Match(ctx, entries, &only, idx, st.Memo)
	st.Memo = res.Memo
	ids := evaluatedIDs(&res)
	return slices.DeleteFunc(entries, func(e seadex.Entry) bool { _, in := ids[e.AniListID]; return !in }), true
}

// withEntries is window with each of more it does not hold itself.
func withEntries(window, more []seadex.Entry) []seadex.Entry {
	for i := range more {
		if !slices.ContainsFunc(window, func(e seadex.Entry) bool { return e.AniListID == more[i].AniListID }) {
			window = append(window, more[i])
		}
	}
	return window
}

// catalogueCurrent reports whether the held catalogue has every change of
// SeaDex up to a window that starts at since and was read whole.
func (s *Scout) catalogueCurrent(since time.Time) bool { return s.cat != nil && s.cat.covers(since) }
