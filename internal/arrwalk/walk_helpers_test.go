package arrwalk

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/seadex-scout/internal/library"
)

// readDeadline bounds a test's ReadItem as the open check's own deadline does.
const readDeadline = 10 * time.Second

// testBinding is a binding of a key on a fresh arr gate, so a fake's walk
// runs as the gate's call; the fakes send nothing through its Wrap.
func testBinding() *callgate.Binding {
	g, err := callgate.New(callgate.Config{Service: "sonarr", Classify: GateAnswer, Disables: &memDisables{}, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		panic(err)
	}
	return g.Bind(context.Background(), masked.NewSecret("test-key"))
}

// Walk is WalkSides with one answer for the whole walk: the zero Snapshot
// and the first failed side's error, which names its arr.
func (w *Walker) Walk(ctx context.Context) (library.Snapshot, error) {
	snap, failures, err := w.WalkSides(ctx, nil)
	if len(failures) > 0 {
		return library.Snapshot{}, sideError{failures[0]}
	}
	return snap, err
}

type sideError struct{ SideFailure }

func (e sideError) Error() string { return "walking " + e.Arr + ": " + e.Err.Error() }

func (e sideError) Unwrap() error { return e.Err }

// failedArr is the arr a Walk error names, or "" for one that names none.
func failedArr(err error) string {
	if se, ok := errors.AsType[sideError](err); ok {
		return se.Arr
	}
	return ""
}
