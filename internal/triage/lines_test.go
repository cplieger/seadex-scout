package triage_test

import (
	"log/slog"
	"maps"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
)

type dismissalLine struct {
	attrs map[string]string
	msg   string
	level slog.Level
}

// dismissalLines are the dismissal lines rec holds, in order.
func dismissalLines(rec *capture.Recorder) []dismissalLine {
	var out []dismissalLine
	for _, r := range rec.Records() {
		switch r.Message {
		case "library.copy.changed", "library.copy.removed":
			continue
		}
		l := dismissalLine{msg: r.Message, level: r.Level, attrs: map[string]string{}}
		r.Attrs(func(a slog.Attr) bool {
			l.attrs[a.Key] = a.Value.String()
			return true
		})
		out = append(out, l)
	}
	return out
}

func wantDismissalLine(t *testing.T, rec *capture.Recorder, msg string, level slog.Level, attrs map[string]string) {
	t.Helper()
	got := dismissalLines(rec)
	if len(got) != 1 || got[0].msg != msg || got[0].level != level || !maps.Equal(got[0].attrs, attrs) {
		t.Errorf("lines = %+v, want one %q at %v with %v", got, msg, level, attrs)
	}
}

func TestDismissalLines(t *testing.T) {
	other := view.Key{Arr: "radarr", AniListID: 21}
	frieAttrs := map[string]string{"al_id": "154587", "arr": "sonarr"}

	t.Run("a dismissal logs dismissed once, a repeat nothing", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("better_release", keyA, "SubsPlease"))
		cmd := f.tr.Commands(f.st, func() time.Time { return now })

		rec := capture.Default(t)
		if _, err := cmd.Dismiss(t.Context(), frie, keyA); err != nil {
			t.Fatal(err)
		}
		wantDismissalLine(t, rec, "finding.copy.dismissed", slog.LevelInfo, frieAttrs)

		rec = capture.Default(t)
		if _, err := cmd.Dismiss(t.Context(), frie, keyA); err != nil {
			t.Fatal(err)
		}
		if got := dismissalLines(rec); len(got) != 0 {
			t.Errorf("lines of a repeat = %+v, want none", got)
		}
	})

	t.Run("Show again logs shown again once, with none stored nothing", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("better_release", keyA, "SubsPlease"))
		cmd := f.tr.Commands(f.st, func() time.Time { return now })
		if _, err := cmd.Dismiss(t.Context(), frie, keyA); err != nil {
			t.Fatal(err)
		}

		rec := capture.Default(t)
		if err := cmd.ShowAgain(t.Context(), frie); err != nil {
			t.Fatal(err)
		}
		wantDismissalLine(t, rec, "finding.copy.shown_again", slog.LevelInfo, frieAttrs)

		rec = capture.Default(t)
		if err := cmd.ShowAgain(t.Context(), frie); err != nil {
			t.Fatal(err)
		}
		if got := dismissalLines(rec); len(got) != 0 {
			t.Errorf("lines of Show again with none stored = %+v, want none", got)
		}
	})

	t.Run("a bulk write logs one line with its counts", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("better_release", keyA, "SubsPlease"))
		cmd := f.tr.Commands(f.st, func() time.Time { return now })

		rec := capture.Default(t)
		_, err := cmd.DismissAll(t.Context(), []triage.BulkItem{{Key: frie, ReleaseKey: keyA}, {Key: other, ReleaseKey: keyB}})
		if err != nil {
			t.Fatal(err)
		}
		wantDismissalLine(t, rec, "finding.copy.dismissed", slog.LevelInfo, map[string]string{"copies": "1", "skipped": "1"})

		rec = capture.Default(t)
		if _, err := cmd.ShowAgainAll(t.Context(), []view.Key{frie, other}); err != nil {
			t.Fatal(err)
		}
		wantDismissalLine(t, rec, "finding.copy.shown_again", slog.LevelInfo, map[string]string{"copies": "1", "skipped": "1"})
	})

	t.Run("a sweep logs finding.dismissals.swept at DEBUG with its count, none nothing", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("better_release", keyA, "SubsPlease"))
		cmd := f.tr.Commands(f.st, func() time.Time { return now })
		if _, err := cmd.Dismiss(t.Context(), frie, keyA); err != nil {
			t.Fatal(err)
		}

		rec := capture.Default(t)
		f.publish(t, frie, finding("better_release", keyB, "SubsPlease"))
		if got := dismissalLines(rec); len(got) != 0 {
			t.Errorf("lines of the copy write that ends a dismissal = %+v, want none", got)
		}
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Sweep(tx, holdNone) })
		wantDismissalLine(t, rec, "finding.dismissals.swept", slog.LevelDebug, map[string]string{"count": "1"})

		rec = capture.Default(t)
		f.mustWrite(t, func(tx *store.Tx) error { return f.tr.Sweep(tx, holdNone) })
		if got := dismissalLines(rec); len(got) != 0 {
			t.Errorf("lines of a sweep with nothing ended = %+v, want none", got)
		}
	})

	t.Run("a dismissal the copy write keeps logs nothing", func(t *testing.T) {
		f := openStore(t)
		f.publish(t, frie, finding("better_release", keyA, "SubsPlease"))
		cmd := f.tr.Commands(f.st, func() time.Time { return now })
		if _, err := cmd.Dismiss(t.Context(), frie, keyA); err != nil {
			t.Fatal(err)
		}

		rec := capture.Default(t)
		c := finding("better_release", keyA, "SubsPlease")
		c.Title = "Sousou no Frieren"
		f.publish(t, frie, c)
		if got := dismissalLines(rec); len(got) != 0 {
			t.Errorf("lines of a write that keeps the dismissal = %+v, want none", got)
		}
	})
}
