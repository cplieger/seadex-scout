package boltstore

import (
	"cmp"
	"slices"

	"github.com/cplieger/bolttable"
)

// metaKey is the one key of each meta table.
const metaKey uint64 = 0

// The origin of a file: created empty by the daemon, or by `store reset`.
const (
	OriginFresh = "fresh"
	OriginReset = "reset"
)

// metaStoreRow is written by the first transaction that ever commits, so a
// file without it has never committed anything.
type metaStoreRow struct {
	CreatedBy   string         `json:"created_by"`
	Origin      string         `json:"origin"`
	Restored    restoredMarker `json:"restored,omitzero"`
	LastRestore restoreRecord  `json:"last_restore,omitzero"`
	CreatedAt   Millis         `json:"created_at"`
}

func (r *metaStoreRow) Canonicalize() {
	r.LastRestore.Keys = sortedKeys(r.LastRestore.Keys)
}

// restoredMarker is left by `store restore` for the next start, which turns
// it into the restore record. A zero Backup means no marker.
type restoredMarker struct {
	Backup     string `json:"backup"`
	BackupAt   Millis `json:"backup_at"`
	RestoredAt Millis `json:"restored_at"`
}

// restoreRecord is the newest restore as the first start after it saw it.
type restoreRecord struct {
	Backup     string        `json:"backup"`
	Keys       []restoredKey `json:"keys,omitempty"`
	At         Millis        `json:"at"`
	BackupAt   Millis        `json:"backup_at"`
	RestoredAt Millis        `json:"restored_at"`
}

type restoredKey struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	CreatedAt Millis `json:"created_at"`
}

func sortedKeys(ks []restoredKey) []restoredKey {
	if len(ks) == 0 {
		return nil
	}
	out := slices.Clone(ks)
	slices.SortFunc(out, func(a, b restoredKey) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name), cmp.Compare(a.CreatedAt, b.CreatedAt))
	})
	return out
}

// Why a derived namespace was reset: the reason its WARN line names.
const (
	resetFormat  = "format"
	resetCorrupt = "corrupt"
)

// metaProbeRow is MetaProbe's declared row: the table is dropped, and a
// file may still hold its one row.
type metaProbeRow struct {
	Count uint64 `json:"count"`
}

func (*metaProbeRow) Canonicalize() {}

type metaSeqRow struct {
	Head uint64 `json:"head"`
}

func (*metaSeqRow) Canonicalize() {}

type metaTables struct {
	store *bolttable.Table[uint64, metaStoreRow]
	seq   *bolttable.Table[uint64, metaSeqRow]
}

func defineMeta(s *Schema) (metaTables, error) {
	var m metaTables
	var err error
	if m.store, err = Define[uint64, metaStoreRow](s, MetaStore, bolttable.Uint64Key{}, 1); err != nil {
		return m, err
	}
	if _, err = Define[uint64, metaProbeRow](s, MetaProbe, bolttable.Uint64Key{}, 1); err != nil {
		return m, err
	}
	m.seq, err = Define[uint64, metaSeqRow](s, MetaSeq, bolttable.Uint64Key{}, 1)
	return m, err
}
