package telemetry_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/telemetry"
)

var envKey = telemetry.Key{Env: true}

// runSink starts s and returns the func that stops it and waits for its
// last flush.
func runSink(t *testing.T, s *telemetry.Sink) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := s.Run(ctx, func() {}); err != nil {
			t.Errorf("sink run: %v", err)
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// sameRequest compares two requests, their times by instant.
func sameRequest(a, b *telemetry.Request) bool {
	x, y := *a, *b
	if !x.At.Equal(y.At) {
		return false
	}
	x.At, y.At = time.Time{}, time.Time{}
	return x == y
}

func TestSinkWritesOneRowPerRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := openTelemetry(t)
		s := telemetry.NewSink(f.st, f.t, time.Now, nil)
		stop := runSink(t, s)
		defer stop()
		at := time.Now()
		want := []telemetry.Request{
			rss(at, envKey, telemetry.ClassTV),
			{
				At: at.Add(time.Second), Duration: 1500 * time.Microsecond, Scope: "ab", Function: telemetry.FunctionSearch,
				Class: telemetry.ClassMovies, Key: telemetry.Key{ID: 7}, Outcome: telemetry.OutcomeAnswered,
				Query: "Frieren", Season: "1", Episode: "2", Returned: 3, Curated: 2, Catalogue: 1,
				IdentityConflicts: 1, Placeholder: true, Truncated: true, Client: "192.0.2.11",
			},
			{
				At: at.Add(2 * time.Second), Scope: "nyaa", Function: telemetry.FunctionRSS, Class: telemetry.ClassTV,
				Outcome: telemetry.OutcomeRejected, Reason: telemetry.ReasonBadKey, Client: "192.0.2.12",
			},
		}
		for i := range want {
			s.Record(&want[i])
		}
		time.Sleep(telemetry.FlushInterval + time.Second)

		got := f.records(t)
		if len(got) != len(want) {
			t.Fatalf("stored %d rows, want %d: %+v", len(got), len(want), got)
		}
		for i := range want {
			if got[i].Dropped != 0 || !sameRequest(&got[i].Request, &want[i]) {
				t.Errorf("row %d = %+v, want the request %+v", i, got[i], want[i])
			}
		}
		if n := f.count(t); n != int64(len(want)) {
			t.Errorf("count = %d, want %d", n, len(want))
		}
	})
}

func TestSinkBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := openTelemetry(t)
		s := telemetry.NewSink(f.st, f.t, time.Now, nil)
		at := time.Now()
		for i := range telemetry.Buffer + 1 {
			r := rss(at.Add(time.Duration(i)*time.Millisecond), envKey, telemetry.ClassTV)
			s.Record(&r)
		}
		stop := runSink(t, s)
		defer stop()
		time.Sleep(telemetry.FlushInterval + time.Second)

		dropped := func(rows []telemetry.Record) (rowsDropped int, total int64) {
			for i := range rows {
				if rows[i].Dropped > 0 {
					rowsDropped++
					total += rows[i].Dropped
				}
			}
			return rowsDropped, total
		}
		rows := f.records(t)
		if len(rows) != telemetry.Buffer+1 {
			t.Fatalf("stored %d rows after the first flush, want %d requests and one dropped row", len(rows), telemetry.Buffer)
		}
		if n, total := dropped(rows); n != 1 || total != 1 {
			t.Errorf("dropped rows = %d counting %d, want one row counting 1", n, total)
		}

		r := rss(time.Now(), envKey, telemetry.ClassTV)
		s.Record(&r)
		time.Sleep(telemetry.FlushInterval)
		rows = f.records(t)
		if len(rows) != telemetry.Buffer+2 {
			t.Fatalf("stored %d rows after the second flush, want %d", len(rows), telemetry.Buffer+2)
		}
		if n, total := dropped(rows); n != 1 || total != 1 {
			t.Errorf("after a flush that dropped nothing: dropped rows = %d counting %d, want still one counting 1", n, total)
		}
	})
}

func TestSinkWithNothingBufferedWritesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := openTelemetry(t)
		stop := runSink(t, telemetry.NewSink(f.st, f.t, time.Now, nil))
		time.Sleep(10 * telemetry.FlushInterval)
		stop()
		if n := f.count(t); n != 0 {
			t.Errorf("count = %d after flushes with nothing recorded, want 0", n)
		}
	})
}

func TestSinkFlushesAtStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := openTelemetry(t)
		s := telemetry.NewSink(f.st, f.t, time.Now, nil)
		stop := runSink(t, s)
		r := rss(time.Now(), envKey, telemetry.ClassTV)
		s.Record(&r)
		stop()
		if n := f.count(t); n != 1 {
			t.Errorf("count after stop = %d, want the buffered request written", n)
		}
	})
}

func TestSinkObserves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := openTelemetry(t)
		var calls, reads atomic.Int32
		var lastNow atomic.Int64
		s := telemetry.NewSink(f.st, f.t, time.Now, func(_ *store.Tx, sum *telemetry.Summary, now time.Time) error {
			calls.Add(1)
			reads.Store(int32(len(sum.Reads[telemetry.Pair{Key: envKey, Class: telemetry.ClassTV}])))
			lastNow.Store(now.UnixMilli())
			return nil
		})
		start := time.Now()
		stop := runSink(t, s)
		defer stop()

		time.Sleep(31 * time.Second)
		if n := calls.Load(); n != 1 {
			t.Errorf("observations in the first 31 s with no traffic = %d, want 1 (the first flush)", n)
		}
		r := rss(time.Now(), envKey, telemetry.ClassTV)
		s.Record(&r)
		time.Sleep(telemetry.FlushInterval + time.Second)
		if n := calls.Load(); n != 1 {
			t.Errorf("observations after a flush that wrote a record, inside the minute = %d, want still 1", n)
		}
		time.Sleep(30 * time.Second)
		if n := calls.Load(); n != 2 {
			t.Errorf("observations a minute after the first = %d, want 2", n)
		}
		if n := reads.Load(); n != 1 {
			t.Errorf("the second observation's summary holds %d TV reads, want the 1 recorded", n)
		}
		if got := time.UnixMilli(lastNow.Load()); got.Before(start.Add(time.Minute)) {
			t.Errorf("the second observation ran at %v, want the flush's own time, at least a minute after the start %v", got, start)
		}
		time.Sleep(30 * time.Second)
		if n := calls.Load(); n != 2 {
			t.Errorf("observations 30 s after the last = %d, want still 2", n)
		}
		time.Sleep(32 * time.Second)
		if n := calls.Load(); n != 3 {
			t.Errorf("observations a minute after the last = %d, want 3", n)
		}
	})
}

var errCommit = errors.New("commit refused")

// failFlushes fails every telemetry flush's commit while fail is set.
func failFlushes(fail *atomic.Bool) store.Options {
	return store.Options{Build: "test", CommitFault: func(ctx context.Context) error {
		if op, _ := store.OpOf(ctx); op == telemetry.OpFlush.Name && fail.Load() {
			return errCommit
		}
		return nil
	}}
}

var opHold = store.Op{Name: "test.hold", Kind: store.KindObserve}

// holdWriter runs a write that holds the store's writer until release is
// called, so a flush meanwhile waits for it.
func holdWriter(t *testing.T, st *store.Store) (release func()) {
	t.Helper()
	held, done := make(chan struct{}), make(chan struct{})
	gate := make(chan struct{})
	go func() {
		defer close(done)
		if err := st.Write(context.WithoutCancel(t.Context()), opHold, func(*store.Tx) error {
			close(held)
			<-gate
			return nil
		}); err != nil {
			t.Errorf("held write: %v", err)
		}
	}()
	<-held
	return func() {
		close(gate)
		<-done
	}
}

// stopWhileWaiting runs s until a tick's flush waits for the writer that
// release frees, stops s while it waits, then frees the writer and waits for
// Run's stop flush. between runs after the tick, before the stop.
func stopWhileWaiting(t *testing.T, s *telemetry.Sink, release, between func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, func() {}) }()
	time.Sleep(telemetry.FlushInterval + time.Second)
	between()
	cancel()
	synctest.Wait()
	release()
	if err := <-done; err != nil {
		t.Errorf("sink run: %v", err)
	}
}

