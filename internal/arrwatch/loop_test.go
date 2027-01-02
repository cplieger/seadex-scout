package arrwatch_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/grablog"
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
			watch.Run(ctx, "sonarr", arrwatch.Loop{
				Ticks:  lp.C(),
				Beat:   lp.Beat,
				Target: func() (tg arrwatch.Target, on bool) { return tg, false },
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
			watch.Run(ctx, "sonarr", arrwatch.Loop{
				Ticks:  lp.C(),
				Beat:   lp.Beat,
				Target: func() (arrwatch.Target, bool) { return arrwatch.Target{Name: "sonarr", Arr: slowArr{took}}, true },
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

// TestRounds: the loop of an arr reads it at once at the start and on each tick, and forgets what it
// said once it is turned off. One that does not answer holds up neither its own loop for longer than
// the call nor the other arr at all.
func TestRounds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		rad, off := &countingArr{}, atomic.Bool{}
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		run := func(arr string, reads arrwatch.Arr, on func() bool) (over func() int64) {
			ticker, rounds, done := time.NewTicker(arrwatch.Interval), atomic.Int64{}, make(chan struct{})
			go func() {
				defer close(done)
				defer ticker.Stop()
				f.watch.Run(ctx, arr, arrwatch.Loop{
					Ticks: ticker.C, Beat: func() {},
					Target: func() (arrwatch.Target, bool) { return arrwatch.Target{Name: arr, Arr: reads}, on() },
					After:  func(context.Context, time.Time) { rounds.Add(1) },
				})
			}()
			t.Cleanup(func() { stop(); <-done })
			return func() int64 { synctest.Wait(); return rounds.Load() }
		}
		sonarr := run("sonarr", slowArr{119 * time.Second}, func() bool { return true })
		radarr := run("radarr", rad, func() bool { return !off.Load() })
		if n := radarr(); n != 1 || rad.rounds.Load() != 1 || !f.log.Read().Heard("radarr") {
			t.Errorf("at the start radarr was read %d times in %d rounds, want once", rad.rounds.Load(), n)
		}
		time.Sleep(3*time.Minute + time.Second)
		if n := sonarr(); n != 0 {
			t.Errorf("%d rounds of sonarr are over, want none: nothing here is tested else", n)
		}
		if n := radarr(); n != 4 || rad.rounds.Load() != 4 {
			t.Errorf("while sonarr does not answer radarr was read %d times in %d rounds, want each minute", rad.rounds.Load(), n)
		}
		off.Store(true)
		time.Sleep(time.Minute)
		if n := radarr(); n != 5 || rad.rounds.Load() != 4 || f.log.Read().Heard("radarr") {
			t.Errorf("turned off, radarr was read %d times in %d rounds and is heard %t; want no read more and nothing heard", rad.rounds.Load(), n, f.log.Read().Heard("radarr"))
		}
	})
}

// countingArr answers every read at once with nothing, and counts its
// rounds.
type countingArr struct{ rounds atomic.Int64 }

func (a *countingArr) Queue(context.Context) ([]grablog.QueueItem, error) {
	a.rounds.Add(1)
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
