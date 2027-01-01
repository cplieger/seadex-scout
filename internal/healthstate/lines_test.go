package healthstate_test

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// lineLog is the default logger of a test, read on from where it was read last.
type lineLog struct {
	rec  *capture.Recorder
	read int
}

func newLineLog(t *testing.T) *lineLog { return &lineLog{rec: capture.Default(t)} }

// next are the lines since the last call, each its level, its name and its attributes.
func (l *lineLog) next() (out []string) {
	all := l.rec.Records()
	for _, r := range all[l.read:] {
		line := fmt.Sprint(r.Level, " ", r.Message)
		r.Attrs(func(a slog.Attr) bool {
			line += " " + a.String()
			return true
		})
		out = append(out, line)
	}
	l.read = len(all)
	return out
}

func (l *lineLog) want(t *testing.T, what string, want ...string) {
	t.Helper()
	if got := l.next(); !slices.Equal(got, want) {
		t.Errorf("%s: the log says %q, want %q", what, got, want)
	}
}

// TestComponentLines: a component that is degraded is told once at WARN, with its reason and
// the class of a failed read and never what the arr wrote, and once at INFO when it works
// again. That it is failing is a condition, which another log has, so it has no line here.
func TestComponentLines(t *testing.T) {
	refusedRead := "failure=[class=arr_unreachable cause=refused]"

	t.Run("an arr that lists nothing once and then works", func(t *testing.T) {
		f := openStore(t)
		log := newLineLog(t)
		f.observeArr(t, "sonarr", walkOK, nil, t0)
		log.want(t, "a walk that is whole")
		f.observeArr(t, "sonarr", walkEmpty1, nil, t0.Add(time.Hour))
		log.want(t, "an empty list", "WARN component.health.degraded component=arr:sonarr arr=sonarr reason=walk_empty")
		f.observeArr(t, "sonarr", walkEmpty1, nil, t0.Add(2*time.Hour))
		log.want(t, "another one")
		f.observeArr(t, "sonarr", walkOK, nil, t0.Add(3*time.Hour))
		log.want(t, "a whole one again", "INFO component.health.recovered component=arr:sonarr arr=sonarr duration_ms=7200000")
		f.observeArr(t, "sonarr", walkOK, nil, t0.Add(4*time.Hour))
		log.want(t, "and another")
	})

	t.Run("one that gets worse keeps its one line until it works", func(t *testing.T) {
		f := openStore(t)
		log := newLineLog(t)
		f.observeArr(t, "sonarr", walkEmpty1, nil, t0)
		f.observeArr(t, "sonarr", walkFailed, &refused, t0.Add(time.Hour))
		log.want(t, "degraded, then failing", "WARN component.health.degraded component=arr:sonarr arr=sonarr reason=walk_empty")
		f.observeArr(t, "sonarr", walkOK, nil, t0.Add(2*time.Hour))
		log.want(t, "it works", "INFO component.health.recovered component=arr:sonarr arr=sonarr duration_ms=7200000")
	})

	t.Run("one that fails at once is a condition alone", func(t *testing.T) {
		f := openStore(t)
		log := newLineLog(t)
		f.observeArr(t, "sonarr", walkFailed, &refused, t0)
		f.observeArr(t, "sonarr", walkOK, nil, t0.Add(time.Hour))
		log.want(t, "failing, then well")
		f.observeArr(t, "sonarr", walkFailed, &refused, t0.Add(2*time.Hour))
		f.observeArr(t, "sonarr", walkEmpty1, nil, t0.Add(3*time.Hour))
		log.want(t, "failing, then degraded", "WARN component.health.degraded component=arr:sonarr arr=sonarr reason=walk_empty")
	})

	t.Run("a watch says why the arr does not answer", func(t *testing.T) {
		f := openStore(t)
		log := newLineLog(t)
		unsupported := arrwalk.ArrFailure{Code: arrwalk.FailureUnsupported, Reason: "wrong_app", App: "Radarr\nforged", Version: "5.14"}
		for failure, want := range map[*arrwalk.ArrFailure]string{&refused: refusedRead, &unsupported: "failure=[class=arr_unsupported reason=wrong_app]"} {
			storetest.Write(t, f.st, func(tx *store.Tx) error {
				return f.h.ObserveArrWatch(tx, "sonarr", healthstate.ArrWatchFacts{Failing: true, FailingSince: t0, Failure: failure}, t0)
			})
			log.want(t, "a watch that fails", "WARN component.health.degraded component=arr_watch:sonarr arr=sonarr reason=watch_failed "+want)
			storetest.Write(t, f.st, func(tx *store.Tx) error {
				return f.h.ObserveArrWatch(tx, "sonarr", healthstate.ArrWatchFacts{AnswersSince: t0.Add(time.Hour)}, t0.Add(time.Hour))
			})
			log.next()
		}
	})

	t.Run("a component that leaves the settings is degraded no more", func(t *testing.T) {
		f := openStore(t)
		f.observeArr(t, "radarr", walkEmpty1, nil, t0)
		f.observeArr(t, "sonarr", walkOK, nil, t0)
		log := newLineLog(t)
		storetest.Write(t, f.st, func(tx *store.Tx) error {
			return f.h.Unconfigure(tx, []string{radarrWalk, sonarrWalk}, t0.Add(time.Hour))
		})
		log.want(t, "both left", "INFO component.health.recovered component=arr:radarr arr=radarr duration_ms=3600000")
	})

	t.Run("an observation that was rolled back writes no line", func(t *testing.T) {
		f := openStore(t)
		log := newLineLog(t)
		rollback := errors.New("rolled back")
		err := f.st.Write(t.Context(), store.Op{Name: "test"}, func(tx *store.Tx) error {
			return errors.Join(f.h.ObserveArr(tx, "sonarr", &walkEmpty1, nil, t0), rollback)
		})
		if !errors.Is(err, rollback) {
			t.Fatalf("write = %v, want the rollback", err)
		}
		log.want(t, "a write that was not made")
	})
}

// TestALineOutlivesARestart: a start neither repeats the line of a component that is degraded
// nor forgets to say that it works again.
func TestALineOutlivesARestart(t *testing.T) {
	dir := t.TempDir()
	h := healthstate.New(nil)
	// observe is one check in a process of its own.
	observe := func(ended healthstate.RunResult, now time.Time) *lineLog {
		t.Helper()
		st, err := store.Open(t.Context(), dir, store.Options{Build: "test"})
		if err != nil {
			t.Fatal(err)
		}
		log := newLineLog(t)
		storetest.Write(t, st, func(tx *store.Tx) error {
			return h.ObserveScout(tx, &healthstate.ScoutFacts{Started: now, LastCompletedFull: now, LastRun: ended}, now)
		})
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		return log
	}
	observe(healthstate.RunDegraded, t0).want(t, "a check with gaps", "WARN component.health.degraded component=scout reason=pass_degraded")
	observe(healthstate.RunDegraded, t0.Add(time.Hour)).want(t, "another in the next process")
	observe(healthstate.RunOK, t0.Add(2*time.Hour)).want(t, "a good one in a third", "INFO component.health.recovered component=scout duration_ms=7200000")
}
