package telemetry

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The sink's sizes.
const (
	// Buffer is how many records wait for a flush; a record past it is dropped
	// and counted, so the request path never waits on the store.
	Buffer = 4096
	// FlushInterval is how often the sink writes what it buffered.
	FlushInterval = 2 * time.Second
	// observeEvery is the gap between two observations, so a deadline that
	// turns on time alone is seen within it.
	observeEvery = time.Minute
)

// Lease is the sink loop's health lease: a flush tick, then a flush's write
// and an observation's read and write.
var Lease = health.Lease{Interval: FlushInterval, Cycles: 1, Timeout: store.WriteAllowance, Attempts: 3}

var opObserve = store.Op{Name: "telemetry.observe", Kind: store.KindObserve}

// ObserveFunc observes what the records feed at the flush's time now, from
// sum, inside a small write of its own.
type ObserveFunc func(tx *store.Tx, sum *Summary, now time.Time) error

// Sink buffers request records and flushes them to the store.
type Sink struct {
	// lastObserved and pending are read and written by Run's goroutine only.
	lastObserved time.Time
	st           *store.Store
	tables       *Tables
	now          func() time.Time
	observe      ObserveFunc
	ch           chan Request
	pending      []Request
	dropped      atomic.Int64
}

// NewSink returns a sink writing to t on st. now is the flushes' and the
// observations' time; it must be the clock that stamps the records (nil is
// time.Now). A non-nil observe runs after the first flush and then once a
// minute of now. The Summary it is given is read outside the store's writer,
// and its write is its own, so its failure never loses the records.
func NewSink(st *store.Store, t *Tables, now func() time.Time, observe ObserveFunc) *Sink {
	if now == nil {
		now = time.Now
	}
	return &Sink{st: st, tables: t, now: now, observe: observe, ch: make(chan Request, Buffer)}
}

// Record buffers a copy of r without blocking; a full buffer drops it and
// counts it for the next flush's dropped row.
func (s *Sink) Record(r *Request) {
	select {
	case s.ch <- *r:
	default:
		s.dropped.Add(1)
	}
}

// Run flushes every FlushInterval until ctx is done, calling beat after each
// of those flushes, then flushes until nothing is left. It returns the error
// of a final flush that failed, which names the records it could not write
// and those still buffered. A failed flush before ctx is done keeps its
// records for the next. Records handed to Record after Run returned are
// lost.
func (s *Sink) Run(ctx context.Context, beat func()) error {
	tick := time.NewTicker(FlushInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return s.flushAll(context.WithoutCancel(ctx))
		case <-tick.C:
			if err := s.flush(ctx, s.now()); err != nil {
				slog.Warn("telemetry flush failed; its requests wait for the next flush", "error", err)
			}
			beat()
		}
	}
}

// flush writes the pending and buffered records, at most Buffer, and the
// dropped count. A failed write keeps them for the next flush, so only a
// full channel ever counts a record as dropped.
func (s *Sink) flush(ctx context.Context, now time.Time) error {
	recs := s.drain(s.pending)
	dropped := s.dropped.Swap(0)
	var err error
	if len(recs) > 0 || dropped > 0 {
		err = s.st.Write(ctx, OpFlush, func(tx *store.Tx) error { return s.tables.Append(tx, recs, dropped, now) })
		s.pending = nil
		if err != nil {
			s.pending = recs
			s.dropped.Add(dropped)
			err = fmt.Errorf("telemetry: %d requests and %d dropped not written: %w", len(recs), dropped, err)
		}
	}
	s.observeAt(ctx, now)
	return err
}

// flushAll flushes until the pending records and the buffer are empty, or
// a flush fails.
func (s *Sink) flushAll(ctx context.Context) error {
	for {
		if err := s.flush(ctx, s.now()); err != nil {
			return fmt.Errorf("%w; %d more requests still buffered", err, len(s.ch))
		}
		if len(s.ch) == 0 {
			return nil
		}
	}
}

func (s *Sink) observeAt(ctx context.Context, now time.Time) {
	if s.observe == nil || (!s.lastObserved.IsZero() && now.Sub(s.lastObserved) < observeEvery) {
		return
	}
	s.lastObserved = now
	var sum Summary
	err := s.st.View(ctx, func(r *bolttable.ReadTx) error {
		var err error
		sum, err = s.tables.Summarize(r, now)
		return err
	})
	if err == nil {
		err = s.st.Write(ctx, opObserve, func(tx *store.Tx) error { return s.observe(tx, &sum, now) })
	}
	if err != nil {
		slog.Warn("telemetry observation failed", "error", err)
	}
}

// drain appends buffered records to out until it holds Buffer, so one flush
// stays a small write.
func (s *Sink) drain(out []Request) []Request {
	for len(out) < Buffer {
		select {
		case r := <-s.ch:
			out = append(out, r)
		default:
			return out
		}
	}
	return out
}
