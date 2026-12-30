package overrides_test

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

var t0 = time.Date(2026, 11, 8, 14, 0, 0, 0, time.UTC)

type fixture struct {
	st       *store.Store
	ov       *overrides.Tables
	rejudged int
}

func openOverrides(t testing.TB) *fixture {
	t.Helper()
	f := &fixture{st: storetest.Open(t), ov: &overrides.Tables{}}
	f.ov.Bind(overrides.Hooks{Rejudge: func(tx *store.Tx) (overrides.Rejudged, error) {
		f.rejudged++
		seq, err := tx.Seq()
		return overrides.Rejudged{Changed: 1, Seq: seq}, err
	}})
	return f
}

func (f *fixture) save(t *testing.T, id int, body string, loaded uint64, now time.Time) (overrides.Saved, error) {
	t.Helper()
	return f.send(t, id, body, store.Against{Tag: f.tagAt(t, id, loaded)}, now)
}

// send saves body over the state against names.
func (f *fixture) send(t *testing.T, id int, body string, against store.Against, now time.Time) (overrides.Saved, error) {
	t.Helper()
	var saved overrides.Saved
	err := f.st.Write(t.Context(), overrides.OpSave, func(tx *store.Tx) error {
		var err error
		saved, err = f.ov.Apply(tx, &overrides.Save{AniListID: id, Body: []byte(body), Against: against, Now: now})
		return err
	})
	return saved, err
}

// tagAt is id's tag while version is its newest, else one no state has.
func (f *fixture) tagAt(t *testing.T, id int, version uint64) (tag string) {
	t.Helper()
	if o, _ := f.get(t, id); o.Version != version {
		return "another state"
	}
	storetest.Read(t, f.st, func(r *store.ReadTx) (err error) {
		tag, err = f.ov.Tag(r, id)
		return err
	})
	return tag
}

func (f *fixture) remove(t *testing.T, id int, loaded uint64) (overrides.Rejudged, error) {
	t.Helper()
	var rj overrides.Rejudged
	tag := f.tagAt(t, id, loaded)
	err := f.st.Write(t.Context(), overrides.OpRemove, func(tx *store.Tx) error {
		var err error
		rj, err = f.ov.Remove(tx, id, tag)
		return err
	})
	return rj, err
}

func (f *fixture) get(t *testing.T, id int) (overrides.Override, bool) {
	t.Helper()
	var o overrides.Override
	var found bool
	storetest.Read(t, f.st, func(r *store.ReadTx) (err error) {
		o, found, err = f.ov.Get(r, id)
		return err
	})
	return o, found
}

const bebop = `{"anilist_id":1,"tvdb_id":76885,"season_kind":"present","season_tvdb":1}`

