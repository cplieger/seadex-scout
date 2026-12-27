package telemetry

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/httpclient"
	"github.com/cplieger/seadex-scout/internal/store"
)

// OpCalls is the op of the call folder's flush: one small observe write
// grouped through Batch.
var OpCalls = store.Op{Name: "telemetry.calls", Kind: store.KindObserve, Batch: true}

// Failure is the class of a failed call.
type Failure string

// The failure classes.
const (
	FailureTransient Failure = "transient"
	FailurePermanent Failure = "permanent"
	FailureAuth      Failure = "auth"
	FailureRateLimit Failure = "rate_limit"
	FailureTooLarge  Failure = "too_large"
)

// LatencyBounds are the upper bounds, inclusive, of an attempt's latency
// buckets; one more bucket counts every attempt above the last.
var LatencyBounds = [...]time.Duration{
	100 * time.Millisecond, 300 * time.Millisecond, time.Second,
	3 * time.Second, 10 * time.Second, 30 * time.Second,
}

// Buckets is how many latency buckets a row holds.
const Buckets = len(LatencyBounds) + 1

// failureCounts counts failed calls by class.
type failureCounts struct {
	Transient int64 `json:"transient,omitempty"`
	Permanent int64 `json:"permanent,omitempty"`
	Auth      int64 `json:"auth,omitempty"`
	RateLimit int64 `json:"rate_limit,omitempty"`
	TooLarge  int64 `json:"too_large,omitempty"`
}

func (f *failureCounts) count(class Failure) {
	switch class {
	case FailureTransient:
		f.Transient++
	case FailurePermanent:
		f.Permanent++
	case FailureAuth:
		f.Auth++
	case FailureRateLimit:
		f.RateLimit++
	case FailureTooLarge:
		f.TooLarge++
	}
}

func (f *failureCounts) add(o *failureCounts) {
	f.Transient += o.Transient
	f.Permanent += o.Permanent
	f.Auth += o.Auth
	f.RateLimit += o.RateLimit
	f.TooLarge += o.TooLarge
}

// bucketRow is one upstream's calls in one hour as the store keeps it.
// Retries are the tries after a call's first, and Waits the retries that
// waited out a 429.
type bucketRow struct {
	Failures failureCounts  `json:"failures,omitzero"`
	Latency  [Buckets]int64 `json:"latency"`
	Calls    int64          `json:"calls"`
	Attempts int64          `json:"attempts"`
	Retries  int64          `json:"retries,omitempty"`
	Waits    int64          `json:"waits,omitempty"`
}

func (*bucketRow) Canonicalize() {}

func (b *bucketRow) add(o *bucketRow) {
	b.Failures.add(&o.Failures)
	for i := range b.Latency {
		b.Latency[i] += o.Latency[i]
	}
	b.Calls += o.Calls
	b.Attempts += o.Attempts
	b.Retries += o.Retries
	b.Waits += o.Waits
}

func (b *bucketRow) attempt(d time.Duration) {
	b.Attempts++
	i := 0
	for i < len(LatencyBounds) && d > LatencyBounds[i] {
		i++
	}
	b.Latency[i]++
}

// bucketKey is an hour and an upstream. The hour leads, so the prune's
// range over the oldest hours is one scan from the table's start.
type bucketKey struct {
	Upstream string
	Hour     store.Millis
}

type bucketKeyCodec struct{}

func (bucketKeyCodec) Version() uint32 { return 1 }

func (bucketKeyCodec) AppendKey(dst []byte, k bucketKey) []byte {
	return append(binary.BigEndian.AppendUint64(dst, uint64(k.Hour)), k.Upstream...) //nolint:gosec // an hour is after the epoch
}

func (bucketKeyCodec) ParseKey(b []byte) (bucketKey, error) {
	if len(b) <= 8 {
		return bucketKey{}, fmt.Errorf("call bucket key is %d bytes, not an hour and an upstream", len(b))
	}
	return bucketKey{Hour: store.Millis(binary.BigEndian.Uint64(b)), Upstream: string(b[8:])}, nil //nolint:gosec // the bits AppendKey wrote
}

