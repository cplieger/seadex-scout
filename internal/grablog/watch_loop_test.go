package grablog_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwatch"
)

// testWatchLoop runs the watch's loop over a Sonarr and a Radarr fake: no
// round reads before a full check completed, a tick reads every enabled
// arr, and a committed answer starts a round with no tick.
func testWatchLoop(t *testing.T) {
	f, son := startWatch(t, sonarr4Wire, watchStart)
	rad := newArrFake(t, radarrWire)
	var ready atomic.Bool
	checked := make(chan bool, 8)
	ticks := make(chan time.Time)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		arrwatch.New(f.st, f.watch, f.clock).Run(ctx, arrwatch.Loop{
			Ticks: ticks,
			Beat:  func() {},
			Targets: func() []arrwatch.Target {
				return []arrwatch.Target{{Name: "sonarr", Arr: son.reads()}, {Name: "radarr", Arr: rad.reads()}}
			},
			Ready: func() bool { r := ready.Load(); checked <- r; return r },
		})
	}()
	stopped := false
	shutdown := func() {
		if stopped {
			return
		}
		stopped = true
		stop()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("Run did not return after its context ended")
		}
	}
	t.Cleanup(shutdown)
	tick := func(why string) {
		t.Helper()
		select {
		case ticks <- f.clock():
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: Run took no tick", why)
		}
	}
	// round waits for the next round's Ready check, then until each fake
	// answered want history reads.
	round := func(why string, want int) {
		t.Helper()
		select {
		case <-checked:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: no round started", why)
		}
		for deadline := time.Now().Add(10 * time.Second); son.historyReads() < want || rad.historyReads() < want; {
			if time.Now().After(deadline) {
				t.Fatalf("%s: sonarr answered %d history reads and radarr %d, want %d each", why, son.historyReads(), rad.historyReads(), want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	tick("a tick before the first full check")
	round("a tick before the first full check", 0)
	tick("a second tick before the first full check")
	round("a second tick before the first full check", 0)
	if s, r := son.historyReads(), rad.historyReads(); s != 0 || r != 0 {
		t.Errorf("before a full check completed the watch read sonarr %d and radarr %d times, want none", s, r)
	}

	ready.Store(true)
	tick("a tick after the first full check")
	round("a tick after the first full check", 1)
	// A fake answers its history read before the tick commits, so the
	// summary is polled for rather than read once.
	for _, arr := range []string{"sonarr", "radarr"} {
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if _, found := f.backfill(t, arr); found {
				break
			}
			if time.Now().After(deadline) {
				t.Errorf("the tick made no first read of %s", arr)
				break
			}
		}
	}

	attempt := f.apply(request(sonarr1, "g1"))
	f.apply(accepted(attempt))
	round("a committed answer", 2)

	shutdown()
	if s, r := son.historyReads(), rad.historyReads(); s != 2 || r != 2 {
		t.Errorf("the watch read sonarr %d and radarr %d times over two rounds, want 2 each", s, r)
	}
}
