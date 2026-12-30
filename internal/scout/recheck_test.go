package scout

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/scheduler/v3/trigger"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/seadexapi"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// recheck runs the entry re-check of ids outside an executor.
func (f *verifyFixture) recheck(t *testing.T, ids ...int) Report {
	t.Helper()
	return f.scout.Run(t.Context(), passes.Request{Kind: passes.KindEntry, Source: passes.SourceUI, AniListIDs: ids})
}

// stored is the catalogue row of aniListID.
func (f *verifyFixture) stored(t *testing.T, aniListID int) seadex.Entry {
	t.Helper()
	var e seadex.Entry
	storetest.Read(t, f.st.db, func(r *store.ReadTx) (err error) {
		e, _, err = f.st.t.Inputs.CatalogueEntry(r, aniListID)
		return err
	})
	return e
}

// unchanged fails when k's stored copy is not before.
func (f *verifyFixture) unchanged(t *testing.T, k view.Key, before view.Copy) {
	t.Helper()
	c, found := f.copyOf(t, k)
	if !found || c.Version != before.Version || c.Judged.Action != before.Judged.Action {
		t.Errorf("copy %v = %+v (found %v), want it left at version %d with action %q", k, c.Judged, found, before.Version, before.Judged.Action)
	}
}

// eraiBest makes Erai-raws, the release the fixture's copy holds, SeaDex's
// best for Frieren.
func (f *verifyFixture) eraiBest() {
	f.sd.entries[0].Torrents = []seadex.Torrent{{
		ReleaseGroup: "Erai-raws", Tracker: "Nyaa", InfoHash: "era", URL: "https://nyaa.si/view/9", IsBest: true,
		Files: []seadex.File{{Name: "Frieren S01E01 1080p.mkv", Length: 1}},
	}}
}