// recordRSS records n requests on s, a millisecond apart from at.
func recordRSS(s *telemetry.Sink, at time.Time, n int) {
	for i := range n {
		r := rss(at.Add(time.Duration(i)*time.Millisecond), envKey, telemetry.ClassTV)
		s.Record(&r)
	}
}

// A tick's flush that is still waiting for the writer when the sink stops
// keeps its records and its dropped count, and the stop's flush writes them.
func TestSinkKeepsWhatAFailedFlushCouldNotWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := openTelemetry(t)
		s := telemetry.NewSink(f.st, f.t, time.Now, nil)
		recordRSS(s, time.Now(), telemetry.Buffer+1)
		stopWhileWaiting(t, s, holdWriter(t, f.st), func() {})
		rows := f.records(t)
		if len(rows) != telemetry.Buffer+1 {
			t.Fatalf("stored %d rows after the stop, want the %d requests and one dropped row", len(rows), telemetry.Buffer)
		}
		var requests int
		var dropped int64
		for i := range rows {
			if rows[i].Dropped > 0 {
				dropped += rows[i].Dropped
			} else if rows[i].Function == telemetry.FunctionRSS {
				requests++
			}
		}
		if requests != telemetry.Buffer || dropped != 1 {
			t.Errorf("stored %d requests and %d dropped, want %d requests and the 1 the full channel dropped", requests, dropped, telemetry.Buffer)
		}
	})
}

// The stop's flush writes the records a failed flush kept and everything
// buffered after them, over as many flushes as that takes.
func TestSinkWritesEverythingBufferedAtStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := openTelemetry(t)
		s := telemetry.NewSink(f.st, f.t, time.Now, nil)
		at := time.Now()
		recordRSS(s, at, telemetry.Buffer)
		stopWhileWaiting(t, s, holdWriter(t, f.st), func() { recordRSS(s, at, 10) })
		if n := f.count(t); n != telemetry.Buffer+10 {
			t.Errorf("count after stop = %d, want all %d requests stored", n, telemetry.Buffer+10)
		}
	})
}

func TestSinkRunNamesWhatAFailedStopLeft(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var fail atomic.Bool
		fail.Store(true)
		f := openTelemetryWith(t, failFlushes(&fail))
		s := telemetry.NewSink(f.st, f.t, time.Now, nil)
		at := time.Now()
		recordRSS(s, at, telemetry.Buffer)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- s.Run(ctx, func() {}) }()
		time.Sleep(telemetry.FlushInterval + time.Second)
		recordRSS(s, at, 10)
		cancel()
		err := <-done
		if !errors.Is(err, store.ErrStopping) {
			t.Fatalf("Run after an unknown commit = %v, want store.ErrStopping", err)
		}
		for _, want := range []string{"4096 requests", "10 more requests still buffered"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("Run's error %q does not name %q", err, want)
			}
		}
	})
}

func TestSinkRunReturnsTheLastFlushError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var fail atomic.Bool
		fail.Store(true)
		f := openTelemetryWith(t, failFlushes(&fail))
		s := telemetry.NewSink(f.st, f.t, time.Now, nil)
		r := rss(time.Now(), envKey, telemetry.ClassTV)
		s.Record(&r)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := s.Run(ctx, func() {}); !errors.Is(err, errCommit) {
			t.Errorf("Run after a failed last flush = %v, want the commit error", err)
		}
	})
}

// The sink beats its loop after every flush tick, with or without records.
func TestSinkBeatsAfterEveryFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := openTelemetry(t)
		s := telemetry.NewSink(f.st, f.t, time.Now, nil)
		var beats atomic.Int64
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- s.Run(ctx, func() { beats.Add(1) }) }()
		// Read between ticks, past a flush's batched commit.
		time.Sleep(telemetry.FlushInterval / 2)
		for i := range 10 {
			if i == 4 {
				r := rss(time.Now(), envKey, telemetry.ClassTV)
				s.Record(&r)
			}
			time.Sleep(telemetry.FlushInterval)
			synctest.Wait()
			if got := beats.Load(); got != int64(i+1) {
				t.Fatalf("beats after %d flush intervals = %d, want %d", i+1, got, i+1)
			}
		}
		cancel()
		if err := <-done; err != nil {
			t.Errorf("sink run: %v", err)
		}
	})
}