var _ bolttable.KeyCodec[bucketKey] = bucketKeyCodec{}

// addBuckets adds each delta to its stored row. It reads every row it
// writes inside tx, so a Batch that re-runs it adds each delta once.
func (t *Tables) addBuckets(tx *store.Tx, deltas map[bucketKey]*bucketRow) error {
	for k, d := range deltas {
		row, _, err := t.buckets.Get(tx.Read(), k)
		if err != nil {
			return err
		}
		row.add(d)
		if err := t.buckets.Put(tx.Tx, k, &row); err != nil {
			return err
		}
	}
	return nil
}

// keptFrom is the first millisecond of the kept window at now: an hour
// that started before it is pruned, and the read leaves it out.
func keptFrom(now time.Time) store.Millis { return store.MillisOf(now.Add(-Kept)) }

// PruneCalls is telemetry.call_buckets' retention function: it deletes the
// rows of the hours that started more than Kept before now, up to
// pruneBatch rows.
func (t *Tables) PruneCalls(tx *store.Tx, now time.Time) (more bool, err error) {
	cutoff := keptFrom(now)
	if cutoff <= 0 {
		return false, nil
	}
	keys := make([]bucketKey, 0, pruneBatch)
	err = t.buckets.Scan(tx.Read(), bolttable.Range{To: be64(uint64(cutoff))}, func(k bucketKey, _ *bucketRow) (bool, error) {
		if len(keys) == pruneBatch {
			more = true
			return false, nil
		}
		keys = append(keys, k)
		return true, nil
	})
	if err != nil {
		return false, err
	}
	for _, k := range keys {
		if _, err := t.buckets.Delete(tx.Tx, k); err != nil {
			return false, err
		}
	}
	return more, nil
}

// CallBucket is one upstream's calls in one hour.
type CallBucket struct {
	Hour     time.Time
	Failures map[Failure]int64
	Upstream string
	Latency  [Buckets]int64
	Calls    int64
	Attempts int64
	Retries  int64
	Waits    int64
}

func (b *bucketRow) bucket(k bucketKey) CallBucket {
	failures := map[Failure]int64{}
	for class, n := range map[Failure]int64{
		FailureTransient: b.Failures.Transient, FailurePermanent: b.Failures.Permanent,
		FailureAuth: b.Failures.Auth, FailureRateLimit: b.Failures.RateLimit, FailureTooLarge: b.Failures.TooLarge,
	} {
		if n != 0 {
			failures[class] = n
		}
	}
	return CallBucket{
		Upstream: k.Upstream, Hour: k.Hour.Time(), Failures: failures, Latency: b.Latency,
		Calls: b.Calls, Attempts: b.Attempts, Retries: b.Retries, Waits: b.Waits,
	}
}

// UpstreamCalls reads upstream's buckets of the window kept at now, the
// hours that started at most Kept before it, oldest first: a stored hour
// PruneCalls would delete at now is left out.
func (t *Tables) UpstreamCalls(r *bolttable.ReadTx, upstream string, now time.Time) ([]CallBucket, error) {
	out := []CallBucket{}
	err := t.buckets.Scan(r, bolttable.Range{From: be64(uint64(max(keptFrom(now), 0)))}, func(k bucketKey, v *bucketRow) (bool, error) {
		if k.Upstream == upstream {
			out = append(out, v.bucket(k))
		}
		return true, nil
	})
	return out, err
}

// Folder folds the outbound clients' calls into hourly buckets per
// upstream and writes them to telemetry.call_buckets when flushed. Its
// observers are safe for concurrent calls, and a nil *Folder observes
// nothing.
type Folder struct {
	st      *store.Store
	tables  *Tables
	now     func() time.Time
	pending map[bucketKey]*bucketRow
	mu      sync.Mutex
}

// NewFolder returns a folder writing to t on st, whose buckets are the
// hours of now.
func NewFolder(st *store.Store, t *Tables, now func() time.Time) *Folder {
	return &Folder{st: st, tables: t, now: now, pending: map[bucketKey]*bucketRow{}}
}

