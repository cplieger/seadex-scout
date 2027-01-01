package feedkeys_test

import (
	"log/slog"
	"maps"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/store"
)

type keyLine struct {
	attrs map[string]string
	msg   string
	level slog.Level
}

func keyLines(rec *capture.Recorder) []keyLine {
	var out []keyLine
	for _, r := range rec.Records() {
		l := keyLine{msg: r.Message, level: r.Level, attrs: map[string]string{}}
		r.Attrs(func(a slog.Attr) bool {
			l.attrs[a.Key] = a.Value.String()
			return true
		})
		out = append(out, l)
	}
	return out
}

func wantKeyLine(t *testing.T, rec *capture.Recorder, msg string, attrs map[string]string) {
	t.Helper()
	got := keyLines(rec)
	if len(got) != 1 || got[0].msg != msg || got[0].level != slog.LevelInfo || !maps.Equal(got[0].attrs, attrs) {
		t.Errorf("lines = %+v, want one INFO %q with %v", got, msg, attrs)
	}
}

func TestKeyLines(t *testing.T) {
	t.Run("a created key logs its id and name, never its hash or plaintext ends", func(t *testing.T) {
		f := openKeys(t)
		rec := capture.Default(t)
		id, err := f.create(t, sonarrKey(), t0)
		if err != nil {
			t.Fatal(err)
		}
		wantKeyLine(t, rec, "feed.key.created", map[string]string{"key_id": strconv.FormatUint(id, 10), "name": "Sonarr"})
	})

	t.Run("a key name is logged on one line", func(t *testing.T) {
		f := openKeys(t)
		k := sonarrKey()
		k.Name = "Sonarr\nfeed key revoked"
		rec := capture.Default(t)
		id, err := f.create(t, k, t0)
		if err != nil {
			t.Fatal(err)
		}
		wantKeyLine(t, rec, "feed.key.created", map[string]string{"key_id": strconv.FormatUint(id, 10), "name": "Sonarr feed key revoked"})
	})

	t.Run("a revocation logs once, a repeat nothing", func(t *testing.T) {
		f := openKeys(t)
		id, err := f.create(t, sonarrKey(), t0)
		if err != nil {
			t.Fatal(err)
		}
		revoke := func(tx *store.Tx) error { return f.fk.Revoke(tx, id, t0.Add(time.Hour)) }
		rec := capture.Default(t)
		if err := f.write(t, revoke); err != nil {
			t.Fatal(err)
		}
		wantKeyLine(t, rec, "feed.key.revoked", map[string]string{"key_id": strconv.FormatUint(id, 10), "name": "Sonarr"})

		rec = capture.Default(t)
		if err := f.write(t, revoke); err != nil {
			t.Fatal(err)
		}
		if got := keyLines(rec); len(got) != 0 {
			t.Errorf("lines of a repeated revocation = %+v, want none", got)
		}
	})

	t.Run("a refused create logs nothing", func(t *testing.T) {
		f := openKeys(t)
		if _, err := f.create(t, sonarrKey(), t0); err != nil {
			t.Fatal(err)
		}
		rec := capture.Default(t)
		if _, err := f.create(t, sonarrKey(), t0); err == nil {
			t.Fatal("a duplicate hash committed")
		}
		if got := keyLines(rec); len(got) != 0 {
			t.Errorf("lines = %+v, want none", got)
		}
	})
}
