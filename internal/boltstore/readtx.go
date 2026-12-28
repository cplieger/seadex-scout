package boltstore

import "github.com/cplieger/bolttable"

// ReadTx is the read transaction View passes, named here for the packages
// that read through the slices' read functions and may not import bolttable.
type ReadTx = bolttable.ReadTx

// Epoch is the open file's epoch, random per open: a client position read
// under another epoch cannot be continued.
func (st *Store) Epoch() [16]byte { return st.db.Epoch() }