func TestApply(t *testing.T) {
	t.Run("a new override is written at version 1 and re-judges its entry", func(t *testing.T) {
		f := openOverrides(t)
		saved, err := f.save(t, 1, bebop, 0, t0)
		if err != nil {
			t.Fatal(err)
		}
		if saved.Version != 1 || !saved.SavedAt.Equal(t0) || saved.Rejudged.Changed != 1 || saved.Rejudged.Seq == 0 {
			t.Errorf("Saved = %+v", saved)
		}
		if f.rejudged != 1 {
			t.Errorf("re-judged %d times, want once", f.rejudged)
		}
		o, found := f.get(t, 1)
		want := mapping.Record{AniListID: 1, TvdbID: 76885, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1}
		if !found || !reflect.DeepEqual(o.Record, want) || o.Version != 1 {
			t.Errorf("Get = %+v, %v, want %+v at version 1", o, found, want)
		}
	})

	t.Run("a second save raises the version", func(t *testing.T) {
		f := openOverrides(t)
		if _, err := f.save(t, 1, bebop, 0, t0); err != nil {
			t.Fatal(err)
		}
		saved, err := f.save(t, 1, `{"anilist_id":1,"tmdb_movies":[30, 10]}`, 1, t0.Add(time.Minute))
		if err != nil || saved.Version != 2 {
			t.Fatalf("second save = %+v, %v", saved, err)
		}
		if o, _ := f.get(t, 1); !slices.Equal(o.Record.TmdbMovies, []int{10, 30}) || o.Record.TvdbID != 0 {
			t.Errorf("Get = %+v, want the second record wholesale", o)
		}
	})

	t.Run("a save loaded at a replaced version is stale", func(t *testing.T) {
		f := openOverrides(t)
		if _, err := f.save(t, 1, bebop, 0, t0); err != nil {
			t.Fatal(err)
		}
		_, err := f.save(t, 1, bebop, 0, t0.Add(time.Minute))
		stale, ok := errors.AsType[*overrides.StaleError](err)
		if !ok || !errors.Is(err, overrides.ErrStaleVersion) || !stale.SavedAt.Equal(t0) {
			t.Errorf("Apply = %v, want a *StaleError with the stored save's time", err)
		}
		if f.rejudged != 1 {
			t.Errorf("a refused save re-judged: %d re-judges, want the first save's one", f.rejudged)
		}
	})

	t.Run("a refusal of ParseOverride answers its field error", func(t *testing.T) {
		f := openOverrides(t)
		_, err := f.save(t, 5, `{"anilist_id":5,"type":"TV","tvdb_id":10}`, 0, t0)
		oe, ok := errors.AsType[*mapping.OverrideError](err)
		if !ok || !errors.Is(err, overrides.ErrInvalid) || oe.Field != "type" || oe.Code != errcode.FieldUnknown {
			t.Errorf("Apply = %v, want ErrInvalid carrying the refusal of the record", err)
		}
		if _, found := f.get(t, 5); found {
			t.Error("a refused save wrote its override")
		}
	})

	t.Run("a body naming another AniList id is refused", func(t *testing.T) {
		f := openOverrides(t)
		_, err := f.save(t, 2, bebop, 0, t0)
		oe, ok := errors.AsType[*mapping.OverrideError](err)
		if !ok || !errors.Is(err, overrides.ErrInvalid) || oe.Field != "anilist_id" {
			t.Errorf("Apply = %v, want ErrInvalid on anilist_id", err)
		}
	})
}

