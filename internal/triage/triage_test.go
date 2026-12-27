package triage_test

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
)

var opTest = store.Op{Name: "test.triage", Kind: store.KindAction}

type fixture struct {
	st *store.Store
	v  *view.Tables
	tr *triage.Tables
}

func openStore(t *testing.T) *fixture {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	v, err := view.Declare(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	tr, err := triage.Declare(s, v)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "seadex-scout.db"), s, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &fixture{st: st, v: v, tr: tr}
}

func (f *fixture) write(t *testing.T, fn func(tx *store.Tx) error) error {
	t.Helper()
	return f.st.Write(t.Context(), opTest, fn)
}

func (f *fixture) mustWrite(t *testing.T, fn func(tx *store.Tx) error) {
	t.Helper()
	if err := f.write(t, fn); err != nil {
		t.Fatal(err)
	}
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
	err := f.st.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		out, err = f.tr.Dismissals(r)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *fixture) dismissal(t *testing.T, k view.Key) (triage.Dismissal, bool) {
	t.Helper()
	var d triage.Dismissal
	var found bool
	err := f.st.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		d, found, err = f.tr.Dismissal(r, k)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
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
		if err := f.st.View(t.Context(), func(r *bolttable.ReadTx) (err error) { m, found, err = f.tr.Seen(r, owner); return err }); err != nil {
			t.Fatal(err)
		}
		if !found {
			t.Fatal("no seen mark stored")
		}
		return m
	}
	later := now.Add(time.Hour)

	t.Run("a new account's mark is the head at its creation", func(t *testing.T) {
		f := openStore(t)
		stamp(t, f, 4)
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.InitSeen(tx, owner, now) })
		if m := seen(t, f); m.Seq != 4 || !m.At.Equal(now) {
			t.Errorf("mark = %+v, want seq 4 at %v", m, now)
		}
	})

	t.Run("a mark the owner set before the creation's write stays", func(t *testing.T) {
		f := openStore(t)
		stamp(t, f, 3)
		f.mustWrite(t, func(tx *store.Tx) error { _, err := f.tr.MarkSeen(tx, owner, 2, later); return err })
		stamp(t, f, 5)
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.InitSeen(tx, owner, now) })
		if m := seen(t, f); m.Seq != 2 || !m.At.Equal(later) {
			t.Errorf("mark = %+v, want the owner's seq 2 at %v", m, later)
		}
	})

	t.Run("a cursor above the head stores the head", func(t *testing.T) {
		f := openStore(t)
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.InitSeen(tx, owner, now) })
		stamp(t, f, 6)
		var got triage.Mark
		f.mustWrite(t, func(tx *store.Tx) (err error) { got, err = f.tr.MarkSeen(tx, owner, 40, later); return err })
		if got.Seq != 6 || seen(t, f).Seq != 6 {
			t.Errorf("MarkSeen(40) at head 6 answered %+v, stored %+v; want seq 6", got, seen(t, f))
		}
	})

	t.Run("an older cursor never moves the mark back", func(t *testing.T) {
		f := openStore(t)
		stamp(t, f, 6)
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.InitSeen(tx, owner, now) })
		var got triage.Mark
		f.mustWrite(t, func(tx *store.Tx) (err error) { got, err = f.tr.MarkSeen(tx, owner, 3, later); return err })
		if got.Seq != 6 || !got.At.Equal(now) {
			t.Errorf("MarkSeen(3) over mark 6 answered %+v, want the stored seq 6 at %v", got, now)
		}
	})

	t.Run("Undo restores the replaced mark once", func(t *testing.T) {
		f := openStore(t)
		stamp(t, f, 2)
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.InitSeen(tx, owner, now) })
		stamp(t, f, 5)
		f.mustWrite(t, func(tx *store.Tx) error { _, err := f.tr.MarkSeen(tx, owner, 7, later); return err })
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
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.InitSeen(tx, owner, now) })
		stamp(t, f, 9)
		f.mustWrite(t, func(tx *store.Tx) error { _, err := f.tr.MarkSeen(tx, owner, 5, later); return err })
		f.mustWrite(t, func(tx *store.Tx) error { _, err := f.tr.MarkSeen(tx, owner, 8, later); return err })
		err := f.write(t, func(tx *store.Tx) error { _, err := f.tr.UndoSeen(tx, owner, 5); return err })
		if !errors.Is(err, triage.ErrStaleVersion) {
			t.Errorf("Undo of a replaced mark = %v, want ErrStaleVersion", err)
		}
		if m := seen(t, f); m.Seq != 8 {
			t.Errorf("mark = %d, want 8", m.Seq)
		}
	})
}
