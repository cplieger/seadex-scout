package scout

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"go.etcd.io/bbolt"
)

func TestStoreStateSaveWritesTheTagCensus(t *testing.T) {
	s := newStoreState(t)
	tags := func(t *testing.T) []inputs.Tag {
		t.Helper()
		var got []inputs.Tag
		err := s.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) { got, err = s.t.Inputs.Tags(r); return err })
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	at := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	full := []seadex.Entry{
		{AniListID: 1, Torrents: []seadex.Torrent{{Tags: []string{"Dual Audio", "dual audio"}}, {Tags: []string{"Dual Audio"}}}},
		{AniListID: 2, Torrents: []seadex.Torrent{{Tags: []string{" HDR "}}}},
	}
	if err := s.Save(t.Context(), asLoaded(t, s, &State{Catalogue: &CatalogueFetch{FetchedAt: at, Entries: full}})); err != nil {
		t.Fatal(err)
	}

	t.Run("a complete catalogue stores one row per canonical tag", func(t *testing.T) {
		got := tags(t)
		want := []inputs.Tag{
			{Tag: "dual audio", Label: "Dual Audio", Torrents: 2, FirstSeen: at},
			{Tag: "hdr", Label: "HDR", Torrents: 1, FirstSeen: at},
		}
		if len(got) != len(want) {
			t.Fatalf("Tags = %+v, want %+v", got, want)
		}
		for i := range want {
			if got[i].Tag != want[i].Tag || got[i].Label != want[i].Label || got[i].Torrents != want[i].Torrents ||
				!got[i].FirstSeen.Equal(want[i].FirstSeen) || !got[i].GoneSince.IsZero() {
				t.Errorf("Tags[%d] = %+v, want %+v", i, got[i], want[i])
			}
		}
	})

	t.Run("a quick check counts the catalogue as stored after its write", func(t *testing.T) {
		window := []seadex.Entry{
			{AniListID: 2, Torrents: []seadex.Torrent{{Tags: []string{"HDR"}}, {Tags: []string{"Remux"}}}},
			{AniListID: 3, Torrents: []seadex.Torrent{{Tags: []string{"Remux"}}}},
		}
		later := at.Add(time.Hour)
		if err := s.Save(t.Context(), asLoaded(t, s, &State{Catalogue: &CatalogueFetch{FetchedAt: later, Entries: window, Window: true}})); err != nil {
			t.Fatal(err)
		}
		got := map[string]inputs.Tag{}
		for _, tag := range tags(t) {
			got[tag.Tag] = tag
		}
		if r := got["remux"]; r.Torrents != 2 || r.Label != "Remux" || !r.FirstSeen.Equal(later) {
			t.Errorf("remux = %+v, want 2 torrents, first seen at the quick check", r)
		}
		if d := got["dual audio"]; d.Torrents != 2 || !d.FirstSeen.Equal(at) {
			t.Errorf("dual audio = %+v, want the entry the window left still counted, first seen at the full check", d)
		}
		if h := got["hdr"]; h.Torrents != 1 || !h.FirstSeen.Equal(at) {
			t.Errorf("hdr = %+v, want 1 torrent from the rewritten entry", h)
		}
	})

	t.Run("a gone tag stays while a filter names it", func(t *testing.T) {
		fresh := newStoreState(t)
		saveFilters(t, fresh, &settings.Filters{ExcludeTags: map[string][]string{"hdr": {"feed"}}})
		gone := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{{Tags: []string{"HDR", "VFR"}}}}}
		if err := fresh.Save(t.Context(), asLoaded(t, fresh, &State{Catalogue: &CatalogueFetch{FetchedAt: at, Entries: gone}})); err != nil {
			t.Fatal(err)
		}
		later := at.Add(24 * time.Hour)
		none := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{{}}}}
		if err := fresh.Save(t.Context(), asLoaded(t, fresh, &State{Catalogue: &CatalogueFetch{FetchedAt: later, Entries: none}})); err != nil {
			t.Fatal(err)
		}
		var got []inputs.Tag
		if err := fresh.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) { got, err = fresh.t.Inputs.Tags(r); return err }); err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Tag != "hdr" || got[0].Torrents != 0 || !got[0].GoneSince.Equal(later) {
			t.Errorf("Tags = %+v, want only hdr at 0, gone since the second full check: vfr no filter names is deleted", got)
		}
	})

	t.Run("a tag of only unsafe runes is left out and the publish commits", func(t *testing.T) {
		fresh := newStoreState(t)
		entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{{Tags: []string{"\u202e", "HDR"}}}}}
		if err := fresh.Save(t.Context(), asLoaded(t, fresh, &State{Catalogue: &CatalogueFetch{FetchedAt: at, Entries: entries}})); err != nil {
			t.Fatalf("Save = %v, want the publish to commit", err)
		}
		var got []inputs.Tag
		if err := fresh.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) { got, err = fresh.t.Inputs.Tags(r); return err }); err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Tag != "hdr" {
			t.Errorf("Tags = %+v, want only hdr", got)
		}
	})
}

