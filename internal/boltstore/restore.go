package boltstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cplieger/bolttable"
)

// ErrBackupRefused matches a Restore that refused the backup and touched
// nothing; it wraps the reason.
var ErrBackupRefused = errors.New("store: backup refused")

var opRestore = Op{Name: "store.restore", Kind: KindCare}

// RestoreSteps are the slices' parts of the first start after a restore,
// run in the start transaction: DeleteSessions deletes every session record,
// and each Keys function lists the keys of its table, which the restore
// record names. A nil function is skipped.
type RestoreSteps struct {
	DeleteSessions func(tx *Tx) error
	Keys           []func(tx *Tx) ([]RestoredKey, error)
}

// RestoredKey is one key a restored backup holds.
type RestoredKey struct {
	CreatedAt time.Time
	Kind      string
	Name      string
}

// RestoreRecord is the newest restore: the backup, when it was taken and
// restored, when the first start after it ran, and the keys it brought back.
type RestoreRecord struct {
	At         time.Time
	BackupAt   time.Time
	RestoredAt time.Time
	Backup     string
	Keys       []RestoredKey
}

// Restore replaces the file at path with backup, for `store restore`, and
// returns where the live file was copied aside ("" when there was none). It
// takes the file's lock first, so a running daemon gives ErrLocked before the
// backup is read. A backup this build cannot open without rewriting a
// durable namespace is refused with ErrBackupRefused and nothing is touched.
// Its only write is meta.store's restored marker, which the next Start turns
// into the restore record. A failure after the copy aside names the copy.
func Restore(path, backup string, s *Schema, o Options) (aside string, err error) { //nolint:gocritic // hugeParam: Options by value, like Open
	lock, err := bolttable.LockPath(path, lockWait)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, lock.Release()) }()
	removeCopyTemps(path)
	if backup, err = filepath.Abs(backup); err != nil {
		return "", err
	}
	if cerr := checkBackup(backup, s); cerr != nil {
		return "", fmt.Errorf("%w: %w", ErrBackupRefused, cerr)
	}
	now := o.now()
	if aside, err = copyAside(path, now); err != nil {
		return "", err
	}
	fail := func(err error) (string, error) {
		if aside != "" {
			return aside, fmt.Errorf("store: restore failed; the live file's copy is %s: %w", aside, err)
		}
		return "", err
	}
	if err = copyFile(backup, path); err != nil {
		return fail(err)
	}
	st := newStore(lock, s, &o)
	report, err := st.open(path, nil)
	if err != nil {
		return fail(err)
	}
	logReport(&report, "store namespace reset on a restore", resetFormat)
	err = st.Write(context.Background(), opRestore, func(tx *Tx) error {
		row, _, gerr := s.meta.store.Get(tx.Read(), metaKey)
		if gerr != nil {
			return gerr
		}
		row.Restored = restoredMarker{
			Backup:     backup,
			BackupAt:   MillisOf(backupTaken(backup)),
			RestoredAt: MillisOf(now),
		}
		return s.meta.store.Put(tx.Tx, metaKey, &row)
	})
	if err = errors.Join(err, st.db.Close()); err != nil {
		return fail(err)
	}
	return aside, nil
}

// checkBackup opens backup read-only under s: it accepts a backup whose
// formats differ only in derived or retired namespaces and that lacks only
// namespaces s declares, which Open resets or creates.
func checkBackup(backup string, s *Schema) error {
	rdb, err := bolttable.OpenReadOnly(backup, s.bt, bolttable.ReadOptions{})
	if err == nil {
		return rdb.Close()
	}
	var fe *bolttable.FormatError
	if !errors.As(err, &fe) {
		return err
	}
	for _, d := range fe.Namespaces {
		if !s.derivedOrRetired(d.Name) {
			return err
		}
	}
	for _, name := range fe.Missing {
		if _, declared := s.class[name]; !declared {
			return err
		}
	}
	return nil
}

