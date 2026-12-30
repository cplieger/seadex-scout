package cycle

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
)

// levels counts the captured records at each level, whatever they say: the words
// are the library's and may change.
func levels(rec *capture.Recorder) map[slog.Level]int {
	n := map[slog.Level]int{}
	for _, r := range rec.Records() {
		n[r.Level]++
	}
	return n
}

// TestNewStatusMarkerWriteFailureIsAnError pins the level the shipped cycle-error
// alert keys on, in both directions of a write. The marker's directory is there at
// the start and then replaced (a file for the healthy write, a directory in the
// marker's own place for the unhealthy one), so the write fails for every UID.
func TestNewStatusMarkerWriteFailureIsAnError(t *testing.T) {
	t.Run("healthy", func(t *testing.T) {
		rec := capture.Default(t)
		dir := filepath.Join(t.TempDir(), "marker-dir")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		status := NewStatus(filepath.Join(dir, ".healthy"))
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		status.Set(true)
		if n := levels(rec)[slog.LevelError]; n != 1 {
			t.Errorf("ERROR lines = %d, want 1 for a marker that could not be written: %v", n, rec.Records())
		}
	})
	t.Run("unhealthy", func(t *testing.T) {
		rec := capture.Default(t)
		path := filepath.Join(t.TempDir(), ".healthy")
		status := NewStatus(path)
		if err := os.MkdirAll(filepath.Join(path, "child"), 0o700); err != nil {
			t.Fatal(err)
		}
		status.Set(false)
		if n := levels(rec)[slog.LevelError]; n != 1 {
			t.Errorf("ERROR lines = %d, want 1 for a marker that could not be removed: %v", n, rec.Records())
		}
	})
}

// TestNewStatusOrdinaryLinesStayBelowError pins that neither a change of verdict
// nor a marker directory that was never there reaches the cycle-error alert.
func TestNewStatusOrdinaryLinesStayBelowError(t *testing.T) {
	rec := capture.Default(t)
	status := NewStatus(filepath.Join(t.TempDir(), ".healthy"))
	status.Set(true)
	status.Set(false)
	missing := NewStatus(filepath.Join(t.TempDir(), "missing", ".healthy"))
	missing.Set(true)
	if n := levels(rec); n[slog.LevelError] != 0 || n[slog.LevelWarn] != 2 {
		t.Errorf("levels = %v, want two WARN and no ERROR: %v", n, rec.Records())
	}
}
