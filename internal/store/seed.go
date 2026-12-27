package store

import "github.com/cplieger/bolttable"

// OpSeed is the one-time v2 seed's write.
// Temporary: removed in the first release one to two months after stable
// v3.0.0 (seadex-scout decisions `v2-seed-removal`).
var OpSeed = Op{Name: "seed.v2", Kind: KindAction}

// SeedDue is the store's half of the seed's trigger: the file was created
// fresh (or has never committed) and was never restored. A `store reset`
// file and a restored backup never seed.
// Temporary: removed in the first release one to two months after stable
// v3.0.0 (seadex-scout decisions `v2-seed-removal`).
func (st *Store) SeedDue(r *bolttable.ReadTx) (bool, error) {
	row, found, err := st.schema.meta.store.Get(r, metaKey)
	if err != nil {
		return false, err
	}
	if !found {
		return true, nil
	}
	return row.Origin == OriginFresh && row.Restored.Backup == "" && row.LastRestore.Backup == "", nil
}
