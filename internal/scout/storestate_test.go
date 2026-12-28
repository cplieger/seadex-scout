package scout

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/sqlitestore"
	sqltest "github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
)

func TestStoreStateSaveWritesTheArrTagLists(t *testing.T) {
	s := newStoreState(t)
	tagsOf := func(t *testing.T) []string {
		t.Helper()
		var labels []string
		storetest.Read(t, s.db, func(r *store.ReadTx) (err error) {
			labels, _, err = s.t.Inputs.LibraryTags(r, library.ArrSonarr)
			return err
		})
		return labels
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
	storetest.Read(t, s.db, func(r *store.ReadTx) error {
		for _, arr := range []string{library.ArrRadarr, library.ArrSonarr} {
			got, err := s.t.Inputs.Library(r, arr)
			if err != nil {
				return err
			}
			items = append(items, got...)
		}
		return nil
	})
	return items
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
		before := storetest.Rev(t, s.db)
		var st State
		if err := s.Save(t.Context(), &st); !errors.Is(err, ErrSaveRefused) {
			t.Errorf("Save after a cancelled Load = %v, want ErrSaveRefused", err)
		}
		if after := storetest.Rev(t, s.db); after != before {
			t.Errorf("the refused Save changed the store: rev %d, want %d", after, before)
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

	t.Run("a load that meets damage", func(t *testing.T) {
		var db *sqlitestore.DB
		s := newStoreState(t, storetest.File(&db))
		seedStoredInputs(t, s)
		before := storetest.Rev(t, s.db)
		undo := sqltest.FailReads(t, db, store.ErrDamaged)
		if _, err := s.Load(t.Context()); !errors.Is(err, store.ErrDamaged) {
			t.Fatalf("Load over a damaged file = %v, want ErrDamaged", err)
		}
		undo()
		var st State
		if err := s.Save(t.Context(), &st); !errors.Is(err, ErrSaveRefused) {
			t.Errorf("Save after a failed Load = %v, want ErrSaveRefused", err)
		}
		if after := storetest.Rev(t, s.db); after != before {
			t.Errorf("the refused Save moved the store from rev %d to %d", before, after)
		}
		if items := libraryRows(t, s); len(items) != 1 {
			t.Errorf("stored library = %+v, want the seeded item", items)
		}
	})
}

// TestKeptFromIsTheJudgingRunsFinish publishes a judged copy, finishes the
// run that judged it, then keeps the copy in a later publish:
// a kept row carries the finish time of the run that judged its body, the
// newest finished one; before any stored finish it is the keeping publish's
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
		storetest.Read(t, s.db, func(r *store.ReadTx) (err error) { c, _, err = s.t.View.Get(r, k); return err })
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
