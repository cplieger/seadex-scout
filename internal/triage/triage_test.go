package triage_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
)

var opTest = store.Op{Name: "test.triage"}

type fixture struct {
	st *store.Store
	v  *view.Tables
	tr *triage.Tables
}

func openStore(t *testing.T) *fixture {
	t.Helper()
	v := &view.Tables{}
	return &fixture{st: storetest.Open(t), v: v, tr: triage.New(v)}
}

func (f *fixture) write(t *testing.T, fn func(tx *store.Tx) error) error {
	t.Helper()
	return f.st.Write(t.Context(), opTest, fn)
}

func (f *fixture) mustWrite(t *testing.T, fn func(tx *store.Tx) error) {
	t.Helper()
	storetest.Write(t, f.st, fn)
}

// publish writes c as k's copy, with no triage call, as every copy writer
// does.
func (f *fixture) publish(t *testing.T, k view.Key, c view.Copy) {
	t.Helper()
	f.mustWrite(t, func(tx *store.Tx) error {
		_, err := f.v.Put(tx, k, &c, view.PutOptions{Now: now})
		return err
	})
}

// dismissals reads every dismissal the reader returns.
func (f *fixture) dismissals(t *testing.T) map[view.Key]triage.Dismissal {
	t.Helper()
	var out map[view.Key]triage.Dismissal
	storetest.Read(t, f.st, func(r *store.ReadTx) (err error) {
		out, err = f.tr.Dismissals(r)
		return err
	})
	return out
}

func (f *fixture) dismissal(t *testing.T, k view.Key) (triage.Dismissal, bool) {
	t.Helper()
	var d triage.Dismissal
	var found bool
	storetest.Read(t, f.st, func(r *store.ReadTx) (err error) {
		d, found, err = f.tr.Dismissal(r, k)
		return err
	})
	return d, found
}

var (
	now  = time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	frie = view.Key{Arr: "sonarr", AniListID: 154587}
)

const (
	keyA = "0123456789abcdef0123456789abcdef"
	keyB = "fedcba9876543210fedcba9876543210"
)

func finding(action, key string, groups ...string) view.Copy {
	return view.Copy{Shape: view.ShapeJudged, Title: "Frieren", Item: 7, Judged: view.Judged{
		Verdict: "upgrade_available", Action: action, Finding: "f-" + key, ReleaseKey: key,
		Holds: view.Holds{Groups: groups},
	}}
}

func TestDismiss(t *testing.T) {
	t.Run("a copy holding a finding with the submitted key is dismissed", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("better_release", keyA, "SubsPlease"))
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Dismiss(tx, frie, keyA, now) })
		d, found := f.dismissal(t, frie)
		if !found {
			t.Fatal("no dismissal stored")
		}
		if d.ReleaseKey != keyA || d.Action != "better_release" || !slices.Equal(d.Groups, []string{"SubsPlease"}) || !d.At.Equal(now) {
			t.Errorf("dismissal = %+v, want key %s, action better_release, groups [SubsPlease], at %v", d, keyA, now)
		}
	})

	refusals := []struct {
		name string
		put  *view.Copy
		key  string
		want error
	}{
		{name: "no copy", key: keyA, want: triage.ErrNoCopy},
		{name: "a copy with no finding", put: new(finding("none_at_best", keyA)), key: keyA, want: triage.ErrNothingToDismiss},
		{name: "a hidden copy", put: &view.Copy{Shape: view.ShapeHidden, HiddenReason: "no_match", Item: 7}, key: keyA, want: triage.ErrNothingToDismiss},
		{name: "a key the copy no longer holds", put: new(finding("better_release", keyB)), key: keyA, want: triage.ErrFindingChanged},
	}
	for _, tc := range refusals {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			f := openStore(t)
			if tc.put != nil {
				f.publish(t, frie, *tc.put)
			}
			err := f.write(t, func(tx *store.Tx) error { return f.tr.Dismiss(tx, frie, tc.key, now) })
			if !errors.Is(err, tc.want) {
				t.Errorf("Dismiss = %v, want %v", err, tc.want)
			}
			if _, found := f.dismissal(t, frie); found {
				t.Error("a refused dismissal was stored")
			}
		})
	}

	t.Run("dismissing again with the stored key keeps the first time", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("better_release", keyA))
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Dismiss(tx, frie, keyA, now) })
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Dismiss(tx, frie, keyA, now.Add(time.Hour)) })
		d, found := f.dismissal(t, frie)
		if !found || !d.At.Equal(now) {
			t.Errorf("dismissal = %+v (found %v), want at %v", d, found, now)
		}
	})

	t.Run("Show again deletes the dismissal once", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("newer_revision", keyA))
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Dismiss(tx, frie, keyA, now) })
		var first, second bool
		f.mustWrite(t, func(tx *store.Tx) (err error) { first, err = f.tr.ShowAgain(tx, frie, time.Now()); return err })
		f.mustWrite(t, func(tx *store.Tx) (err error) { second, err = f.tr.ShowAgain(tx, frie, time.Now()); return err })
		if !first || second {
			t.Errorf("ShowAgain reported %v then %v, want true then false", first, second)
		}
		if _, found := f.dismissal(t, frie); found {
			t.Error("the dismissal is still stored")
		}
	})
}