// TestASaveSentAgain: a client that got no answer sends its save again. It
// runs once, and one that was undone since does not come back.
func TestASaveSentAgain(t *testing.T) {
	f := openOverrides(t)
	add := store.Against{Tag: store.Unsaved, Attempt: "one"}
	first, err := f.send(t, 1, bebop, add, t0)
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.send(t, 1, bebop, add, t0.Add(time.Second))
	if err != nil || again.Version != 1 || again.Tag != first.Tag || !again.SavedAt.Equal(t0) || again.Rejudged != nil || f.rejudged != 1 {
		t.Errorf("the second sending = %+v, %v after %d re-judges, want the first save's answer and one", again, err, f.rejudged)
	}
	if _, err := f.send(t, 1, bebop, store.Against{Tag: store.Unsaved, Attempt: "two"}, t0); !errors.Is(err, overrides.ErrStaleVersion) {
		t.Errorf("somebody else's save over the state before = %v, want stale", err)
	}
	if _, err := f.remove(t, 1, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := f.send(t, 1, bebop, add, t0.Add(time.Minute)); !errors.Is(err, overrides.ErrStaleVersion) {
		t.Errorf("the add sent again after its removal = %v, want stale", err)
	}
	if _, found := f.get(t, 1); found {
		t.Error("the removed override came back")
	}
	if _, err := f.save(t, 1, bebop, 0, t0.Add(time.Hour)); err != nil {
		t.Errorf("a new override after the removal: %v", err)
	}
}

func TestRemove(t *testing.T) {
	t.Run("removing re-judges the entry and leaves no row", func(t *testing.T) {
		f := openOverrides(t)
		if _, err := f.save(t, 1, bebop, 0, t0); err != nil {
			t.Fatal(err)
		}
		if _, err := f.remove(t, 1, 1); err != nil {
			t.Fatal(err)
		}
		if _, found := f.get(t, 1); found {
			t.Error("the override survived its removal")
		}
		if f.rejudged != 2 {
			t.Errorf("re-judged %d times, want twice", f.rejudged)
		}
	})

	t.Run("removing at a replaced version is stale", func(t *testing.T) {
		f := openOverrides(t)
		if _, err := f.save(t, 1, bebop, 0, t0); err != nil {
			t.Fatal(err)
		}
		if _, err := f.remove(t, 1, 2); !errors.Is(err, overrides.ErrStaleVersion) {
			t.Errorf("Remove = %v, want ErrStaleVersion", err)
		}
	})

	t.Run("removing an absent override is refused", func(t *testing.T) {
		f := openOverrides(t)
		if _, err := f.remove(t, 9, 1); !errors.Is(err, overrides.ErrNoOverride) {
			t.Errorf("Remove = %v, want ErrNoOverride", err)
		}
	})
}

func TestRecords(t *testing.T) {
	f := openOverrides(t)
	for _, body := range []string{`{"anilist_id":30,"tmdb_movies":[1]}`, bebop} {
		rec, err := mapping.ParseOverride([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.save(t, rec.AniListID, body, 0, t0); err != nil {
			t.Fatal(err)
		}
	}
	var got []mapping.Record
	storetest.Read(t, f.st, func(r *store.ReadTx) (err error) {
		got, err = f.ov.Records(r)
		return err
	})
	ids := make([]int, 0, len(got))
	for _, r := range got {
		ids = append(ids, r.AniListID)
	}
	if !slices.Equal(ids, []int{1, 30}) {
		t.Errorf("Records ids = %v, want [1 30]", ids)
	}
}

// TestStoredRecordKeepsEveryField saves a record with every mapping.Record
// field set and reads it back whole, so a field Record gains that the
// stored row drops fails here.
func TestStoredRecordKeepsEveryField(t *testing.T) {
	want := mapping.Record{AniListID: 7}
	v := reflect.ValueOf(&want).Elem()
	for i := range v.NumField() {
		switch fv := v.Field(i); {
		case v.Type().Field(i).Name == "AniListID":
		case fv.Type() == reflect.TypeFor[mapping.SeasonKind]():
			fv.Set(reflect.ValueOf(mapping.SeasonPresent))
		case fv.Kind() == reflect.Int:
			fv.SetInt(int64(i + 2))
		case fv.Kind() == reflect.Slice && fv.Type().Elem().Kind() == reflect.Int:
			fv.Set(reflect.ValueOf([]int{i + 2}))
		default:
			t.Fatalf("mapping.Record field %s has a type this test cannot fill; extend it", v.Type().Field(i).Name)
		}
	}
	f := openOverrides(t)
	if _, err := f.save(t, 7, string(mapping.RenderOverride(&want)), 0, t0); err != nil {
		t.Fatal(err)
	}
	got, found := f.get(t, 7)
	if !found || !reflect.DeepEqual(got.Record, want) {
		t.Errorf("stored record = %+v (found %t), want every field kept: %+v", got.Record, found, want)
	}
}

func TestSetVersion(t *testing.T) {
	f := openOverrides(t)
	version := func() uint64 {
		t.Helper()
		var v uint64
		storetest.Read(t, f.st, func(r *store.ReadTx) (err error) {
			v, err = f.ov.SetVersion(r)
			return err
		})
		return v
	}
	if v := version(); v != 0 {
		t.Fatalf("SetVersion before any save = %d, want 0", v)
	}
	if _, err := f.save(t, 1, bebop, 0, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.save(t, 30, `{"anilist_id":30,"tmdb_movies":[1]}`, 0, t0); err != nil {
		t.Fatal(err)
	}
	if v := version(); v != 2 {
		t.Errorf("SetVersion after two saves = %d, want 2", v)
	}
	if _, err := f.remove(t, 30, 1); err != nil {
		t.Fatal(err)
	}
	if v := version(); v != 3 {
		t.Errorf("SetVersion after a removal = %d, want 3: a removal changes the set", v)
	}
	if _, found := f.get(t, 0); found {
		t.Error("Get(0) found an override")
	}
}
