package scout

import (
	"context"
	"runtime"
	"slices"
	"testing"
	"weak"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/seadexapi"
)

// watchedLists is a StateStore that keeps a weak pointer into each list a save stores,
// to the list itself and to a part every copy of its rows shares.
type watchedLists struct {
	StateStore
	items    weak.Pointer[library.Item]
	groups   weak.Pointer[string]
	entries  weak.Pointer[seadex.Entry]
	torrents weak.Pointer[seadex.Torrent]
}

func (w *watchedLists) Save(ctx context.Context, st *State) error {
	if items := st.Library.Items; len(items) > 0 && len(items[0].Groups) > 0 {
		w.items, w.groups = weak.Make(&items[0]), weak.Make(&items[0].Groups[0])
	}
	if c := st.Catalogue; c != nil && len(c.Entries) > 0 && len(c.Entries[0].Torrents) > 0 {
		w.entries, w.torrents = weak.Make(&c.Entries[0]), weak.Make(&c.Entries[0].Torrents[0])
	}
	return w.StateStore.Save(ctx, st)
}

// freshSeaDex answers each fetch with lists of its own, as the real client does.
type freshSeaDex struct{ *fakeSeaDex }

func (f freshSeaDex) FetchEntries(ctx context.Context, opts seadexapi.Options) ([]seadex.Entry, error) {
	entries, err := f.fakeSeaDex.FetchEntries(ctx, opts)
	entries = slices.Clone(entries)
	for i := range entries {
		entries[i].Torrents = slices.Clone(entries[i].Torrents)
	}
	return entries, err
}

// TestACheckLeavesNoListBehind: the library and SeaDex's list are most of the memory a
// check needs, and the next check reads its own, so one that something still holds
// doubles them.
func TestACheckLeavesNoListBehind(t *testing.T) {
	for _, kind := range []passes.Kind{passes.KindFull, passes.KindQuick} {
		t.Run(string(kind), func(t *testing.T) {
			f := newVerifyFixtureWith(t, verifyOptions{feed: true, shared: true})
			f.sd.windowEntries = f.sd.entries
			w := &watchedLists{StateStore: f.scout.store}
			f.scout.store, f.scout.seadex = w, freshSeaDex{f.sd}
			if out := f.scout.Run(t.Context(), passes.Request{Kind: kind}); out.Failed {
				t.Fatalf("the check = %+v, want it published", out)
			}
			if w.items == (weak.Pointer[library.Item]{}) || w.torrents == (weak.Pointer[seadex.Torrent]{}) {
				t.Fatal("the check stored no list, so nothing here is tested")
			}
			for range 3 {
				runtime.GC()
			}
			if w.items.Value() != nil || w.groups.Value() != nil {
				t.Error("something holds the check's library")
			}
			if w.entries.Value() != nil || w.torrents.Value() != nil {
				t.Error("something holds SeaDex's list")
			}
			runtime.KeepAlive(f)
		})
	}
}
