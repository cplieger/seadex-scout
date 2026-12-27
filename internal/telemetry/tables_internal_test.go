package telemetry

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
)

// ghostRequests is a telemetry store whose by_time index names request 2,
// which telemetry.requests lacks. bolttable writes an index with its table
// and Open's Verify repairs a stale entry, so the disagreement is built from
// a second table's index: ghost holds requests 1 to 3, requests only 1 and 3.
// Request 1 is key 7's use, request 3 key 9's.
func ghostRequests(t *testing.T) (*store.Store, *Tables) {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	tables, err := Declare(s)
	if err != nil {
		t.Fatal(err)
	}
	ghost, err := store.Define[uint64, requestRow](s, store.TableSpec{Namespace: store.NSTelemetry, Name: "ghost", Prefix: 0x3F}, bolttable.Uint64Key{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	ghostTime, err := bolttable.DefineIndex(ghost, "ghost.by_time", bolttable.IndexOptions{Version: 1}, timeEntries)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "seadex-scout.db"), s, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	base := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	keys := map[uint64]uint64{1: 7, 2: 7, 3: 9}
	err = st.Write(t.Context(), OpFlush, func(tx *store.Tx) error {
		for id := uint64(1); id <= 3; id++ {
			row := requestRow{Kind: kindRequest, At: store.MillisOf(base.Add(time.Duration(id) * time.Minute)), KeyID: keys[id]}
			if err := ghost.Put(tx.Tx, id, &row); err != nil {
				return err
			}
			if id != 2 {
				if err := tables.requests.Put(tx.Tx, id, &row); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	broken := *tables
	broken.byTime = ghostTime
	return st, &broken
}

// TestSinceMissingRequest pins that a by_time entry naming an absent
// request fails the scan as a corrupt telemetry.requests, never smaller
// counts.
func TestSinceMissingRequest(t *testing.T) {
	st, tables := ghostRequests(t)
	var n int
	err := st.View(t.Context(), func(r *bolttable.ReadTx) error {
		return tables.Since(r, time.Time{}, func(*Record) (bool, error) {
			n++
			return true, nil
		})
	})
	if !errors.Is(err, bolttable.ErrCorrupt) {
		t.Fatalf("err = %v after %d rows; want ErrCorrupt", err, n)
	}
	if c := st.Corrupt(); !slices.Equal(c, []string{"telemetry.requests"}) {
		t.Errorf("corrupt = %v, want [telemetry.requests]", c)
	}
}

// TestLastUsesMissingRequest pins that LastUses meeting a by_time entry
// with no row fails as a corrupt telemetry.requests rather than answering
// an older use of the key, while a found row of another key is passed over.
func TestLastUsesMissingRequest(t *testing.T) {
	st, tables := ghostRequests(t)
	var used map[uint64]time.Time
	err := st.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		used, err = tables.LastUses(r, []uint64{7})
		return err
	})
	if !errors.Is(err, bolttable.ErrCorrupt) {
		t.Fatalf("err = %v, used %v; want ErrCorrupt", err, used)
	}
	if c := st.Corrupt(); !slices.Equal(c, []string{"telemetry.requests"}) {
		t.Errorf("corrupt = %v, want [telemetry.requests]", c)
	}
}