// holdNone is a publish that keeps no copy it did not judge.
func holdNone(view.Key) bool { return false }

func TestDismissalStands(t *testing.T) {
	cases := []struct {
		next  view.Copy
		name  string
		gone  bool
		stand bool
	}{
		{name: "SeaDex recommends another release", next: finding("better_release", keyB)},
		{name: "the copy now holds what SeaDex recommends", next: finding("none_at_best", keyA)},
		{name: "the copy became hidden", next: view.Copy{Shape: view.ShapeHidden, HiddenReason: "no_match", Item: 7}},
		{name: "the copy was deleted", gone: true},
		{name: "only the action code changed", next: finding("newer_revision", keyA), stand: true},
		{name: "only the held group changed", next: finding("better_release", keyA, "Erai-raws"), stand: true},
		{name: "the copy is kept", next: kept(finding("better_release", keyA)), stand: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := openStore(t)
			f.publish(t, frie, finding("better_release", keyA, "SubsPlease"))
			f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Dismiss(tx, frie, keyA, now) })
			if tc.gone {
				f.mustWrite(t, func(tx *store.Tx) error { _, err := f.v.Delete(tx, frie); return err })
			} else {
				f.publish(t, frie, tc.next)
			}
			if _, found := f.dismissal(t, frie); found != tc.stand {
				t.Errorf("Dismissal found = %v, want %v", found, tc.stand)
			}
			if _, found := f.dismissals(t)[frie]; found != tc.stand {
				t.Errorf("Dismissals lists it = %v, want %v", found, tc.stand)
			}
			f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Sweep(tx, holdNone) })
			f.publish(t, frie, finding("better_release", keyA, "SubsPlease"))
			if _, found := f.dismissal(t, frie); found != tc.stand {
				t.Errorf("after Sweep and the first copy put back, the row stands = %v, want %v", found, tc.stand)
			}
		})
	}

	t.Run("an arr the full check skipped keeps its dismissals", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("better_release", keyA))
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Dismiss(tx, frie, keyA, now) })
		f.mustWrite(t, func(tx *store.Tx) error { _, err := f.v.Delete(tx, frie); return err })
		held := func(k view.Key) bool { return k.Arr == frie.Arr }
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Sweep(tx, held) })
		f.publish(t, frie, finding("better_release", keyA))
		if _, found := f.dismissal(t, frie); !found {
			t.Error("the dismissal of a held absent copy was swept")
		}
	})

	t.Run("a held copy whose finding changed is swept", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("better_release", keyA))
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Dismiss(tx, frie, keyA, now) })
		f.publish(t, frie, finding("better_release", keyB))
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Sweep(tx, func(view.Key) bool { return true }) })
		f.publish(t, frie, finding("better_release", keyA))
		if _, found := f.dismissal(t, frie); found {
			t.Error("a present copy's ended dismissal survived the sweep")
		}
	})

	t.Run("an ended row stands again until a sweep deletes it", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("better_release", keyA))
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Dismiss(tx, frie, keyA, now) })
		f.publish(t, frie, finding("better_release", keyB))
		f.publish(t, frie, finding("better_release", keyA))
		if _, found := f.dismissal(t, frie); !found {
			t.Error("with no sweep between, the row under the same release_key does not stand")
		}
	})

	t.Run("Show again of an ended row deletes it and reports none", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("better_release", keyA))
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Dismiss(tx, frie, keyA, now) })
		f.publish(t, frie, finding("better_release", keyB))
		var gone bool
		f.mustWrite(t, func(tx *store.Tx) (err error) { gone, err = f.tr.ShowAgain(tx, frie, now); return err })
		f.publish(t, frie, finding("better_release", keyA))
		if _, found := f.dismissal(t, frie); gone || found {
			t.Errorf("ShowAgain of an ended row = %v, row kept %v; want false and deleted", gone, found)
		}
	})
}

func kept(c view.Copy) view.Copy {
	c.Shape, c.KeptReason, c.KeptFrom = view.ShapeKept, "anilist_failed", now
	return c
}

