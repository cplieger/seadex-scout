package store

import (
	"context"
	"time"

	"github.com/cplieger/bolttable"
)

type (
	MetaStoreRow = metaStoreRow
	MetaSeqRow   = metaSeqRow
)

// SetLockWait shortens Open's lock wait for one test.
func SetLockWait(t interface{ Cleanup(func()) }, d time.Duration) {
	old := lockWait
	lockWait = d
	t.Cleanup(func() { lockWait = old })
}

// SetCompactPolicy sets Open's compaction thresholds for one test.
func SetCompactPolicy(t interface{ Cleanup(func()) }, p bolttable.CompactPolicy) {
	old := compactPolicy
	compactPolicy = p
	t.Cleanup(func() { compactPolicy = old })
}

// SetBeforeReopen runs fn between the corrupt-row reset's Close and reopen.
func SetBeforeReopen(t interface{ Cleanup(func()) }, fn func()) {
	beforeReopen = fn
	t.Cleanup(func() { beforeReopen = nil })
}

// MetaStore reads the meta.store row.
func (st *Store) MetaStore(ctx context.Context) (MetaStoreRow, error) {
	var row MetaStoreRow
	err := st.db.View(ctx, func(r *bolttable.ReadTx) error {
		var err error
		row, _, err = st.schema.meta.store.Get(r, metaKey)
		return err
	})
	return row, err
}

// CommitCreated commits a transaction whose only write is the creation row
// with origin.
func (st *Store) CommitCreated(ctx context.Context, origin string) error {
	return st.db.Update(ctx, func(tx *bolttable.Tx) error {
		return st.schema.meta.writeCreated(tx, origin, st.opts.Build, st.opts.now())
	})
}

// Bolttable returns the library schema s wraps.
func (s *Schema) Bolttable() *bolttable.Schema { return s.bt }

// DerivedOrRetired is Open's Reset.Allow for the stored namespace name.
func (s *Schema) DerivedOrRetired(name string) bool {
	return s.derivedOrRetired(name)
}

// RetiredNamespaces and RetiredPrefixes are the names and bytes never reused.
func RetiredNamespaces() []string { return retiredNamespaces }
func RetiredPrefixes() []byte     { return retiredPrefixes }
