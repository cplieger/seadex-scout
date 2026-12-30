package scout

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"testing"
	"weak"

	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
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

// TestAFullCheckReadsAStoredListOnlyInPlaceOfAnother: the stored library and the stored
// SeaDex list are as big as the ones a full check fetches, so it reads a library only for
// an arr that failed, and the list only when SeaDex did.
func TestAFullCheckReadsAStoredListOnlyInPlaceOfAnother(t *testing.T) {
	run := func(t *testing.T, sea *fakeSeaDex, sonarr *fakeSonarr, listErr error) (*fakeStore, bool) {
		t.Helper()
		deps, st := tickDeps(scoutTestLogger(), sea, nil, 1)
		if sonarr != nil {
			films := &fakeRadarr{movies: []radarr.Movie{{ID: 1, Title: "Film", IDs: radarr.ExternalIDs{TMDB: 5}}}}
			deps.Library = arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{sonarr}, Radarr: films, Logger: scoutTestLogger()})
		}
		st.st.StoredCatalogue, st.st.Library.Items = seadexFrierenEntry(), []library.Item{{Arr: library.ArrSonarr, ArrID: 7, Title: "Frieren", TvdbID: 123}}
		st.listErr = listErr
		return st, newScout(deps).Run(t.Context(), passes.Request{Kind: passes.KindFull}).Failed
	}
	t.Run("all answer", func(t *testing.T) {
		st, failed := run(t, &fakeSeaDex{entries: seadexFrierenEntry()}, nil, nil)
		if failed || len(st.libraries) != 0 || st.catalogues != 0 {
			t.Errorf("failed %t, read the stored libraries of %v and the stored list %d times; want neither", failed, st.libraries, st.catalogues)
		}
	})
	t.Run("Sonarr fails", func(t *testing.T) {
		st, failed := run(t, &fakeSeaDex{entries: seadexFrierenEntry()}, &fakeSonarr{listErr: errors.New("refused")}, nil)
		if failed || !slices.Equal(st.libraries, []string{library.ArrSonarr}) || st.catalogues != 0 {
			t.Errorf("failed %t, read the stored libraries of %v and the stored list %d times; want Sonarr's library alone", failed, st.libraries, st.catalogues)
		}
	})
	t.Run("SeaDex fails", func(t *testing.T) {
		st, failed := run(t, &fakeSeaDex{err: errors.New("down")}, nil, nil)
		if failed || len(st.libraries) != 0 || st.catalogues != 1 {
			t.Errorf("failed %t, read the stored libraries of %v and the stored list %d times; want the list once", failed, st.libraries, st.catalogues)
		}
	})
	t.Run("a stored list that cannot be read fails the check", func(t *testing.T) {
		st, failed := run(t, &fakeSeaDex{err: errors.New("down")}, nil, errors.New("disk"))
		if !failed || st.saves != 0 {
			t.Errorf("failed %t after %d saves, want a failed check that stored nothing", failed, st.saves)
		}
	})
}
