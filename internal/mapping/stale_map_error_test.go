package mapping

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestStaleMapError_ErrorMessage pins the documented message-text contract of
// Error()'s WRAPPED-CAUSE branch: the message carries the cause text after the
// stale-map parenthetical, and the cause-less form leaks no ": <nil>".
func TestStaleMapError_ErrorMessage(t *testing.T) {
	withCause := &StaleMapError{
		cause:   errors.New("boom"),
		msg:     "refresh failed",
		age:     90 * time.Second,
		records: 3,
	}
	want := "mapping: refresh failed, using stale map (3 records, fetched 1m30s ago): boom"
	if got := withCause.Error(); got != want {
		t.Errorf("Error() with cause = %q, want %q", got, want)
	}
	noCause := &StaleMapError{msg: "refresh checksum mismatch", age: 90 * time.Second, records: 3}
	want = "mapping: refresh checksum mismatch, using stale map (3 records, fetched 1m30s ago)"
	if got := noCause.Error(); got != want {
		t.Errorf("Error() without cause = %q, want %q", got, want)
	}
}

// TestStaleMapError_UnwrapExposesCause pins the errors.Is/As chain through the
// wrapped refresh failure: a caller can classify the underlying cause (e.g.
// context.DeadlineExceeded during shutdown) through the StaleMapError wrapper,
// and a cause-less one unwraps to nil.
func TestStaleMapError_UnwrapExposesCause(t *testing.T) {
	cause := context.DeadlineExceeded
	err := fmt.Errorf("load: %w", &StaleMapError{cause: cause, msg: "refresh failed"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Error("errors.Is through StaleMapError = false, want true (Unwrap must expose the cause)")
	}
	if got := (&StaleMapError{msg: "refresh checksum mismatch"}).Unwrap(); got != nil {
		t.Errorf("Unwrap() with no cause = %v, want nil", got)
	}
}

// TestStaleMapError_LogAttrs pins the structured degradation pairs the scout cycle
// appends to its degraded-cycle log line (scout.go consumes LogAttrs via
// errors.AsType): key order and value types are pinned.
func TestStaleMapError_LogAttrs(t *testing.T) {
	e := &StaleMapError{msg: "refresh failed", age: 90 * time.Second, records: 7}
	got := e.LogAttrs()
	want := []any{"stale_reason", "refresh failed", "stale_age_seconds", 90.0, "stale_records", 7}
	if len(got) != len(want) {
		t.Fatalf("LogAttrs() len = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("LogAttrs()[%d] = %v (%T), want %v (%T)", i, got[i], got[i], want[i], want[i])
		}
	}
}

// TestStaleOrFail_recordsReportIndexedCount pins that stale_records is the size
// of the map consumers actually receive (NewIndex's deduplicated, positive-ID
// view), not the raw persisted row count. A cache written by a pre-deduplication
// version can carry duplicate and non-positive rows, so the raw length would
// over-report against Index.Len() and scout's usable_records on
// the same degraded-cycle log line.
func TestStaleOrFail_recordsReportIndexedCount(t *testing.T) {
	prev := &Cache{
		FetchedAt: time.Now().Add(-90 * time.Second),
		Records: []Record{
			{AniListID: 1, TvdbID: 100},
			{AniListID: 1, TvdbID: 101},
			{AniListID: 0, TvdbID: 102},
		},
	}
	next, err := unused().staleOrFail(prev, "refresh failed", errors.New("boom"), errors.New("mapping: no cache"))
	stale, ok := errors.AsType[*StaleMapError](err)
	if !ok {
		t.Fatalf("staleOrFail error = %v, want a *StaleMapError over a usable cache", err)
	}
	if got := NewIndex(Source{Records: next.Records}).Len(); got != 1 {
		t.Errorf("returned stale map indexes %d records, want 1", got)
	}
	if stale.records != 1 {
		t.Errorf("stale_records = %d, want 1 (the indexed size, not the %d persisted rows)", stale.records, len(prev.Records))
	}
	if !strings.Contains(stale.Error(), "(1 records,") {
		t.Errorf("StaleMapError text = %q, want the indexed record count", stale.Error())
	}
}