func TestSeenMark(t *testing.T) {
	const owner = "u1"
	// stamp commits n transactions that each take a seq, so the head is n.
	stamp := func(t *testing.T, f *fixture, n int) {
		t.Helper()
		for range n {
			f.mustWrite(t, func(tx *store.Tx) error { _, err := tx.Seq(); return err })
		}
	}
	seen := func(t *testing.T, f *fixture) triage.Mark {
		t.Helper()
		var m triage.Mark
		var found bool
		storetest.Read(t, f.st, func(r *store.ReadTx) (err error) { m, found, err = f.tr.Seen(r, owner); return err })
		if !found {
			t.Fatal("no seen mark stored")
		}
		return m
	}
	later := now.Add(time.Hour)
	// start is a mark at the head, set at now.
	start := func(t *testing.T, f *fixture) {
		t.Helper()
		f.mustWrite(t, func(tx *store.Tx) error {
			_, err := tx.Exec("insert into seen (user_id, seq, at, prev_seq, prev_at) select ?, seq, ?, 0, 0 from meta", owner, store.MillisOf(now))
			return err
		})
	}

	anna := triage.Visitor{ID: owner, Since: now}
	// changed is a copy that got its state at at, under the next sequence value.
	changed := func(t *testing.T, f *fixture, id int, at time.Time) {
		t.Helper()
		f.mustWrite(t, func(tx *store.Tx) error {
			_, err := f.v.Put(tx, view.Key{Arr: "sonarr", AniListID: id}, &view.Copy{Shape: view.ShapeHidden, HiddenReason: "filtered", Title: "One Piece"}, view.PutOptions{Now: at})
			return err
		})
	}

	t.Run("somebody new starts where the app stood when they were made", func(t *testing.T) {
		f := openStore(t)
		changed(t, f, 1, now.Add(-time.Hour))
		changed(t, f, 2, later)
		var m triage.Mark
		storetest.Read(t, f.st, func(r *store.ReadTx) (err error) { m, err = f.tr.Visit(r, anna); return err })
		if m.Seq != 1 || !m.At.Equal(now) {
			t.Errorf("mark = %+v, want seq 1 at %v: the copy that changed since reads as new", m, now)
		}
		if n := storetest.Count(t, f.st, "seen", ""); n != 0 {
			t.Errorf("a read stored %d marks", n)
		}
	})

	t.Run("the first mark of all is undone to where they started", func(t *testing.T) {
		f := openStore(t)
		changed(t, f, 1, now.Add(-time.Hour))
		changed(t, f, 2, later)
		f.mustWrite(t, func(tx *store.Tx) error { _, err := f.tr.MarkSeen(tx, anna, 2, later); return err })
		var got triage.Mark
		f.mustWrite(t, func(tx *store.Tx) (err error) { got, err = f.tr.UndoSeen(tx, owner, 2); return err })
		if got.Seq != 1 || !got.At.Equal(now) {
			t.Errorf("UndoSeen = %+v, want seq 1 at %v", got, now)
		}
	})

	t.Run("a cursor above the head stores the head", func(t *testing.T) {
		f := openStore(t)
		start(t, f)
		stamp(t, f, 6)
		var got triage.Mark
		f.mustWrite(t, func(tx *store.Tx) (err error) { got, err = f.tr.MarkSeen(tx, anna, 40, later); return err })
		if got.Seq != 6 || seen(t, f).Seq != 6 {
			t.Errorf("MarkSeen(40) at head 6 answered %+v, stored %+v; want seq 6", got, seen(t, f))
		}
	})

	t.Run("an older cursor never moves the mark back", func(t *testing.T) {
		f := openStore(t)
		stamp(t, f, 6)
		start(t, f)
		var got triage.Mark
		f.mustWrite(t, func(tx *store.Tx) (err error) { got, err = f.tr.MarkSeen(tx, anna, 3, later); return err })
		if got.Seq != 6 || !got.At.Equal(now) {
			t.Errorf("MarkSeen(3) over mark 6 answered %+v, want the stored seq 6 at %v", got, now)
		}
	})

	t.Run("Undo restores the replaced mark once", func(t *testing.T) {
		f := openStore(t)
		stamp(t, f, 2)
		start(t, f)
		stamp(t, f, 5)
		f.mustWrite(t, func(tx *store.Tx) error { _, err := f.tr.MarkSeen(tx, anna, 7, later); return err })
		var got triage.Mark
		f.mustWrite(t, func(tx *store.Tx) (err error) { got, err = f.tr.UndoSeen(tx, owner, 7); return err })
		if got.Seq != 2 || !got.At.Equal(now) || seen(t, f).Seq != 2 {
			t.Errorf("UndoSeen(7) answered %+v, want seq 2 at %v", got, now)
		}
		err := f.write(t, func(tx *store.Tx) error { _, err := f.tr.UndoSeen(tx, owner, 2); return err })
		if !errors.Is(err, triage.ErrStaleVersion) {
			t.Errorf("a second Undo = %v, want ErrStaleVersion", err)
		}
		if seen(t, f).Seq != 2 {
			t.Errorf("the refused Undo moved the mark to %d", seen(t, f).Seq)
		}
	})

	t.Run("Undo after another tab marked is refused", func(t *testing.T) {
		f := openStore(t)
		start(t, f)
		stamp(t, f, 9)
		f.mustWrite(t, func(tx *store.Tx) error { _, err := f.tr.MarkSeen(tx, anna, 5, later); return err })
		f.mustWrite(t, func(tx *store.Tx) error { _, err := f.tr.MarkSeen(tx, anna, 8, later); return err })
		err := f.write(t, func(tx *store.Tx) error { _, err := f.tr.UndoSeen(tx, owner, 5); return err })
		if !errors.Is(err, triage.ErrStaleVersion) {
			t.Errorf("Undo of a replaced mark = %v, want ErrStaleVersion", err)
		}
		if m := seen(t, f); m.Seq != 8 {
			t.Errorf("mark = %d, want 8", m.Seq)
		}
	})
}
