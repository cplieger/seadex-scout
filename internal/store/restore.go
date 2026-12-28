package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/cplieger/go/sqlitestore"
)

// ErrBackupRefused matches a Restore that refused the backup and touched
// nothing; it wraps the reason.
var ErrBackupRefused = errors.New("store: backup refused")

// ErrToday matches a Restore that cannot read the store of today.
var ErrToday = sqlitestore.ErrToday

// whys are the reasons a store command can fail for that a person can act on.
var whys = []struct {
	err  error
	text string
}{
	{sqlitestore.ErrForeign, "somebody has changed this backup: it has tables or triggers the app has not made"},
	{sqlitestore.ErrNewer, "a newer version of the app wrote it"},
	{sqlitestore.ErrEdited, "another version of the app wrote it"},
	{sqlitestore.ErrDamaged, "the file is damaged or no backup"},
	{sqlitestore.ErrNoRoom, "there is not enough room on the disk"},
	{sqlitestore.ErrCopied, "it is a copy of a running app's file, use a backup the app made"},
	{sqlitestore.ErrLogMissing, "it is a copy of a running app's file, use a backup the app made"},
	{sqlitestore.ErrNetworkFolder, "the folder is on a network share, move it to a local disk"},
	{fs.ErrNotExist, "there is no such file"},
}

// Why is the reason err of Restore or Reset gives in words, "" for none a
// person can act on.
func Why(err error) string {
	for _, w := range whys {
		if errors.Is(err, w.err) {
			return w.text
		}
	}
	return ""
}

// RestoreRecord is the newest restore: the backup, when it was taken and
// when it took the place of the file.
type RestoreRecord struct {
	At       time.Time
	BackupAt time.Time
	Backup   string
}

// Restore puts backup in the place of the store in dir, for `store restore`.
// The files it replaces stay for 30 days, and today's feed keys and today's
// secrets for unchanged addresses are kept, since a backup holds none. A
// running daemon gives ErrLocked, and a backup this build cannot take is
// ErrBackupRefused; the store is as it was after either. withoutToday goes on
// where the store of today cannot be read (ErrToday): then no key
// and no secret of it is kept.
func Restore(ctx context.Context, dir, backup string, withoutToday bool, o Options) error { //nolint:gocritic // hugeParam: like Open
	backup, err := filepath.Abs(backup)
	if err != nil {
		return err
	}
	o.restoring = &RestoreRecord{At: o.now(), BackupAt: backupTaken(backup), Backup: filepath.Base(backup)}
	c := config(dir, &o)
	if merr := os.MkdirAll(c.Dir, 0o700); merr != nil {
		return merr
	}
	err = sqlitestore.Restore(ctx, c, sqlitestore.Restoring{File: fileName, Backup: backup, WithoutToday: withoutToday})
	if err == nil || errors.Is(err, sqlitestore.ErrLocked) || errors.Is(err, ErrToday) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrBackupRefused, err)
}

// restored is the app part's hook of a restore: it records the restore and
// takes over from the file of today what a backup leaves out.
func restored(o *Options) func(ctx context.Context, today, tx *sqlitestore.Tx) error {
	return func(ctx context.Context, today, tx *sqlitestore.Tx) error {
		if _, err := tx.ExecContext(ctx, emptied); err != nil {
			return err
		}
		if rec := o.restoring; rec != nil {
			if _, err := tx.ExecContext(ctx, "update meta set restored_at = ?, restored_backup = ?, restored_backup_at = ?, restore_told = 0",
				MillisOf(rec.At), rec.Backup, MillisOrZero(rec.BackupAt)); err != nil {
				return err
			}
		}
		if today == nil {
			return nil
		}
		return errors.Join(keepFeedKeys(ctx, today, tx), keepSecrets(ctx, today, tx))
	}
}

// keepFeedKeys replaces the backup's feed keys with today's: a key made
// since still reads the feed, and one revoked since stays revoked.
func keepFeedKeys(ctx context.Context, today, tx *sqlitestore.Tx) error {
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

// backupTaken is when backup was taken: the time in a backup's name, or the
// file's modification time for a file named otherwise.
func backupTaken(backup string) time.Time {
	if at, err := time.Parse(fileName+"-20060102T150405Z.db", filepath.Base(backup)); err == nil {
		return at
	}
	if fi, err := os.Stat(backup); err == nil {
		return fi.ModTime()
	}
	return time.Time{}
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