// Calls is the observer of a client's Do or GetBytes calls to upstream,
// passed with httpclient.WithObserver: each attempt counts with its
// latency, and each call with its failure class.
func (f *Folder) Calls(upstream string) httpclient.Observer {
	if f == nil {
		return httpclient.Observer{}
	}
	return httpclient.Observer{
		Attempt: func(a httpclient.Attempt) {
			f.fold(upstream, func(b *bucketRow) {
				b.attempt(a.Duration)
				if a.Wait > 0 && a.Status == http.StatusTooManyRequests {
					b.Waits++
				}
			})
		},
		Outcome: func(o httpclient.Outcome) {
			f.fold(upstream, func(b *bucketRow) {
				b.Calls++
				b.Retries += int64(max(o.Attempts-1, 0))
				if class, failed := classify(o.Err, 0); failed {
					b.Failures.count(class)
				}
			})
		},
	}
}

// Transport returns a transport over next that sends each request once
// and counts it as one call to upstream, a response of 400 or more a
// failure. It is the observed transport of a client that retries above it
// (arrapi through WithHTTPClient), so each of that client's tries is a
// call here.
func (f *Folder) Transport(upstream string, next http.RoundTripper) http.RoundTripper {
	if f == nil {
		return next
	}
	// One try per round trip makes each Attempt its call's whole outcome; an
	// Outcome alone carries no status and, under concurrent round trips,
	// cannot be paired with its Attempt.
	return httpclient.NewRetryRoundTripper(next, httpclient.TransportConfig{
		MaxAttempts: -1,
		Observer: httpclient.Observer{Attempt: func(a httpclient.Attempt) {
			f.fold(upstream, func(b *bucketRow) {
				b.Calls++
				b.attempt(a.Duration)
				if class, failed := classify(a.Err, a.Status); failed {
					b.Failures.count(class)
				}
			})
		}},
	})
}

func (f *Folder) fold(upstream string, fn func(*bucketRow)) {
	k := bucketKey{Upstream: upstream, Hour: store.MillisOf(f.now().Truncate(time.Hour))}
	f.mu.Lock()
	defer f.mu.Unlock()
	b := f.pending[k]
	if b == nil {
		b = &bucketRow{}
		f.pending[k] = b
	}
	fn(b)
}

// Flush writes the calls folded since the last flush. A failed write keeps
// them for the next.
func (f *Folder) Flush(ctx context.Context) error {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	deltas := f.pending
	f.pending = map[bucketKey]*bucketRow{}
	f.mu.Unlock()
	if len(deltas) == 0 {
		return nil
	}
	err := f.st.Write(ctx, OpCalls, func(tx *store.Tx) error { return f.tables.addBuckets(tx, deltas) })
	if err == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, d := range deltas {
		if b := f.pending[k]; b != nil {
			d.add(b)
		}
		f.pending[k] = d
	}
	return fmt.Errorf("telemetry: calls of %d upstream hours not written: %w", len(deltas), err)
}

// classify is the class of a call that ended with err or, from a transport,
// with status; failed is false for a success and for a call its own caller
// cancelled, which says nothing about the upstream. Classes come from
// httpclient's error types and the status, never the error's text.
func classify(err error, status int) (class Failure, failed bool) {
	switch {
	case err == nil && status < http.StatusBadRequest, errors.Is(err, context.Canceled):
		return "", false
	case httpclient.CauseOf(err) == httpclient.CauseTooLarge:
		return FailureTooLarge, true
	case status == http.StatusTooManyRequests || errors.Is(err, httpclient.ErrRateLimited):
		return FailureRateLimit, true
	case status == http.StatusUnauthorized || status == http.StatusForbidden,
		errors.Is(err, httpclient.ErrUnauthorized), errors.Is(err, httpclient.ErrForbidden):
		return FailureAuth, true
	case err == nil && httpclient.IsRetryableStatus(status),
		err != nil && (httpclient.IsTransient(err) || httpclient.CauseOf(err) == httpclient.CauseTimeout):
		return FailureTransient, true
	}
	return FailurePermanent, true
}
