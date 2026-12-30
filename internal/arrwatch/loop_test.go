package arrwatch_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// slowArr answers each read after took, or once ctx ends.
type slowArr struct{ took time.Duration }

func (a slowArr) wait(ctx context.Context) error {
	select {
	case <-time.After(a.took):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a slowArr) Queue(ctx context.Context) ([]grablog.QueueItem, error) { return nil, a.wait(ctx) }

func (a slowArr) ItemHistory(ctx context.Context, _ int) ([]grablog.HistoryRecord, error) {
	return nil, a.wait(ctx)
}

func (a slowArr) History(ctx context.Context, _ time.Time) ([]grablog.HistoryRecord, error) {
	return nil, a.wait(ctx)
}

// The watch beats its loop after every wake, with no arr to read too, so an
// idle watch holds its lease and a stopped one fails once the lease passes.
func TestRunBeatsAfterEveryWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		loops, err := health.NewLoops(health.NewStatus(), health.LoopsOptions{})
		if err != nil {
			t.Fatal(err)
		}
		lp, err := loops.Add("arr_watch", arrwatch.Lease)
		if err != nil {
			t.Fatalf("Add(arrwatch.Lease): %v", err)
		}
		ownerCtx, stopOwner := context.WithCancel(t.Context())
		defer stopOwner()
		go func() { _ = loops.Run(ownerCtx) }()

		watch := newFixture(t).watch
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			watch.Run(ctx, arrwatch.Loop{
				Ticks:   lp.C(),
				Beat:    lp.Beat,
				Targets: func() []arrwatch.Target { return nil },
			})
		}()
		time.Sleep(10 * arrwatch.Lease.Duration())
		synctest.Wait()
		if !lp.Healthy() {
			t.Fatal("an idle watch read stale")
		}
		stop()
		<-done
		time.Sleep(arrwatch.Lease.Duration() + time.Second)
		if lp.Healthy() {
			t.Error("a stopped watch still holds its lease")
		}
	})
}

// The arr clients send each call once, so the lease is a tick and one
// 120-second attempt: a watch stuck past that has stopped.
func TestLeaseIsATickAndOneAttempt(t *testing.T) {
	if got, want := arrwatch.Lease.Duration(), 3*time.Minute; got != want {
		t.Errorf("Lease.Duration() = %v, want %v", got, want)
	}
}

// A round whose arr answers each call within the call budget holds the
// lease however many calls it makes, since every answer beats.
func TestSlowRoundBeatsAfterEveryCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		loops, err := health.NewLoops(health.NewStatus(), health.LoopsOptions{})
		if err != nil {
			t.Fatal(err)
		}
		lp, err := loops.Add("arr_watch", arrwatch.Lease)
		if err != nil {
			t.Fatalf("Add(arrwatch.Lease): %v", err)
		}
		ownerCtx, stopOwner := context.WithCancel(t.Context())
		defer stopOwner()
		go func() { _ = loops.Run(ownerCtx) }()

		took := arrwatch.Lease.Duration() - 2*time.Minute
		watch := newFixture(t).watch
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			watch.Run(ctx, arrwatch.Loop{
				Ticks:   lp.C(),
				Beat:    lp.Beat,
				Targets: func() []arrwatch.Target { return []arrwatch.Target{{Name: "sonarr", Arr: slowArr{took}}} },
			})
		}()
		for at := range 2 * took / time.Minute {
			time.Sleep(time.Minute)
			if !lp.Healthy() {
				t.Fatalf("a round of %v calls read stale %d minutes in", took, at+1)
			}
		}
		stop()
		<-done
	})
}

