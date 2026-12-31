package overrides_test

import (
	"log/slog"
	"maps"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
)

type overrideLine struct {
	attrs map[string]string
	msg   string
	level slog.Level
}

func overrideLines(rec *capture.Recorder) []overrideLine {
	var out []overrideLine
	for _, r := range rec.Records() {
		l := overrideLine{msg: r.Message, level: r.Level, attrs: map[string]string{}}
		r.Attrs(func(a slog.Attr) bool {
			l.attrs[a.Key] = a.Value.String()
			return true
		})
		out = append(out, l)
	}
	return out
}

func wantOverrideLine(t *testing.T, rec *capture.Recorder, msg string, attrs map[string]string) {
	t.Helper()
	got := overrideLines(rec)
	if len(got) != 1 || got[0].msg != msg || got[0].level != slog.LevelInfo || !maps.Equal(got[0].attrs, attrs) {
		t.Errorf("lines = %+v, want one INFO %q with %v", got, msg, attrs)
	}
}

func TestOverrideLines(t *testing.T) {
	t.Run("a save logs override saved with its id and version", func(t *testing.T) {
		f := openOverrides(t)
		rec := capture.Default(t)
		saved, err := f.save(t, 1, bebop, 0, t0)
		if err != nil {
			t.Fatal(err)
		}
		wantOverrideLine(t, rec, "override saved", map[string]string{"al_id": "1", "version": "1"})

		rec = capture.Default(t)
		if _, err := f.save(t, 1, bebop, saved.Version, t0); err != nil {
			t.Fatal(err)
		}
		wantOverrideLine(t, rec, "override saved", map[string]string{"al_id": "1", "version": "2"})
	})

	t.Run("one that leads nowhere is a warning beside it", func(t *testing.T) {
		const nowhere = `{"anilist_id":1,"season_kind":"present","season_tvdb":2}`
		f := openOverrides(t)
		rec := capture.Default(t)
		if _, err := f.save(t, 1, nowhere, 0, t0); err != nil {
			t.Fatal(err)
		}
		const line = "saved overrides name no series and no film, so their entries match nothing; check tvdb_id and tmdb_movies"
		if got := overrideLines(rec); len(got) != 2 || got[1].msg != line || got[1].level != slog.LevelWarn || got[1].attrs["al_ids"] != "[1]" {
			t.Errorf("lines of the save = %+v, want the warning with entry 1", got)
		}
	})

	t.Run("a removal logs override removed with its id", func(t *testing.T) {
		f := openOverrides(t)
		saved, err := f.save(t, 1, bebop, 0, t0)
		if err != nil {
			t.Fatal(err)
		}
		rec := capture.Default(t)
		if _, err := f.remove(t, 1, saved.Version); err != nil {
			t.Fatal(err)
		}
		wantOverrideLine(t, rec, "override removed", map[string]string{"al_id": "1"})
	})

	t.Run("a refused save or removal logs nothing", func(t *testing.T) {
		f := openOverrides(t)
		if _, err := f.save(t, 1, bebop, 0, t0); err != nil {
			t.Fatal(err)
		}
		rec := capture.Default(t)
		if _, err := f.save(t, 1, bebop, 0, t0); err == nil {
			t.Error("a stale save committed")
		}
		if _, err := f.remove(t, 1, 0); err == nil {
			t.Error("a stale removal committed")
		}
		if _, err := f.remove(t, 2, 0); err == nil {
			t.Error("removing no override committed")
		}
		if got := overrideLines(rec); len(got) != 0 {
			t.Errorf("lines = %+v, want none", got)
		}
	})
}
