package triage_test

import (
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
)

type gateCall struct {
	at time.Time
	k  view.Key
}

// recordGate binds f's triage to a Gate that records its calls.
func recordGate(f *fixture) *[]gateCall {
	var calls []gateCall
	f.tr.Bind(triage.Hooks{Gate: func(_ *store.Tx, k view.Key, at time.Time) error {
		calls = append(calls, gateCall{k: k, at: at})
		return nil
	}})
	return &calls
}

func TestDismissalsCallGate(t *testing.T) {
	later := now.Add(time.Hour)
	t.Run("a dismissal hands Gate its copy at the dismissal's time", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("better_release", keyA))
		calls := recordGate(f)
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Dismiss(tx, frie, keyA, later) })
		if want := []gateCall{{k: frie, at: later}}; !slices.Equal(*calls, want) {
			t.Errorf("Gate calls = %+v, want %+v", *calls, want)
		}
	})
	t.Run("a repeated dismissal writes nothing and calls no Gate", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("better_release", keyA))
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Dismiss(tx, frie, keyA, now) })
		calls := recordGate(f)
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Dismiss(tx, frie, keyA, later) })
		if len(*calls) != 0 {
			t.Errorf("Gate calls = %+v, want none", *calls)
		}
	})
	t.Run("a refused dismissal calls no Gate", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("better_release", keyA))
		calls := recordGate(f)
		if err := f.write(t, func(tx *store.Tx) error { return f.tr.Dismiss(tx, frie, keyB, later) }); err == nil {
			t.Fatal("Dismiss with a stale release_key committed")
		}
		if len(*calls) != 0 {
			t.Errorf("Gate calls = %+v, want none", *calls)
		}
	})
	t.Run("Show again hands Gate its copy at its time", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("better_release", keyA))
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Dismiss(tx, frie, keyA, now) })
		calls := recordGate(f)
		f.mustWrite(t, func(tx *store.Tx) error { _, err := f.tr.ShowAgain(tx, frie, later); return err })
		if want := []gateCall{{k: frie, at: later}}; !slices.Equal(*calls, want) {
			t.Errorf("Gate calls = %+v, want %+v", *calls, want)
		}
	})
	t.Run("Show again with no dismissal calls no Gate", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("better_release", keyA))
		calls := recordGate(f)
		f.mustWrite(t, func(tx *store.Tx) error { _, err := f.tr.ShowAgain(tx, frie, later); return err })
		if len(*calls) != 0 {
			t.Errorf("Gate calls = %+v, want none", *calls)
		}
	})
	t.Run("the bulk commands call Gate once per written copy", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("better_release", keyA))
		calls := recordGate(f)
		cmd := f.tr.Commands(f.st, func() time.Time { return later })
		if _, err := cmd.DismissAll(t.Context(), []triage.BulkItem{{Key: frie, ReleaseKey: keyA}}); err != nil {
			t.Fatal(err)
		}
		if _, err := cmd.ShowAgainAll(t.Context(), []view.Key{frie}); err != nil {
			t.Fatal(err)
		}
		if want := []gateCall{{k: frie, at: later}, {k: frie, at: later}}; !slices.Equal(*calls, want) {
			t.Errorf("Gate calls = %+v, want %+v", *calls, want)
		}
	})
}