// TestRounds: a round reads every enabled arr at once at the start, on a
// tick and after a stored answer, and forgets what an arr turned off said.
func TestRounds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		son, rad := &countingArr{}, &countingArr{}
		targets := []arrwatch.Target{{Name: "sonarr", Arr: son}, {Name: "radarr", Arr: rad}}
		ticks := make(chan time.Time)
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			f.watch.Run(ctx, arrwatch.Loop{Ticks: ticks, Beat: func() {}, Targets: func() []arrwatch.Target { return targets }})
		}()
		want := func(why string, sonarrRounds, radarrRounds int, radarrHeard bool) {
			t.Helper()
			synctest.Wait()
			if son.rounds != sonarrRounds || rad.rounds != radarrRounds {
				t.Errorf("%s: sonarr was read %d times and radarr %d, want %d and %d", why, son.rounds, rad.rounds, sonarrRounds, radarrRounds)
			}
			storetest.Read(t, f.st, func(r *store.ReadTx) error {
				g, err := f.log.Read(r)
				if err == nil && (!g.Heard("sonarr") || g.Heard("radarr") != radarrHeard) {
					t.Errorf("%s: heard sonarr %t, radarr %t; want true, %t", why, g.Heard("sonarr"), g.Heard("radarr"), radarrHeard)
				}
				return err
			})
		}
		want("the start", 1, 1, true)
		ticks <- time.Time{}
		want("a tick", 2, 2, true)
		storetest.Write(t, f.st, func(tx *store.Tx) error {
			id, err := f.log.Request(tx, &grablog.Attempt{Copy: sonarr1, GUID: "g1"})
			if err != nil {
				return err
			}
			return f.log.Answer(tx, id, grablog.Answer{Code: grablog.AnswerGrabbed})
		})
		want("a stored answer", 3, 3, true)
		targets = targets[:1]
		ticks <- time.Time{}
		want("a tick after radarr was turned off", 4, 3, false)
		stop()
		<-done
	})
}

// TestARoundTellsOfAnAttemptWhoseTimeIsUp: an attempt the arr shows no grab
// of turns not_seen by the clock alone, and an open page hears of it from the
// round after, once.
func TestARoundTellsOfAnAttemptWhoseTimeIsUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		storetest.Write(t, f.st, func(tx *store.Tx) error {
			_, err := f.log.Request(tx, &grablog.Attempt{Copy: sonarr1, GUID: "g1"})
			return err
		})
		ticks := make(chan time.Time)
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			f.watch.Run(ctx, arrwatch.Loop{Ticks: ticks, Beat: func() {}, Targets: func() []arrwatch.Target {
				return []arrwatch.Target{{Name: "sonarr", Arr: &countingArr{}}}
			}})
		}()
		for _, step := range []struct {
			at    time.Duration
			told  int32
			state grablog.State
		}{
			{at: 0, told: 1, state: grablog.Sending}, // the arr's first answer
			{at: grablog.CallWindow - time.Second, told: 1, state: grablog.Sending},
			{at: grablog.CallWindow + time.Second, told: 2, state: grablog.NotSeen},
			{at: grablog.CallWindow + time.Minute, told: 2, state: grablog.NotSeen},
		} {
			if step.at > 0 {
				f.now = t0.Add(step.at)
				ticks <- f.now
			}
			synctest.Wait()
			if got, told := f.grabs()[0].State, f.changes.Load(); got != step.state || told != step.told {
				t.Errorf("after %v the attempt is %s and %d changes were told, want %s and %d", step.at, got, told, step.state, step.told)
			}
		}
		stop()
		<-done
	})
}

// countingArr answers every read at once with nothing, and counts its
// rounds.
type countingArr struct{ rounds int }

func (a *countingArr) Queue(context.Context) ([]grablog.QueueItem, error) {
	a.rounds++
	return nil, nil
}

func (*countingArr) ItemHistory(context.Context, int) ([]grablog.HistoryRecord, error) {
	return nil, nil
}

func (*countingArr) History(context.Context, time.Time) ([]grablog.HistoryRecord, error) {
	return nil, nil
}

// A shutdown in the middle of the reads is no failed tick.
func TestATickThatIsStoppedChangesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.log.Heard("sonarr", []grablog.Download{{DownloadID: "H1", At: t0}})
		ctx, stop := context.WithTimeout(t.Context(), 90*time.Second)
		defer stop()
		if err := f.watch.Tick(ctx, t0, arrwatch.Target{Name: "sonarr", Arr: slowArr{time.Minute}}, func() {}); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Tick = %v, want its context's end", err)
		}
		if n := storetest.Count(t, f.st, "health", ""); n != 0 || len(f.grabs()) != 1 {
			t.Errorf("the stopped tick wrote %d components and left %d grabs, want none written and the one kept", n, len(f.grabs()))
		}
	})
}
