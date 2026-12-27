package scout

import (
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/slogx/capture"
)

var errCorruptRow = fmt.Errorf("%w: table user.settings", bolttable.ErrCorrupt)

func readAt(version uint64) func() (filtersRead, error) {
	return func() (filtersRead, error) { return filtersRead{version: version}, nil }
}

func corruptRead() (filtersRead, error) { return filtersRead{}, errCorruptRow }

// TestHeldReadKeepsTheNewestVersion: a read that decoded an older version
// after a newer one was kept, as a read-only load that began before a save
// committed can, leaves the newer value held for a corrupt row.
func TestHeldReadKeepsTheNewestVersion(t *testing.T) {
	h := newHeldRead("unreadable", func(f *filtersRead) uint64 { return f.version })
	for _, v := range []uint64{2, 1} {
		if _, err := h.read(nil, policyHeld, readAt(v)); err != nil {
			t.Fatalf("read of version %d: %v", v, err)
		}
	}
	got, err := h.read(nil, policyHeld, corruptRead)
	if err != nil || got.version != 2 {
		t.Errorf("a corrupt read after versions 2 then 1 = version %d, %v; want the held 2", got.version, err)
	}
}

// TestHeldReadStrictRefusesTheHeldCopy: a strict read of a corrupt row
// answers its ErrCorrupt even while a copy is held, and a held read still
// answers the copy.
func TestHeldReadStrictRefusesTheHeldCopy(t *testing.T) {
	h := newHeldRead("unreadable", func(f *filtersRead) uint64 { return f.version })
	if _, err := h.read(nil, policyHeld, readAt(3)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.read(nil, policyStrict, corruptRead); !errors.Is(err, bolttable.ErrCorrupt) {
		t.Errorf("a strict read of the corrupt row = %v, want ErrCorrupt", err)
	}
	if got, err := h.read(nil, policyHeld, corruptRead); err != nil || got.version != 3 {
		t.Errorf("a held read of the corrupt row = version %d, %v; want the held 3", got.version, err)
	}
}

// TestHeldReadLogsOncePerTurnUnreadable: a read of an older version that
// the holder refuses is no evidence the table turned readable, so a corrupt
// row read before and after it logs one ERROR.
func TestHeldReadLogsOncePerTurnUnreadable(t *testing.T) {
	rec := capture.Default(t)
	h := newHeldRead("unreadable", func(f *filtersRead) uint64 { return f.version })
	reads := []func() (filtersRead, error){readAt(2), corruptRead, readAt(1), corruptRead}
	for i, read := range reads {
		if _, err := h.read(nil, policyHeld, read); err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
	}
	if n := rec.CountLevel(slog.LevelError, "unreadable"); n != 1 {
		t.Errorf("ERRORs logged = %d, want 1 for the one turn unreadable", n)
	}
}
