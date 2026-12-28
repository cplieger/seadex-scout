package arrwatch_test

import (
	"context"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/store"
)

// openWatch is a watch over a store file in a temporary folder.
func openWatch(t *testing.T) *arrwatch.Watch {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	g, err := grablog.Declare(s, time.Now, func(s string) string { return s })
	if err != nil {
		t.Fatal(err)
	}
	tables, err := arrwatch.Declare(s, arrwatch.Sources{Grabs: g, Redact: func(s string) string { return s }})
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "seadex-scout.db"), s, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Start(t.Context(), store.RestoreSteps{}, g.RebuildOpen); err != nil {
		t.Fatalf("start transaction: %v", err)
	}
	return arrwatch.New(st, tables, time.Now)
}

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

func (a slowArr) Queue(ctx context.Context) ([]arrwatch.QueueItem, error) { return nil, a.wait(ctx) }

func (a slowArr) History(ctx context.Context, _ time.Time) ([]arrwatch.HistoryRecord, error) {
	return nil, a.wait(ctx)
}

func (a slowArr) Commands(ctx context.Context) error { return a.wait(ctx) }

func idleWatch(t *testing.T) *arrwatch.Watch {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	g, err := grablog.Declare(s, time.Now, func(s string) string { return s })
	if err != nil {
		t.Fatal(err)
	}
	tables, err := arrwatch.Declare(s, arrwatch.Sources{Grabs: g, Redact: func(s string) string { return s }})
	if err != nil {
		t.Fatal(err)
	}
	return arrwatch.New(nil, tables, time.Now)
}

// The watch beats its loop after every wake, before a full check has
// completed too, so an idle watch holds its lease and a stopped one fails
// once the lease passes.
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

		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			idleWatch(t).Run(ctx, arrwatch.Loop{
				Ticks:   lp.C(),
				Beat:    lp.Beat,
				Targets: func() []arrwatch.Target { return nil },
				Ready:   func() bool { return false },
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
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			openWatch(t).Run(ctx, arrwatch.Loop{
				Ticks:   lp.C(),
				Beat:    lp.Beat,
				Targets: func() []arrwatch.Target { return []arrwatch.Target{{Name: "sonarr", Arr: slowArr{took}}} },
				Ready:   func() bool { return true },
			})
		}()
		for at := range 3 * took / time.Minute {
			time.Sleep(time.Minute)
			if !lp.Healthy() {
				t.Fatalf("a round of %v calls read stale %d minutes in", took, at+1)
			}
		}
		stop()
		<-done
	})
}