func TestEntryRecheck(t *testing.T) {
	t.Run("a fresh arr item re-judges the entry's copy, reading only that item", func(t *testing.T) {
		f := newVerifyFixture(t)
		f.arr.files[7] = []sonarr.EpisodeFile{{ID: 70, Season: 1, ReleaseGroup: "SubsPlease", Size: 100}}
		if rep := f.recheck(t, frierenCopy.AniListID); rep.Failed || rep.Degraded != "" {
			t.Fatalf("re-check = %+v, want a clean pass", rep)
		}
		if c, _ := f.copy(t); c.Judged.Action != string(wire.ActionNoneAtBest) {
			t.Errorf("the re-checked copy's action = %q, want none_at_best", c.Judged.Action)
		}
		items := libraryRows(t, f.st)
		if len(items) != 1 || !slices.Contains(items[0].Groups, release.NormalizeGroup("SubsPlease")) {
			t.Errorf("stored library = %+v, want the arr's new item", items)
		}
		f.readsOnly(t)
		last := f.sd.opts[len(f.sd.opts)-1]
		if last.Mode != seadexapi.FetchIDs || !slices.Equal(last.AniListIDs, []int{frierenCopy.AniListID}) {
			t.Errorf("SeaDex fetch = %+v, want FetchIDs of the entry alone", last)
		}
	})

	t.Run("a fresh SeaDex record is stored and judged", func(t *testing.T) {
		f := newVerifyFixture(t)
		f.eraiBest()
		if rep := f.recheck(t, frierenCopy.AniListID); rep.Failed || rep.Degraded != "" {
			t.Fatalf("re-check = %+v, want a clean pass", rep)
		}
		if c, _ := f.copy(t); c.Judged.Action != string(wire.ActionNoneAtBest) {
			t.Errorf("the re-checked copy's action = %q, want none_at_best against the new best", c.Judged.Action)
		}
		if e := f.stored(t, frierenCopy.AniListID); len(e.Torrents) != 1 || e.Torrents[0].ReleaseGroup != "Erai-raws" {
			t.Errorf("stored catalogue row = %+v, want SeaDex's new record", e.Torrents)
		}
	})

	t.Run("an updated series re-judges every entry's copy that names it and no other copy", func(t *testing.T) {
		f := newVerifyFixtureWith(t, verifyOptions{sibling: true, shared: true})
		other, _ := f.copyOf(t, sharedCopy)
		f.arr.files[7] = []sonarr.EpisodeFile{
			{ID: 70, Season: 1, ReleaseGroup: "SubsPlease", Size: 100},
			{ID: 72, Season: 2, ReleaseGroup: "SubsPlease", Size: 100},
		}
		if rep := f.recheck(t, frierenCopy.AniListID); rep.Failed || rep.Degraded != "" {
			t.Fatalf("re-check = %+v, want a clean pass", rep)
		}
		for _, k := range []view.Key{frierenCopy, frierenS2Copy} {
			if c, found := f.copyOf(t, k); !found || c.Judged.Action != string(wire.ActionNoneAtBest) {
				t.Errorf("copy %v = %+v (found %v), want re-judged none_at_best", k, c.Judged, found)
			}
		}
		f.unchanged(t, sharedCopy, other)
		if n := f.arr.callCount("SeriesByID"); n != 1 {
			t.Errorf("SeriesByID calls = %d, want the one series both copies name", n)
		}
	})

	t.Run("a series the arr no longer has deletes its row and every entry's copy naming it with their dismissals", func(t *testing.T) {
		f := newVerifyFixtureWith(t, verifyOptions{sibling: true, shared: true})
		other, _ := f.copyOf(t, sharedCopy)
		dismissed := []view.Key{frierenCopy, frierenS2Copy}
		keys := map[view.Key]string{}
		for _, k := range dismissed {
			c, _ := f.copyOf(t, k)
			keys[k] = c.Judged.ReleaseKey
		}
		f.dismiss(t, dismissed...)
		f.arr.gone = true
		if rep := f.recheck(t, frierenCopy.AniListID); rep.Failed || rep.Degraded != "" {
			t.Fatalf("re-check = %+v, want a clean pass", rep)
		}
		for _, k := range dismissed {
			if _, found := f.copyOf(t, k); found {
				t.Errorf("copy %v is still stored, naming the deleted series", k)
			}
		}
		if items := libraryRows(t, f.st); len(items) != 1 || items[0].ArrID != 8 {
			t.Errorf("stored library = %+v, want series 8 alone", items)
		}
		f.unchanged(t, sharedCopy, other)

		// A dismissal left behind would stand again once a full check
		// recreates the copy with the release_key it was dismissed against.
		f.arr.gone = false
		if f.scout.Run(t.Context(), passes.Request{Kind: passes.KindFull}).Failed {
			t.Fatal("the full check that brings the series back failed")
		}
		for _, k := range dismissed {
			c, found := f.copyOf(t, k)
			if !found || c.Judged.ReleaseKey != keys[k] {
				t.Fatalf("copy %v = %+v (found %v), want it recreated with release_key %q", k, c.Judged, found, keys[k])
			}
			if f.dismissed(t, k) {
				t.Errorf("copy %v's dismissal stands again after the series came back", k)
			}
		}
	})

	t.Run("an entry SeaDex no longer lists keeps its copy", func(t *testing.T) {
		f := newVerifyFixture(t)
		before, _ := f.copy(t)
		f.sd.entries = nil
		if rep := f.recheck(t, frierenCopy.AniListID); rep.Failed {
			t.Fatalf("re-check = %+v, want healthy", rep)
		}
		f.unchanged(t, frierenCopy, before)
		if e := f.stored(t, frierenCopy.AniListID); len(e.Torrents) == 0 {
			t.Error("the entry's catalogue row was deleted")
		}
	})

	t.Run("a SeaDex failure writes nothing", func(t *testing.T) {
		f := newVerifyFixture(t)
		f.arr.files[7] = []sonarr.EpisodeFile{{ID: 70, Season: 1, ReleaseGroup: "SubsPlease", Size: 100}}
		f.sd.idsErr = errors.New("seadex down")
		rev := storetest.Rev(t, f.st.db)
		rep := f.recheck(t, frierenCopy.AniListID)
		if rep.Failed || rep.Degraded != reasonSeaDexFetchFailed {
			t.Errorf("re-check = %+v, want degraded %s", rep, reasonSeaDexFetchFailed)
		}
		if after := storetest.Rev(t, f.st.db); after != rev {
			t.Errorf("the re-check changed the store: rev %d, want %d", after, rev)
		}
		if n := f.arr.callCount("SeriesByID"); n != 0 {
			t.Errorf("SeriesByID calls = %d, want none after SeaDex failed", n)
		}
	})

	t.Run("an arr read failure writes nothing", func(t *testing.T) {
		f := newVerifyFixture(t)
		f.eraiBest()
		f.arr.byIDErr = errors.New("sonarr down")
		rev := storetest.Rev(t, f.st.db)
		rep := f.recheck(t, frierenCopy.AniListID)
		if rep.Failed || rep.Degraded != reasonItemReadFailed {
			t.Errorf("re-check = %+v, want degraded %s", rep, reasonItemReadFailed)
		}
		if after := storetest.Rev(t, f.st.db); after != rev {
			t.Errorf("the re-check changed the store: rev %d, want %d", after, rev)
		}
		if e := f.stored(t, frierenCopy.AniListID); len(e.Torrents) == 0 || e.Torrents[0].ReleaseGroup != "SubsPlease" {
			t.Errorf("stored catalogue row = %+v, want the one stored before", e.Torrents)
		}
	})

	t.Run("an item that cannot be read keeps no other from being checked", func(t *testing.T) {
		f := newVerifyFixtureWith(t, verifyOptions{shared: true})
		before, _ := f.copy(t)
		f.arr.filesErrFor = map[int]error{7: errors.New("sonarr down")}
		f.arr.files[8] = []sonarr.EpisodeFile{{ID: 80, Season: 1, ReleaseGroup: "NewGroup", Size: 100}}
		rep := f.recheck(t, frierenCopy.AniListID, sharedCopy.AniListID)
		if rep.Failed || rep.Degraded != reasonItemReadFailed {
			t.Errorf("re-check = %+v, want degraded %s", rep, reasonItemReadFailed)
		}
		if c, _ := f.copyOf(t, sharedCopy); !slices.Equal(c.Judged.Holds.Groups, []string{release.NormalizeGroup("NewGroup")}) {
			t.Errorf("the copy of the item that was read holds %v, want its new file's group", c.Judged.Holds.Groups)
		}
		f.unchanged(t, frierenCopy, before)
	})

	t.Run("its publish writes the run's finish", func(t *testing.T) {
		f := newVerifyFixture(t)
		f.arr.files[7] = []sonarr.EpisodeFile{{ID: 70, Season: 1, ReleaseGroup: "SubsPlease", Size: 100}}
		ex := f.executor(t, f.scout)
		tk, err := ex.Submit(passes.Request{Kind: passes.KindEntry, Source: passes.SourceUI, AniListIDs: []int{frierenCopy.AniListID}})
		if err != nil {
			t.Fatal(err)
		}
		if out := awaitResult(t, tk); !out.OK {
			t.Fatalf("re-check = %+v, want OK", out)
		}
		rec := f.run(t, tk.ID)
		if rec.Result != passes.ResultOK || !rec.Compared || rec.Counts.Judged != 1 || rec.Counts.States != 1 || rec.Phase != passes.PhasePublishing {
			t.Errorf("run = %+v, want ok, compared, one copy judged and one state changed, finished in its publish", rec)
		}
	})
}

