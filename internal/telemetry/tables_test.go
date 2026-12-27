package telemetry_test

import (
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/telemetry"
)

var t0 = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

func TestPrune(t *testing.T) {
	f := openTelemetry(t)
	now := t0
	old := make([]telemetry.Request, 1001)
	for i := range old {
		old[i] = rss(now.Add(-telemetry.Kept-time.Millisecond), envKey, telemetry.ClassTV)
	}
	f.appendAt(t, old, 0, now.Add(-telemetry.Kept-time.Millisecond))
	f.appendAt(t, []telemetry.Request{rss(now.Add(-telemetry.Kept), envKey, telemetry.ClassTV)}, 0, now.Add(-telemetry.Kept))
	f.appendAt(t, []telemetry.Request{rss(now, envKey, telemetry.ClassTV)}, 0, now)

	prune := func() bool {
		t.Helper()
		var more bool
		err := f.st.Write(t.Context(), store.OpCarePrune, func(tx *store.Tx) error {
			var err error
			more, err = f.t.Prune(tx, now)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return more
	}
	if !prune() {
		t.Error("the first call over 1,001 expired rows answered no more, want more")
	}
	if n := f.count(t); n != 3 {
		t.Errorf("count after the first call = %d, want 3 (1,000 deleted)", n)
	}
	if prune() {
		t.Error("the second call answered more, want done")
	}
	if n := f.count(t); n != 2 {
		t.Errorf("count after the second call = %d, want the rows of exactly 14 days and younger", n)
	}
	for _, rec := range f.records(t) {
		if rec.At.Before(now.Add(-telemetry.Kept)) {
			t.Errorf("kept a row from %v, older than 14 days", rec.At)
		}
	}
}

func TestPruneKeepsAtMostAHundredThousandRows(t *testing.T) {
	f := openTelemetry(t)
	now := t0
	oldest := rss(now.Add(-time.Hour), telemetry.Key{ID: 9}, telemetry.ClassMovies)
	young := make([]telemetry.Request, 100_000)
	for i := range young {
		young[i] = rss(now, envKey, telemetry.ClassTV)
	}
	f.appendAt(t, append([]telemetry.Request{oldest}, young...), 0, now)

	var more bool
	err := f.st.Write(t.Context(), store.OpCarePrune, func(tx *store.Tx) error {
		var err error
		more, err = f.t.Prune(tx, now)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if more {
		t.Error("Prune answered more with the table at its cap, want done")
	}
	if n := f.count(t); n != 100_000 {
		t.Errorf("count after Prune over 100,001 young rows = %d, want 100,000", n)
	}
	err = f.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		return f.t.Since(r, time.Time{}, func(rec *telemetry.Record) (bool, error) {
			if rec.Key == oldest.Key {
				t.Errorf("the oldest row %+v is still stored, want it removed", rec)
			}
			return false, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}

// prune runs one retention call at now and answers its more.
func (f *fixture) prune(t *testing.T, now time.Time) bool {
	t.Helper()
	var more bool
	err := f.st.Write(t.Context(), store.OpCarePrune, func(tx *store.Tx) error {
		var err error
		more, err = f.t.Prune(tx, now)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return more
}

func TestPruneOverTheCapDeletesABatchAtATime(t *testing.T) {
	f := openTelemetry(t)
	young := make([]telemetry.Request, 100_000+1000+1)
	for i := range young {
		young[i] = rss(t0, envKey, telemetry.ClassTV)
	}
	f.appendAt(t, young, 0, t0)

	if !f.prune(t, t0) {
		t.Error("the first call over 101,001 young rows answered done, want more")
	}
	if n := f.count(t); n != 100_001 {
		t.Errorf("count after the first call = %d, want 100,001 (1,000 deleted)", n)
	}
	if f.prune(t, t0) {
		t.Error("the second call answered more, want done")
	}
	if n := f.count(t); n != 100_000 {
		t.Errorf("count after the second call = %d, want 100,000", n)
	}
}

func TestPruneSharesOneBatchBetweenAgeAndCap(t *testing.T) {
	f := openTelemetry(t)
	expired := make([]telemetry.Request, 500)
	for i := range expired {
		expired[i] = rss(t0.Add(-telemetry.Kept-time.Hour), envKey, telemetry.ClassTV)
	}
	f.appendAt(t, expired, 0, t0.Add(-telemetry.Kept-time.Hour))
	young := make([]telemetry.Request, 100_000+600)
	for i := range young {
		young[i] = rss(t0, envKey, telemetry.ClassTV)
	}
	f.appendAt(t, young, 0, t0)

	if !f.prune(t, t0) {
		t.Error("the first call over 500 expired rows and 600 over the cap answered done, want more")
	}
	if n := f.count(t); n != 100_100 {
		t.Errorf("count after the first call = %d, want 100,100 (500 expired and 500 over the cap deleted)", n)
	}
	if f.prune(t, t0) {
		t.Error("the second call answered more, want done")
	}
	if n := f.count(t); n != 100_000 {
		t.Errorf("count after the second call = %d, want 100,000", n)
	}
}

func TestPruneDropsDroppedRows(t *testing.T) {
	f := openTelemetry(t)
	f.appendAt(t, nil, 4, t0.Add(-telemetry.Kept-time.Hour))
	err := f.st.Write(t.Context(), store.OpCarePrune, func(tx *store.Tx) error {
		_, err := f.t.Prune(tx, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.count(t); n != 0 {
		t.Errorf("count = %d, want the expired dropped row deleted", n)
	}
}

func TestSummarize(t *testing.T) {
	now := t0
	key7 := telemetry.Key{ID: 7}
	summarize := func(t *testing.T, recs []telemetry.Request, dropped int64) telemetry.Summary {
		t.Helper()
		f := openTelemetry(t)
		f.appendAt(t, recs, dropped, now.Add(-time.Minute))
		var s telemetry.Summary
		err := f.st.View(t.Context(), func(r *bolttable.ReadTx) error {
			var err error
			s, err = f.t.Summarize(r, now)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	with := func(r telemetry.Request, mod func(*telemetry.Request)) telemetry.Request {
		mod(&r)
		return r
	}

	t.Run("qualifying reads per key and class, oldest first", func(t *testing.T) {
		a, b, c := now.Add(-3*time.Hour), now.Add(-2*time.Hour), now.Add(-time.Hour)
		search := with(rss(c, key7, telemetry.ClassMovies), func(r *telemetry.Request) {
			r.Function, r.Query = telemetry.FunctionSearch, "Frieren"
		})
		s := summarize(t, []telemetry.Request{rss(b, envKey, telemetry.ClassTV), search, rss(a, envKey, telemetry.ClassTV)}, 0)
		tv := telemetry.Pair{Key: envKey, Class: telemetry.ClassTV}
		movies := telemetry.Pair{Key: key7, Class: telemetry.ClassMovies}
		if got := s.Reads[tv]; !slices.EqualFunc(got, []time.Time{a, b}, time.Time.Equal) {
			t.Errorf("env TV reads = %v, want [%v %v]", got, a, b)
		}
		if got := s.Reads[movies]; !slices.EqualFunc(got, []time.Time{c}, time.Time.Equal) {
			t.Errorf("key 7 Movies reads = %v, want [%v]", got, c)
		}
		if len(s.Reads) != 2 {
			t.Errorf("pairs = %v, want two", s.Reads)
		}
	})

	t.Run("requests that are not reads do not count", func(t *testing.T) {
		at := now.Add(-time.Hour)
		read := rss(at, envKey, telemetry.ClassTV)
		s := summarize(t, []telemetry.Request{
			with(read, func(r *telemetry.Request) { r.Function, r.Class = telemetry.FunctionCaps, telemetry.ClassNone }),
			with(read, func(r *telemetry.Request) { r.Function = telemetry.FunctionCaps }),
			with(read, func(r *telemetry.Request) { r.Class = telemetry.ClassNone }),
			with(read, func(r *telemetry.Request) { r.Outcome, r.Reason = telemetry.OutcomeRejected, telemetry.ReasonABPasskey }),
			with(read, func(r *telemetry.Request) {
				r.Outcome, r.Reason = telemetry.OutcomeFault, telemetry.ReasonUpstreamFailed
			}),
			with(read, func(r *telemetry.Request) { r.Key = telemetry.Key{} }),
		}, 3)
		if len(s.Reads) != 0 {
			t.Errorf("reads = %v, want none from caps, class none, a rejection, a fault or no key", s.Reads)
		}
	})

	t.Run("bad keys in the last 24 hours", func(t *testing.T) {
		bad := func(at time.Time) telemetry.Request {
			return telemetry.Request{
				At: at, Scope: "nyaa", Function: telemetry.FunctionRSS, Class: telemetry.ClassTV,
				Outcome: telemetry.OutcomeRejected, Reason: telemetry.ReasonBadKey,
			}
		}
		noScope := bad(now.Add(-time.Hour))
		noScope.Reason = telemetry.ReasonNoScope
		s := summarize(t, []telemetry.Request{bad(now.Add(-25 * time.Hour)), bad(now.Add(-23 * time.Hour)), bad(now.Add(-time.Minute)), noScope}, 0)
		if s.BadKey24h != 2 {
			t.Errorf("BadKey24h = %d, want the two bad keys inside the day", s.BadKey24h)
		}
	})

	t.Run("a truncation in the last 24 hours", func(t *testing.T) {
		truncated := func(at time.Time) telemetry.Request {
			return with(rss(at, envKey, telemetry.ClassTV), func(r *telemetry.Request) { r.Truncated = true })
		}
		if s := summarize(t, []telemetry.Request{truncated(now.Add(-25 * time.Hour))}, 0); s.Truncated24h {
			t.Error("Truncated24h after a truncation 25 h ago, want false")
		}
		if s := summarize(t, []telemetry.Request{truncated(now.Add(-23 * time.Hour))}, 0); !s.Truncated24h {
			t.Error("Truncated24h false after a truncation 23 h ago, want true")
		}
	})
}
