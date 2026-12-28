package boltstore

import (
	"context"

	"github.com/cplieger/bolttable"
)

// Reader is the store's read-only handle, for the packages that hold the
// store only to read: it has no write and hands out no *Store, so a
// holder's writes go through the package that owns each one.
type Reader struct{ st *Store }

// Reader returns the read-only handle over st.
func (st *Store) Reader() *Reader { return &Reader{st: st} }

// View is (*Store).View.
func (r *Reader) View(ctx context.Context, fn func(*bolttable.ReadTx) error) error {
	return r.st.View(ctx, fn)
}

// SeqHead is (*Store).SeqHead.
func (r *Reader) SeqHead(tx *bolttable.ReadTx) (uint64, error) { return r.st.SeqHead(tx) }

// Epoch is (*Store).Epoch.
func (r *Reader) Epoch() [16]byte { return r.st.Epoch() }

// LastRestore is (*Store).LastRestore.
func (r *Reader) LastRestore(tx *bolttable.ReadTx) (rec RestoreRecord, found bool, err error) {
	return r.st.LastRestore(tx)
}

// Inspect is (*Store).Inspect.
func (r *Reader) Inspect(ctx context.Context) (bolttable.VerifyReport, error) {
	return r.st.Inspect(ctx)
}

// Snapshot is (*Store).Snapshot.
func (r *Reader) Snapshot(ctx context.Context) (path string, remove func(), err error) {
	return r.st.Snapshot(ctx)
}

// Corrupt is (*Store).Corrupt.
func (r *Reader) Corrupt() []string { return r.st.Corrupt() }

// BackupHealth is (*Store).BackupHealth.
func (r *Reader) BackupHealth() BackupHealth { return r.st.BackupHealth() }
