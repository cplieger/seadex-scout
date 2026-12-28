package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// A backup is named seadex-scout-<UTC>.db; millisecond stamps sort as text
// and two backups in one second do not collide.
const (
	backupPrefix = "seadex-scout-"
	backupSuffix = ".db"
	backupStamp  = "20060102T150405.000Z"
	backupsKept  = 7
)

// BackupFile is one backup in the backup directory.
type BackupFile struct {
	At   time.Time
	Path string
}

// BackupHealth is the outcome of the backups since Open: Err is the newest
// backup's error, nil when it succeeded or none ran.
type BackupHealth struct {
	LastOKAt     time.Time
	LastFailedAt time.Time
	Err          error
}

type backupHealth struct {
	h  BackupHealth
	mu sync.Mutex
}

func (b *backupHealth) record(now time.Time, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.h.Err = err
	if err != nil {
		b.h.LastFailedAt = now
	} else {
		b.h.LastOKAt = now
	}
}

// BackupHealth reads the outcome of the backups since Open, which only
// Backup writes.
func (st *Store) BackupHealth() BackupHealth {
	st.backups.mu.Lock()
	defer st.backups.mu.Unlock()
	return st.backups.h
}

// Backup writes a backup of the file taken at now into Options.BackupDir,
// with no secret and no row a check finds again, then removes all but the newest 7 backups there, never the one it wrote,
// and returns its path. A failed backup removes nothing. Either outcome is
// what BackupHealth reads next.
func (st *Store) Backup(ctx context.Context, now time.Time) (string, error) {
	path, err := st.backup(ctx, now)
	st.backups.record(now, err)
	st.factsChanged()
	return path, err
}

func (st *Store) backup(ctx context.Context, now time.Time) (string, error) {
	dir := st.opts.BackupDir
	if dir == "" {
		return "", errors.New("store: no backup directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("store: backup directory: %w", err)
	}
	path := filepath.Join(dir, BackupName(now))
	if err := st.db.Backup(ctx, path); err != nil {
		return "", fmt.Errorf("store: backup: %w", err)
	}
	removed := rotateBackups(dir, path)
	slog.Info("store backup written", "path", path, "size", fileSize(path), "removed", removed)
	return path, nil
}

// BackupName is the file name of a backup taken at at.
func BackupName(at time.Time) string {
	return backupPrefix + at.UTC().Format(backupStamp) + backupSuffix
}

// snapshotDirPrefix starts the name of every Snapshot directory; Open
// removes each one it finds, since none outlives its download.
const snapshotDirPrefix = ".snapshot-"

// Snapshot writes a copy of the file taken now into a new directory under
// Options.BackupDir and returns its path, and remove, which deletes that
// directory. It is none of the kept backups: Backups never lists it, it
// rotates nothing and BackupHealth does not read it.
func (st *Store) Snapshot(ctx context.Context) (path string, remove func(), err error) {
	dir := st.opts.BackupDir
	if dir == "" {
		return "", nil, errors.New("store: no backup directory")
	}
	if merr := os.MkdirAll(dir, 0o700); merr != nil {
		return "", nil, fmt.Errorf("store: backup directory: %w", merr)
	}
	tmp, err := os.MkdirTemp(dir, snapshotDirPrefix)
	if err != nil {
		return "", nil, fmt.Errorf("store: snapshot directory: %w", err)
	}
	remove = func() { _ = os.RemoveAll(tmp) }
	path = filepath.Join(tmp, backupPrefix+"snapshot"+backupSuffix)
	if berr := st.db.Backup(ctx, path); berr != nil {
		remove()
		return "", nil, fmt.Errorf("store: snapshot: %w", berr)
	}
	return path, remove, nil
}

// removeSnapshots deletes the copies of downloads that a crash cut short.
func removeSnapshots(dir string) {
	left, _ := filepath.Glob(filepath.Join(dir, snapshotDirPrefix+"*")) // the pattern is well formed
	for _, path := range left {
		if err := os.RemoveAll(path); err != nil {
			slog.Warn("store could not remove a download's old copy", "path", path, "error", err)
		}
	}
}

// rotateBackups keeps written and the newest other backups in dir, backupsKept
// in all, and returns how many it removed: a backup stamped older than the
// others (a clock set back) is still the one Backup just returned. A removal
// that fails is logged and the backup stays for the next rotation.
func rotateBackups(dir, written string) int {
	files, err := Backups(dir)
	if err != nil {
		slog.Warn("store could not list backups to rotate", "dir", dir, "error", err)
		return 0
	}
	others := slices.DeleteFunc(files, func(f BackupFile) bool { return f.Path == written })
	removed := 0
	for _, f := range others[min(len(others), backupsKept-1):] {
		if err := os.Remove(f.Path); err != nil {
			slog.Warn("store could not remove an old backup", "path", f.Path, "error", err)
			continue
		}
		removed++
	}
	return removed
}

// Backups lists the backups in dir, newest first; a directory that does not
// exist holds none.
func Backups(dir string) ([]BackupFile, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: list backups: %w", err)
	}
	var out []BackupFile
	for _, e := range entries {
		at, ok := backupTime(e.Name())
		if !ok || !e.Type().IsRegular() {
			continue
		}
		out = append(out, BackupFile{At: at, Path: filepath.Join(dir, e.Name())})
	}
	slices.SortFunc(out, func(a, b BackupFile) int { return b.At.Compare(a.At) })
	return out, nil
}

// backupTime reads the time out of a backup's file name.
func backupTime(name string) (time.Time, bool) {
	stamp, ok := strings.CutPrefix(name, backupPrefix)
	if !ok {
		return time.Time{}, false
	}
	stamp, ok = strings.CutSuffix(stamp, backupSuffix)
	if !ok {
		return time.Time{}, false
	}
	at, err := time.Parse(backupStamp, stamp)
	return at, err == nil
}

// fileSize is the size of the file at path, 0 when it cannot be read.
func fileSize(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
}
