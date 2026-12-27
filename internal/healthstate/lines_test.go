package healthstate_test

import (
	"errors"
	"log/slog"
	"maps"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
)

// refusedGroup is the failure group of a line about an episode opened by
// refused: its class attributes, never its arr-written text.
const refusedGroup = "[class=arr_unreachable cause=refused]"

// problemLines are the problem episode lines rec holds, in order.
func problemLines(rec *capture.Recorder) []problemLine {
	var out []problemLine
	for _, r := range rec.Records() {
		switch r.Message {
		case "problem started", "problem worsened", "problem ended":
		default:
			continue
		}
		l := problemLine{msg: r.Message, level: r.Level, attrs: map[string]string{}}
		r.Attrs(func(a slog.Attr) bool {
			l.attrs[a.Key] = a.Value.String()
			return true
		})
		out = append(out, l)
	}
	return out
}

var errRollback = errors.New("rolled back")

type problemLine struct {
	attrs map[string]string
	msg   string
	level slog.Level
}

func wantLine(t *testing.T, rec *capture.Recorder, msg string, level slog.Level, attrs map[string]string) {
	t.Helper()
	got := problemLines(rec)
	if len(got) != 1 || got[0].msg != msg || got[0].level != level || !maps.Equal(got[0].attrs, attrs) {
		t.Errorf("problem lines = %+v, want one %q at %v with %v", got, msg, level, attrs)
	}
}

func TestProblemLines(t *testing.T) {
	degraded := healthstate.Arr(walkEmpty1).Reason
	unreachable := healthstate.SeaDexFacts{Observed: true, Unreachable: true, UnreachableEscalated: true}
	seadexID := healthstate.ComponentID(healthstate.KindSeaDex, "")

	t.Run("an arr episode opens at WARN, worsens at ERROR and ends at INFO with how long it lasted", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeArr(t, "sonarr", walkOK, noFailure, t0)

		rec := capture.Default(t)
		f.observeArr(t, "sonarr", walkEmpty1, noFailure, t0.Add(time.Hour))
		wantLine(t, rec, "problem started", slog.LevelWarn,
			map[string]string{"component": sonarrWalk, "arr": "sonarr", "fault": degraded})

		rec = capture.Default(t)
		f.observeArr(t, "sonarr", walkFailed, refused, t0.Add(2*time.Hour))
		wantLine(t, rec, "problem worsened", slog.LevelError,
			map[string]string{"component": sonarrWalk, "arr": "sonarr", "fault": "walk_failed", "failure": refusedGroup})

		rec = capture.Default(t)
		f.observeArr(t, "sonarr", walkOK, noFailure, t0.Add(3*time.Hour))
		wantLine(t, rec, "problem ended", slog.LevelInfo, map[string]string{
			"component": sonarrWalk, "arr": "sonarr", "fault": "walk_failed", "failure": refusedGroup, "duration_ms": "7200000",
		})
	})

	t.Run("an unsupported arr API opens one ERROR naming its class", func(t *testing.T) {
		f := openStore(t, store.Options{})
		unsupported := arrwalk.ArrFailure{Code: arrwalk.FailureUnsupported, Reason: "wrong_app", App: "Radarr\nforged", Version: "5.14"}
		rec := capture.Default(t)
		f.observeArr(t, "sonarr", walkFailed, unsupported, t0)
		f.observeArr(t, "sonarr", walkFailed, unsupported, t0.Add(time.Hour))
		wantLine(t, rec, "problem started", slog.LevelError, map[string]string{
			"component": sonarrWalk, "arr": "sonarr", "fault": "walk_failed",
			"failure": "[class=arr_unsupported reason=wrong_app]",
		})
	})

	t.Run("a state that stands writes no line", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeArr(t, "sonarr", walkFailed, refused, t0)
		rec := capture.Default(t)
		f.observeArr(t, "sonarr", walkOK, noFailure, t0.Add(time.Hour))
		f.observeArr(t, "sonarr", walkOK, noFailure, t0.Add(2*time.Hour))
		f.observeArr(t, "sonarr", walkFailed, refused, t0.Add(3*time.Hour))
		f.observeArr(t, "sonarr", walkFailed, status500, t0.Add(4*time.Hour))
		f.observeArr(t, "sonarr", walkEmpty1, noFailure, t0.Add(5*time.Hour))
		got := problemLines(rec)
		if len(got) != 2 || got[0].msg != "problem ended" || got[1].msg != "problem started" {
			t.Errorf("problem lines = %+v, want one end and one start", got)
		}
	})

	t.Run("a lasting condition is named by its code, and no arr", func(t *testing.T) {
		f := openStore(t, store.Options{})
		rec := capture.Default(t)
		f.write(t, func(tx *store.Tx) error {
			_, err := f.h.ObserveSeaDex(tx, unreachable, t0)
			return err
		})
		wantLine(t, rec, "problem started", slog.LevelError,
			map[string]string{"component": seadexID, "condition": "seadex-unreachable"})

		rec = capture.Default(t)
		f.write(t, func(tx *store.Tx) error {
			_, err := f.h.ObserveSeaDex(tx, healthstate.SeaDexFacts{Observed: true}, t0.Add(time.Hour))
			return err
		})
		wantLine(t, rec, "problem ended", slog.LevelInfo,
			map[string]string{"component": seadexID, "condition": "seadex-unreachable", "duration_ms": "3600000"})
	})

	t.Run("Unconfigure ends the open episode", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeArr(t, "radarr", walkFailed, refused, t0)
		rec := capture.Default(t)
		f.write(t, func(tx *store.Tx) error { return f.h.Unconfigure(tx, []string{radarrWalk}, t0.Add(time.Hour)) })
		wantLine(t, rec, "problem ended", slog.LevelInfo, map[string]string{
			"component": radarrWalk, "arr": "radarr", "fault": "walk_failed", "failure": refusedGroup, "duration_ms": "3600000",
		})
	})

	t.Run("a rolled-back observation writes no line", func(t *testing.T) {
		f := openStore(t, store.Options{})
		rec := capture.Default(t)
		_ = f.st.Write(t.Context(), opTest, func(tx *store.Tx) error {
			if _, err := f.h.ObserveArr(tx, "sonarr", walkFailed, &refused, t0); err != nil {
				return err
			}
			return errRollback
		})
		if got := problemLines(rec); len(got) != 0 {
			t.Errorf("problem lines = %+v, want none after a rollback", got)
		}
	})
}