// backupTaken is when backup was taken: the time in a backup's name, or the
// file's modification time for a file named otherwise.
func backupTaken(backup string) time.Time {
	if at, ok := backupTime(filepath.Base(backup)); ok {
		return at
	}
	if fi, err := os.Stat(backup); err == nil {
		return fi.ModTime()
	}
	return time.Time{}
}

// copyAside copies the live file to <path>.<UTC>.pre-restore.old.
func copyAside(path string, now time.Time) (string, error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	aside := path + "." + now.UTC().Format(backupStamp) + ".pre-restore.old"
	if err := copyFile(path, aside); err != nil {
		return "", err
	}
	return aside, nil
}

// removeCopyTemps removes the temporaries a killed restore's copyFile
// stranded beside path, for the live file and for its pre-restore copy.
func removeCopyTemps(path string) {
	dir, prefix := filepath.Dir(path), "."+filepath.Base(path)+"."
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, copyTempSuffix) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			slog.Warn("store could not remove a stranded copy temporary", "path", filepath.Join(dir, name), "error", err)
		}
	}
}

// copyTempSuffix ends copyFile's temporaries, which removeCopyTemps finds by it.
const copyTempSuffix = ".tmp"

// copyFile writes src's bytes to dst atomically through a temporary beside
// it, mode 0600, with the file and its directory fsynced.
func copyFile(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("store: copy %s: %w", src, err)
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".*"+copyTempSuffix)
	if err != nil {
		return fmt.Errorf("store: copy to %s: %w", dst, err)
	}
	defer func() {
		if err != nil {
			_ = os.Remove(out.Name())
		}
	}()
	_, err = io.Copy(out, in)
	err = errors.Join(err, out.Sync(), out.Close())
	if err == nil {
		err = os.Rename(out.Name(), dst)
	}
	if err == nil {
		err = syncDir(filepath.Dir(dst))
	}
	if err != nil {
		return fmt.Errorf("store: copy to %s: %w", dst, err)
	}
	return nil
}

// LastRestore reads the newest restore record; found is false when the file
// was never restored.
func (st *Store) LastRestore(r *bolttable.ReadTx) (rec RestoreRecord, found bool, err error) {
	row, _, err := st.schema.meta.store.Get(r, metaKey)
	if err != nil || row.LastRestore.Backup == "" {
		return RestoreRecord{}, false, err
	}
	lr := row.LastRestore
	keys := make([]RestoredKey, 0, len(lr.Keys))
	for _, k := range lr.Keys {
		keys = append(keys, RestoredKey{Kind: k.Kind, Name: k.Name, CreatedAt: k.CreatedAt.Time()})
	}
	return RestoreRecord{
		At:         lr.At.Time(),
		BackupAt:   lr.BackupAt.Time(),
		RestoredAt: lr.RestoredAt.Time(),
		Backup:     lr.Backup,
		Keys:       keys,
	}, true, nil
}

// restoreStep runs the first start after a restore inside the start
// transaction: it deletes the sessions, lists the restored keys and returns
// the record that replaces the marker.
func restoreStep(tx *Tx, rs RestoreSteps, m restoredMarker, now time.Time) (restoreRecord, error) {
	if rs.DeleteSessions != nil {
		if err := rs.DeleteSessions(tx); err != nil {
			return restoreRecord{}, err
		}
	}
	var keys []restoredKey
	for _, list := range rs.Keys {
		if list == nil {
			continue
		}
		ks, err := list(tx)
		if err != nil {
			return restoreRecord{}, err
		}
		for _, k := range ks {
			keys = append(keys, restoredKey{Kind: k.Kind, Name: k.Name, CreatedAt: MillisOf(k.CreatedAt)})
		}
	}
	return restoreRecord{
		Backup:     m.Backup,
		Keys:       keys,
		At:         MillisOf(now),
		BackupAt:   m.BackupAt,
		RestoredAt: m.RestoredAt,
	}, nil
}
