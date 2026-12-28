package accounts_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/access/account"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/accounts"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
)

// TestPruneLogBeforeSubMillisecond prunes with a Before that carries a
// sub-millisecond part: an entry stored at that Before's whole millisecond is
// before it and must go.
func TestPruneLogBeforeSubMillisecond(t *testing.T) {
	o := openFresh(t)
	ctx := t.Context()
	e := account.LogEntry{At: t0, Class: account.LogClassChange, Event: account.Event{At: t0, Kind: account.EventPasswordSet}}
	if err := o.s.AppendLog(ctx, &e); err != nil {
		t.Fatal(err)
	}
	n, err := o.s.PruneLog(ctx, account.LogPrune{Class: account.LogClassChange, Before: t0.Add(500 * time.Microsecond), Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("PruneLog removed %d, want 1", n)
	}
}

var opPutLog = store.Op{Name: "test.log", Kind: store.KindAction}

// TestListLogCorruptIP: a stored entry whose IP does not parse is a corrupt
// row of security.log, so ListLog answers ErrCorrupt and the store counts
// security.log corrupt.
func TestListLogCorruptIP(t *testing.T) {
	o := openFresh(t)
	err := o.st.Write(t.Context(), opPutLog, func(tx *store.Tx) error {
		return accounts.PutLogIP(tx, o.t, 1, "not-an-ip")
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.s.ListLog(t.Context(), account.LogRange{Limit: 10}); !errors.Is(err, bolttable.ErrCorrupt) {
		t.Errorf("ListLog = %v, want ErrCorrupt", err)
	}
	if got, want := o.st.Corrupt(), []string{"security.log"}; !slices.Equal(got, want) {
		t.Errorf("Corrupt() = %q, want %q", got, want)
	}
}

// TestPruneLogCorruptAt: an age prune meeting a by_class entry whose stored
// At is not 8 bytes answers ErrCorrupt naming security.log, and the store
// counts security.log corrupt.
func TestPruneLogCorruptAt(t *testing.T) {
	o := openFresh(t)
	ctx := t.Context()
	e := account.LogEntry{At: t0, Class: account.LogClassChange, Event: account.Event{At: t0, Kind: account.EventPasswordSet}}
	if err := o.s.AppendLog(ctx, &e); err != nil {
		t.Fatal(err)
	}
	shortenLiveLogAt(t, o.path, e.Event.Seq, t0)
	_, err := o.s.PruneLog(ctx, account.LogPrune{Class: account.LogClassChange, Before: t0.Add(time.Hour), Limit: 10})
	if !errors.Is(err, bolttable.ErrCorrupt) {
		t.Errorf("PruneLog = %v, want ErrCorrupt", err)
	}
	if got, want := o.st.Corrupt(), []string{"security.log"}; !slices.Equal(got, want) {
		t.Errorf("Corrupt() = %q, want %q", got, want)
	}
}

// shortenLiveLogAt cuts the stored At of entry seq's by_class entry from 8
// bytes to 4, in the file of a store that is open: Open's verify rebuilds an
// index entry changed while the store was closed, and bbolt reads through a
// shared mmap, so a write to the file is seen without a reopen. A non-unique
// entry's stored key ends 0x00 0x01 and the big-endian primary key, its value
// the big-endian At millis; bbolt's leaf element header (flags, pos, ksize,
// vsize, little-endian uint32s) places the key at its own offset plus pos.
func shortenLiveLogAt(t *testing.T, path string, seq uint64, at time.Time) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tail := binary.BigEndian.AppendUint64(append([]byte{0x00, 0x01}, binary.BigEndian.AppendUint64(nil, seq)...), uint64(at.UnixMilli()))
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	le := binary.LittleEndian
	cut := 0
	for off := 0; ; {
		i := bytes.Index(b[off:], tail)
		if i < 0 {
			break
		}
		keyEnd := off + i + len(tail) - 8
		for h := max(0, off+i-4096); h+16 <= off+i; h++ {
			pos, ksize, vsize := int(le.Uint32(b[h+4:])), int(le.Uint32(b[h+8:])), le.Uint32(b[h+12:])
			if vsize == 8 && ksize >= 10 && h+pos+ksize == keyEnd {
				if _, err := f.WriteAt(le.AppendUint32(nil, 4), int64(h+12)); err != nil {
					t.Fatal(err)
				}
				cut++
			}
		}
		off += i + len(tail)
	}
	if cut == 0 {
		t.Fatalf("no by_class entry for seq %d in %s", seq, path)
	}
}
