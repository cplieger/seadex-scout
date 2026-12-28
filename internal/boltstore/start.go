package boltstore

import (
	"context"
	"log/slog"
	"time"
)

// OpStartClose is the start transaction's op.
var OpStartClose = Op{Name: "start.close", Kind: KindProgress}

// Start runs the start transaction, the first write after Open: after a
// restore it runs rs, turns the restored marker into the restore record and
// queues one store restored WARN; then it runs each closer. A failure rolls
// all of it back, so the marker stays for the next start.
func (st *Store) Start(ctx context.Context, rs RestoreSteps, closers ...func(*Tx) error) error {
	return st.Write(ctx, OpStartClose, func(tx *Tx) error {
		if err := st.closeMeta(tx, rs, st.opts.now()); err != nil {
			return err
		}
		for _, c := range closers {
			if err := c(tx); err != nil {
				return err
			}
		}
		return nil
	})
}

// closeMeta is the start transaction's meta.store part: the restore record,
// in the Put that clears the marker, so a restore is recorded once.
func (st *Store) closeMeta(tx *Tx, rs RestoreSteps, now time.Time) error {
	row, _, err := st.schema.meta.store.Get(tx.Read(), metaKey)
	if err != nil {
		return err
	}
	m := row.Restored
	if m.Backup == "" {
		return nil
	}
	rec, err := restoreStep(tx, rs, m, now)
	if err != nil {
		return err
	}
	row.LastRestore = rec
	row.Restored = restoredMarker{}
	tx.Line(slog.LevelWarn, "store restored",
		"backup", m.Backup, "backup_at", m.BackupAt.Time(), "keys", len(rec.Keys))
	return st.schema.meta.store.Put(tx.Tx, metaKey, &row)
}

// NoticeKept is how long after a restore its record stands as a health
// notice.
const NoticeKept = 7 * 24 * time.Hour