// executor runs sc's passes over the fixture's store until the test ends.
func (f *verifyFixture) executor(t *testing.T, sc *Scout) *passes.Executor {
	t.Helper()
	ex := passes.NewExecutor(func(ctx context.Context, req passes.Request) passes.Outcome {
		rep := sc.Run(ctx, req)
		return passes.Outcome{OK: !rep.Failed, Reason: cmp.Or(rep.Reason, rep.Degraded)}
	}, f.st.db, f.st.t.Runs)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ex.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		ex.Close()
		<-done
	})
	return ex
}

func awaitResult(t *testing.T, tk *passes.Ticket) trigger.Result {
	t.Helper()
	select {
	case out := <-tk.Result():
		return out
	case <-time.After(30 * time.Second):
		t.Fatalf("pass %d has no result after 30s", tk.ID)
		return trigger.Result{}
	}
}

// run is the stored run row id.
func (f *verifyFixture) run(t *testing.T, id uint64) passes.Record {
	t.Helper()
	return storedRun(t, f.st, id)
}

func storedRun(t *testing.T, st *StoreState, id uint64) (rec passes.Record) {
	t.Helper()
	found := false
	storetest.Read(t, st.db, func(r *store.ReadTx) (err error) {
		rec, found, err = st.t.Runs.Run(r, id)
		return err
	})
	if !found {
		t.Fatalf("run %d is not stored", id)
	}
	return rec
}
