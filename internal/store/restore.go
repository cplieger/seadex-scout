package store

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/cplieger/go/sqlitestore"
)

// RestoreRecord is the newest restore: the backup, when it was taken and
// when it took the place of the file.
type RestoreRecord struct {
	At       time.Time
	BackupAt time.Time
	Backup   string
}

// restored is the app part's hook of a restore: it records the restore and
// takes over from the file of today what a backup leaves out.
func restored(o *Options) func(ctx context.Context, today, tx *sqlitestore.Tx) error {
	return func(ctx context.Context, today, tx *sqlitestore.Tx) error {
		if _, err := tx.ExecContext(ctx, emptied); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "update meta set restored_at = ?, restored_backup = ?, restored_backup_at = ?, restore_told = 0",
			MillisOf(o.now()), o.Restoring, MillisOrZero(backupTaken(o.Restoring))); err != nil {
			return err
		}
		if today == nil {
			return nil
		}
		return errors.Join(keepFeedKeys(ctx, today, tx), keepSecrets(ctx, today, tx))
	}
}

// wentBack is the app part's hook of a return to an earlier state.
func wentBack(ctx context.Context, today, tx *sqlitestore.Tx) error {
	if today == nil {
		return nil
	}
	return keepFeedKeys(ctx, today, tx)
}

// keepFeedKeys puts today's feed keys in the place of those of then: one made
// since still reads the feed, one revoked since stays revoked, and one planted
// in a backup opens nothing. Those of then stay where today's store has none,
// as after a reset.
func keepFeedKeys(ctx context.Context, today, tx *sqlitestore.Tx) error {
	_, some, err := sqlitestore.One(ctx, today, func(*sql.Rows) (struct{}, error) { return struct{}{}, nil }, "select 1 from feed_keys")
	if err != nil || !some {
		return err
	}
	if _, err := tx.ExecContext(ctx, "delete from feed_keys"); err != nil {
		return err
	}
	return copyRows(ctx, today, tx, 7, "select id, name, prefix, suffix, hash, created_at, revoked_at from feed_keys",
		"insert into feed_keys (id, name, prefix, suffix, hash, created_at, revoked_at) values (?, ?, ?, ?, ?, ?, ?)")
}

// copyRows runs insert in tx with each row of query in today, of n columns.
func copyRows(ctx context.Context, today, tx *sqlitestore.Tx, n int, query, insert string) error {
	rows, err := sqlitestore.All(ctx, today, func(rows *sql.Rows) ([]any, error) {
		values, dest := make([]any, n), make([]any, n)
		for i := range values {
			dest[i] = &values[i]
		}
		err := rows.Scan(dest...)
		return values, err
	}, query)
	if err != nil {
		return err
	}
	for _, values := range rows {
		if _, err := tx.ExecContext(ctx, insert, values...); err != nil {
			return err
		}
	}
	return nil
}

// keepSecrets takes today's secrets, of which a backup holds none. Each is
// sealed for the address it is sent to, so one whose address the backup
// changes does not open, and Settings asks for it again.
func keepSecrets(ctx context.Context, today, tx *sqlitestore.Tx) error {
	return copyRows(ctx, today, tx, 3, "select part, field, sealed from settings_secrets where sealed is not null",
		"insert into settings_secrets (part, field, sealed) values (?, ?, ?) on conflict (part, field) do update set sealed = excluded.sealed")
}

// backupTaken is the time in backup's name, the zero time for a name a
// person has given it.
func backupTaken(backup string) time.Time {
	at, _ := time.Parse(fileName+"-20060102T150405Z.db", backup)
	return at
}

// NoticeKept is how long after a restore its record stands as a health
// notice.
const NoticeKept = 7 * 24 * time.Hour

// LastRestore reads the newest restore; found is false when the store was
// never restored.
func (r *ReadTx) LastRestore() (rec RestoreRecord, found bool, err error) {
	var at, backupAt Millis
	_, _, err = One(r, func(scan Scan) (struct{}, error) {
		return struct{}{}, scan(&at, &rec.Backup, &backupAt)
	}, "select restored_at, restored_backup, restored_backup_at from meta")
	rec.At, rec.BackupAt = at.TimeOrZero(), backupAt.TimeOrZero()
	return rec, at != 0, err
}

// OpStart is the start transaction's op.
var OpStart = Op{Name: "start.close"}

// Start runs closers in the first write after Open: each closes what the
// last process left open. After a restore one WARN names the backup.
func (st *Store) Start(ctx context.Context, closers ...func(*Tx) error) error {
	return st.Write(ctx, OpStart, func(tx *Tx) error {
		rec, found, err := tx.Read().LastRestore()
		if err != nil {
			return err
		}
		n, err := tx.Exec("update meta set restore_told = 1 where restore_told = 0")
		if err != nil {
			return err
		}
		if found && n > 0 {
			tx.Line(slog.LevelWarn, "store restored", "backup", rec.Backup, "backup_at", rec.BackupAt)
		}
		for _, c := range closers {
			if err := c(tx); err != nil {
				return err
			}
		}
		return nil
	})
}
