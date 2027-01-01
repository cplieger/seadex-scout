package healthstate_test

import (
	"errors"
	"log/slog"
	"maps"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// refusedGroup is the failure group of a line about refused: its class
// attributes, never its arr-written text.
const refusedGroup = "[class=arr_unreachable cause=refused]"

type problemLine struct {
	attrs map[string]string
	msg   string
	level slog.Level
}

// problemLines are the problem lines rec holds, in order.
func problemLines(rec *capture.Recorder) []problemLine {
	var out []problemLine
	for _, r := range rec.Records() {
		switch r.Message {
		case "condition.state.began", "condition.state.changed", "condition.state.ended":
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

func wantLine(t *testing.T, rec *capture.Recorder, msg string, level slog.Level, attrs map[string]string) {
	t.Helper()
	got := problemLines(rec)
	if len(got) != 1 || got[0].msg != msg || got[0].level != level || !maps.Equal(got[0].attrs, attrs) {
		t.Errorf("problem lines = %+v, want one %q at %v with %v", got, msg, level, attrs)
	}
}

func wantNoLine(t *testing.T, rec *capture.Recorder) {
	t.Helper()
	if got := problemLines(rec); len(got) != 0 {
		t.Errorf("problem lines = %+v, want none", got)
	}
}

func TestProblemLines(t *testing.T) {
	seadexID := healthstate.ComponentID(healthstate.KindSeaDex, "")

	t.Run("an arr trouble starts at WARN, worsens at ERROR and ends at INFO with how long it lasted", func(t *testing.T) {
		f := openStore(t)
		rec := capture.Default(t)
		f.observeArr(t, "sonarr", walkOK, nil, t0)
		wantNoLine(t, rec)

		f.observeArr(t, "sonarr", walkEmpty1, nil, t0.Add(time.Hour))
		wantLine(t, rec, "condition.state.began", slog.LevelWarn,
			map[string]string{"component": sonarrWalk, "arr": "sonarr", "code": "walk_empty"})

		rec = capture.Default(t)
		f.observeArr(t, "sonarr", walkFailed, &refused, t0.Add(2*time.Hour))
		wantLine(t, rec, "condition.state.changed", slog.LevelError,
			map[string]string{"component": sonarrWalk, "arr": "sonarr", "code": "walk_failed", "failure": refusedGroup})

		rec = capture.Default(t)
		f.observeArr(t, "sonarr", walkOK, nil, t0.Add(3*time.Hour))
		wantLine(t, rec, "condition.state.ended", slog.LevelInfo, map[string]string{
			"component": sonarrWalk, "arr": "sonarr", "code": "walk_failed", "failure": refusedGroup, "duration_ms": "7200000",
		})
	})

	t.Run("an unsupported arr API starts one ERROR naming its class", func(t *testing.T) {
		f := openStore(t)
		unsupported := arrwalk.ArrFailure{Code: arrwalk.FailureUnsupported, Reason: "wrong_app", App: "Radarr\nforged", Version: "5.14"}
		rec := capture.Default(t)
		f.observeArr(t, "sonarr", walkFailed, &unsupported, t0)
		f.observeArr(t, "sonarr", walkFailed, &unsupported, t0.Add(time.Hour))
		wantLine(t, rec, "condition.state.began", slog.LevelError, map[string]string{
			"component": sonarrWalk, "arr": "sonarr", "code": "walk_failed",
			"failure": "[class=arr_unsupported reason=wrong_app]",
		})
	})

	t.Run("a state that stands or eases writes no line", func(t *testing.T) {
		f := openStore(t)
		f.observeArr(t, "sonarr", walkFailed, &refused, t0)
		rec := capture.Default(t)
		f.observeArr(t, "sonarr", walkOK, nil, t0.Add(time.Hour))
		f.observeArr(t, "sonarr", walkOK, nil, t0.Add(2*time.Hour))
		f.observeArr(t, "sonarr", walkFailed, &refused, t0.Add(3*time.Hour))
		f.observeArr(t, "sonarr", walkFailed, &status500, t0.Add(4*time.Hour))
		f.observeArr(t, "sonarr", walkEmpty1, nil, t0.Add(5*time.Hour))
		f.observeArr(t, "sonarr", walkFailed, &refused, t0.Add(6*time.Hour))
		got := problemLines(rec)
		if len(got) != 2 || got[0].msg != "condition.state.ended" || got[1].msg != "condition.state.began" {
			t.Errorf("problem lines = %+v, want one end and one start", got)
		}
	})

	t.Run("a lasting condition is named by its code, and no arr", func(t *testing.T) {
		f := openStore(t)
		observe := func(facts healthstate.SeaDexFacts, now time.Time) *capture.Recorder {
			rec := capture.Default(t)
			storetest.Write(t, f.st, func(tx *store.Tx) error { return f.h.ObserveSeaDex(tx, facts, now) })
			return rec
		}
		rec := observe(healthstate.SeaDexFacts{Observed: true, Unreachable: true, UnreachableEscalated: true}, t0)
		wantLine(t, rec, "condition.state.began", slog.LevelError,
			map[string]string{"component": seadexID, "code": "seadex_unreachable", "condition": "seadex-unreachable"})
		rec = observe(healthstate.SeaDexFacts{Observed: true}, t0.Add(time.Hour))
		wantLine(t, rec, "condition.state.ended", slog.LevelInfo,
			map[string]string{"component": seadexID, "code": "seadex_unreachable", "condition": "seadex-unreachable", "duration_ms": "3600000"})
	})

	t.Run("Unconfigure ends a trouble and says nothing of an OK component", func(t *testing.T) {
		f := openStore(t)
		f.observeArr(t, "radarr", walkFailed, &refused, t0)
		f.observeArr(t, "sonarr", walkOK, nil, t0)
		rec := capture.Default(t)
		storetest.Write(t, f.st, func(tx *store.Tx) error {
			return f.h.Unconfigure(tx, []string{radarrWalk, sonarrWalk}, t0.Add(time.Hour))
		})
		wantLine(t, rec, "condition.state.ended", slog.LevelInfo, map[string]string{
			"component": radarrWalk, "arr": "radarr", "code": "walk_failed", "failure": refusedGroup, "duration_ms": "3600000",
		})
	})

	t.Run("a rolled-back observation writes no line", func(t *testing.T) {
		f := openStore(t)
		rec := capture.Default(t)
		rollback := errors.New("rolled back")
		err := f.st.Write(t.Context(), store.Op{Name: "test"}, func(tx *store.Tx) error {
			return errors.Join(f.h.ObserveArr(tx, "sonarr", &walkFailed, &refused, t0), rollback)
		})
		if !errors.Is(err, rollback) {
			t.Fatalf("write = %v, want the rollback", err)
		}
		wantNoLine(t, rec)
	})
}

// TestProblemLinesOfTheClock: a trouble only the clock began is told once, at
// the first observation past its limit, counts from the limit, and a restart
// neither repeats nor forgets it.
func TestProblemLinesOfTheClock(t *testing.T) {
	dir := t.TempDir()
	h := healthstate.New(nil)
	limit := t0.Add(healthstate.FullCheckStale)
	// observe is one quick check that ends OK in a process of its own.
	observe := func(lastFull, now time.Time) *capture.Recorder {
		t.Helper()
		st, err := store.Open(t.Context(), dir, store.Options{Build: "test"})
		if err != nil {
			t.Fatal(err)
		}
		rec := capture.Default(t)
		storetest.Write(t, st, func(tx *store.Tx) error {
			return h.ObserveScout(tx, &healthstate.ScoutFacts{Started: t0, LastCompletedFull: lastFull, LastRun: healthstate.RunOK}, now)
		})
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		return rec
	}
	wantNoLine(t, observe(t0, limit))
	wantLine(t, observe(t0, limit.Add(time.Hour)), "condition.state.began", slog.LevelError,
		map[string]string{"component": scoutID, "code": "full_check_stale"})
	wantNoLine(t, observe(t0, limit.Add(2*time.Hour)))
	wantLine(t, observe(limit.Add(3*time.Hour), limit.Add(3*time.Hour)), "condition.state.ended", slog.LevelInfo,
		map[string]string{"component": scoutID, "code": "full_check_stale", "duration_ms": "10800000"})
	wantNoLine(t, observe(limit.Add(3*time.Hour), limit.Add(4*time.Hour)))
}

// TestAStaleMapWorsensOnce: the clock turns a told trouble worse, and the next
// failed load says so once.
func TestAStaleMapWorsensOnce(t *testing.T) {
	f := openStore(t)
	pass := 15 * time.Minute
	load := func(refused bool, at time.Duration) *capture.Recorder {
		rec := capture.Default(t)
		storetest.Write(t, f.st, func(tx *store.Tx) error {
			return f.h.ObserveMapping(tx, healthstate.MappingFacts{Observed: true, Refused: refused, LastGood: t0, PassInterval: pass}, t0.Add(at))
		})
		return rec
	}
	stale := map[string]string{"component": mappingID, "code": "mapping_stale", "condition": "mapping-stale"}
	wantLine(t, load(true, time.Hour), "condition.state.began", slog.LevelWarn, map[string]string{"component": mappingID, "code": "mapping_stale"})
	wantLine(t, load(true, 4*time.Hour), "condition.state.changed", slog.LevelError, stale)
	wantNoLine(t, load(true, 5*time.Hour))
	stale["duration_ms"] = "18000000"
	wantLine(t, load(false, 6*time.Hour), "condition.state.ended", slog.LevelInfo, stale)
}
