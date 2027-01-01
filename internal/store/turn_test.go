package store_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// TestViewAlone: nothing is saved while somebody tells what he has read, so the line that ends it
// comes after that.
func TestViewAlone(t *testing.T) {
	st := storetest.Open(t)
	rec := capture.Default(t)
	written := make(chan error, 1)
	err := st.ViewAlone(t.Context(), func(*store.ReadTx) error {
		go func() {
			written <- st.Write(context.WithoutCancel(t.Context()), store.Op{Name: "test"}, func(tx *store.Tx) error {
				tx.Log().Info("finding.release.resolved")
				return nil
			})
		}()
		select {
		case <-written:
			t.Error("a write ended meanwhile")
			written <- nil
		case <-time.After(50 * time.Millisecond):
		}
		slog.Info("finding.release.stands")
		return nil
	})
	if err = errors.Join(err, <-written); err != nil {
		t.Fatal(err)
	}
	if got, want := rec.Messages(), []string{"finding.release.stands", "finding.release.resolved"}; !slices.Equal(got, want) {
		t.Errorf("the lines are %q, want %q", got, want)
	}
}