func TestStoreStateSaveWritesTheArrTagLists(t *testing.T) {
	s := newStoreState(t)
	tagsOf := func(t *testing.T) []string {
		t.Helper()
		var meta inputs.LibraryMeta
		err := s.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
			meta, _, err = s.t.Inputs.LibraryMetaOf(r, library.ArrSonarr)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return meta.Tags
	}
	items := []library.Item{{Arr: library.ArrSonarr, ArrID: 7, Title: "Frieren", TvdbID: 123}}
	save := func(t *testing.T, tags map[string][]string) {
		t.Helper()
		if err := s.Save(t.Context(), asLoaded(t, s, &State{Library: library.Snapshot{Items: items, ArrTags: tags}})); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("a walk's labels are stored with its library", func(t *testing.T) {
		save(t, map[string][]string{library.ArrSonarr: {"anime", "keep"}})
		if got := tagsOf(t); !slices.Equal(got, []string{"anime", "keep"}) {
			t.Errorf("tags = %v", got)
		}
	})
	t.Run("a walk whose tag read failed keeps the stored labels", func(t *testing.T) {
		save(t, nil)
		if got := tagsOf(t); !slices.Equal(got, []string{"anime", "keep"}) {
			t.Errorf("tags = %v, want the stored list kept", got)
		}
	})
}

// seedStoredInputs seeds s with one library item, one mapping record and one
// memo entry.
func seedStoredInputs(t *testing.T, s *StoreState) {
	t.Helper()
	st := State{
		Library: library.Snapshot{Items: []library.Item{{Arr: library.ArrSonarr, ArrID: 7, Title: "Frieren", TvdbID: 123}}},
		Mapping: frierenMappingCache(),
		Memo:    match.Memo{Entries: map[int]match.MemoEntry{154587: {Titles: []string{"Frieren"}, Year: 2023}}},
	}
	if err := s.Save(t.Context(), asLoaded(t, s, &st)); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

// libraryRows reads the stored items of every arr.
func libraryRows(t *testing.T, s *StoreState) []library.Item {
	t.Helper()
	var items []library.Item
	err := s.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		for _, arr := range []string{library.ArrRadarr, library.ArrSonarr} {
			got, err := s.t.Inputs.Library(r, arr)
			if err != nil {
				return err
			}
			items = append(items, got...)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return items
}

// corruptMemoRow overwrites the stored memo row of AniList id with bytes no
// codec decodes, through bbolt with the store closed.
func corruptMemoRow(t *testing.T, path string, id uint64) {
	t.Helper()
	db, err := bbolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(store.AniListMemo.Namespace.Name)).Bucket([]byte{store.AniListMemo.Prefix})
		return b.Put(binary.BigEndian.AppendUint64(nil, id), []byte("{not json"))
	})
	if err != nil {
		t.Fatal(err)
	}
}

// corruptLiveMemoRow breaks the stored memo row for Frieren in the file of
// a store that is open. Open's verify resets a derived namespace corrupted
// while the store was closed, so a read meets a corrupt row only when the
// file changes under a running store; bbolt reads through a shared mmap,
// so a write to the file is seen without a reopen.
func corruptLiveMemoRow(t *testing.T, path string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	row := []byte(`{"titles":[{"title":"Frieren"`)
	if !bytes.Contains(b, row) {
		t.Fatalf("no stored memo row %q in %s", row, path)
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for off := 0; ; {
		i := bytes.Index(b[off:], row)
		if i < 0 {
			break
		}
		if _, err := f.WriteAt([]byte("x"), int64(off+i)); err != nil {
			t.Fatal(err)
		}
		off += i + len(row)
	}
}

func TestStoreStateRefusesASaveAfterAFailedLoad(t *testing.T) {
	t.Run("a cancelled load", func(t *testing.T) {
		s := newStoreState(t)
		seedStoredInputs(t, s)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := s.Load(ctx); err == nil {
			t.Fatal("Load under a cancelled context succeeded")
		}
		before := storeChanges(t, s)
		var st State
		if err := s.Save(t.Context(), &st); !errors.Is(err, ErrSaveRefused) {
			t.Errorf("Save after a cancelled Load = %v, want ErrSaveRefused", err)
		}
		if after := storeChanges(t, s); after != before {
			t.Errorf("the refused Save recorded %d changes, want none", after-before)
		}
		if items := libraryRows(t, s); len(items) != 1 {
			t.Errorf("stored library = %+v, want the seeded item", items)
		}

		t.Run("a successful load lifts the refusal", func(t *testing.T) {
			st, err := s.Load(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if len(st.Library.Items) != 1 || len(st.Mapping.Records) != 1 || len(st.Memo.Entries) != 1 {
				t.Fatalf("Load = %+v, want the seeded inputs", st)
			}
			st.Library.Items = append(st.Library.Items, library.Item{Arr: library.ArrSonarr, ArrID: 8, Title: "Bebop"})
			if err := s.Save(t.Context(), &st); err != nil {
				t.Fatalf("Save after a successful Load = %v, want nil", err)
			}
			if items := libraryRows(t, s); len(items) != 2 {
				t.Errorf("stored library = %+v, want the seeded item and the new one", items)
			}
		})
	})

	t.Run("a load that meets a corrupt row", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "seadex-scout.db")
		s := openStoreState(t, path)
		seedStoredInputs(t, s)
		corruptLiveMemoRow(t, path)
		if _, err := s.Load(t.Context()); !errors.Is(err, bolttable.ErrCorrupt) {
			t.Fatalf("Load over a corrupt memo row = %v, want ErrCorrupt", err)
		}
		before := storeChanges(t, s)
		var st State
		if err := s.Save(t.Context(), &st); !errors.Is(err, ErrSaveRefused) {
			t.Errorf("Save after a failed Load = %v, want ErrSaveRefused", err)
		}
		if after := storeChanges(t, s); after != before {
			t.Errorf("the refused Save recorded %d changes, want none", after-before)
		}
		if items := libraryRows(t, s); len(items) != 1 {
			t.Errorf("stored library = %+v, want the seeded item", items)
		}
	})
}

func TestStoreStateAfterACorruptRowAtOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seadex-scout.db")
	s := openStoreState(t, path)
	seedStoredInputs(t, s)
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	corruptMemoRow(t, path, 154587)
	s = openStoreState(t, path)

	st, err := s.Load(t.Context())
	if err != nil {
		t.Fatalf("Load after Open reset the inputs = %v, want nil", err)
	}
	if len(st.Library.Items) != 0 || len(st.Mapping.Records) != 0 || len(st.Memo.Entries) != 0 {
		t.Errorf("Load = %+v, want the empty inputs of a reset namespace", st)
	}
	st.Library.Items = []library.Item{{Arr: library.ArrSonarr, ArrID: 8, Title: "Bebop"}}
	if err := s.Save(t.Context(), &st); err != nil {
		t.Fatalf("Save after the reset = %v, want nil", err)
	}
	if items := libraryRows(t, s); len(items) != 1 || items[0].ArrID != 8 {
		t.Errorf("stored library = %+v, want only the item saved after the reset", items)
	}
}

// TestKeptFromIsTheJudgingRunsFinish publishes a judged copy, finishes the
// run that judged it, then keeps the copy in a later publish:
// a kept row carries the finish time of the run that judged its body, read
// from runs_latest; before any stored finish it is the keeping publish's
// time, so it is never unset.
func TestKeptFromIsTheJudgingRunsFinish(t *testing.T) {
	k := view.Key{Arr: library.ArrSonarr, AniListID: 1}
	judged := view.Copy{Shape: view.ShapeJudged, Title: "Frieren", Item: 7, Judged: view.Judged{Verdict: "have_best", Action: "none_at_best"}}
	judgedAt := time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)
	finishedAt := judgedAt.Add(20 * time.Minute)
	keptAt := judgedAt.Add(24 * time.Hour)
	var runID uint64
	publish := func(t *testing.T, s *StoreState, j *Judgement, finish bool) {
		t.Helper()
		err := s.db.Write(t.Context(), OpPublish, func(tx *store.Tx) error {
			if err := writeJudgementAt(tx, s, j); err != nil || !finish {
				return err
			}
			runID++
			rec := passes.Record{
				Queued: judgedAt, Started: judgedAt, Kind: passes.KindFull, Trigger: passes.SourceTimer,
				Phase: passes.PhaseStarted, ID: runID,
			}
			if err := s.t.Runs.Begin(tx, &rec); err != nil {
				return err
			}
			rec.Finish = passes.Finish{At: finishedAt, Result: passes.ResultOK}
			_, err := s.t.Runs.Finish(tx, &rec)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	keptFrom := func(t *testing.T, s *StoreState) view.Copy {
		t.Helper()
		var c view.Copy
		err := s.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) { c, _, err = s.t.View.Get(r, k); return err })
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	for name, tc := range map[string]struct {
		want     time.Time
		finished bool
	}{
		"after the judging run's finish": {finished: true, want: finishedAt},
		"before any stored finish":       {finished: false, want: keptAt},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStoreState(t)
			publish(t, s, &Judgement{Now: judgedAt, Copies: map[view.Key]view.Copy{k: judged}}, tc.finished)
			publish(t, s, &Judgement{Now: keptAt, Kept: map[view.Key]string{k: KeptAniListFailed}}, false)
			c := keptFrom(t, s)
			if c.Shape != view.ShapeKept || c.KeptReason != KeptAniListFailed || !c.KeptFrom.Equal(tc.want) {
				t.Errorf("copy = shape %q, reason %q, kept_from %v; want kept %s from %v", c.Shape, c.KeptReason, c.KeptFrom, KeptAniListFailed, tc.want)
			}
		})
	}
}
