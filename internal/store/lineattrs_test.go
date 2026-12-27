package store_test

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/store"
)

func TestQueuedLinesCarryActorAndRun(t *testing.T) {
	op := store.Op{Name: "test.small", Kind: store.KindAction}
	write := func(t *testing.T, ctx context.Context) *capture.Recorder {
		t.Helper()
		rec := capture.Default(t)
		p := newPolicySchema(t, 1, 1, false)
		st, err := store.Open(filepath.Join(t.TempDir(), "s.db"), p.s, store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer closeStore(t, st)
		err = st.Write(ctx, op, func(tx *store.Tx) error {
			tx.Line(slog.LevelInfo, "committed line", "k", "v")
			return p.derived.Put(tx.Tx, 1, &anyRow{N: 1})
		})
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}

	t.Run("a write for an actor in a run names both", func(t *testing.T) {
		rec := write(t, store.WithActor(store.WithRun(t.Context(), 7), "owner"))
		if got, _ := rec.AttrValueExact("committed line", "actor"); got != "owner" {
			t.Errorf("actor = %q, want owner", got)
		}
		if got, _ := rec.AttrValueExact("committed line", "run_id"); got != "7" {
			t.Errorf("run_id = %q, want 7", got)
		}
		if got, _ := rec.AttrValueExact("committed line", "k"); got != "v" {
			t.Errorf("the line's own attribute = %q, want v", got)
		}
	})

	t.Run("the innermost actor wins", func(t *testing.T) {
		rec := write(t, store.WithActor(store.WithActor(t.Context(), "scout"), "seed"))
		if got, _ := rec.AttrValueExact("committed line", "actor"); got != "seed" {
			t.Errorf("actor = %q, want seed", got)
		}
	})

	t.Run("a write outside any run names no run", func(t *testing.T) {
		rec := write(t, store.WithActor(t.Context(), "scout"))
		if _, found := rec.AttrValueExact("committed line", "run_id"); found {
			t.Error("a line outside a run carries run_id")
		}
	})

	t.Run("a write for no actor names none", func(t *testing.T) {
		rec := write(t, t.Context())
		if _, found := rec.AttrValueExact("committed line", "actor"); found {
			t.Error("a line with no actor carries actor")
		}
	})

	t.Run("an empty actor and run zero name nothing", func(t *testing.T) {
		rec := write(t, store.WithActor(store.WithRun(t.Context(), 0), ""))
		if _, found := rec.AttrValueExact("committed line", "actor"); found {
			t.Error("an empty actor was logged")
		}
		if _, found := rec.AttrValueExact("committed line", "run_id"); found {
			t.Error("run 0 was logged")
		}
	})

	t.Run("the context accessors read back what was set", func(t *testing.T) {
		ctx := store.WithActor(store.WithRun(t.Context(), 9), "arr-watch")
		if a, ok := store.ActorOf(ctx); !ok || a != "arr-watch" {
			t.Errorf("ActorOf = %q, %v", a, ok)
		}
		if r, ok := store.RunOf(ctx); !ok || r != 9 {
			t.Errorf("RunOf = %d, %v", r, ok)
		}
	})
}
