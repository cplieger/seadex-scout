package boltstore

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/cplieger/bolttable"
)

// Reset moves the file at path aside as <path>.corrupt-<UTC> and creates a
// new one whose one commit writes only meta.store with origin reset, for
// `store reset`. It returns the moved file's path ("" when there was none).
// A running daemon gives ErrLocked and nothing moves. A failure puts the old
// file back at path and returns "", or, when it cannot, an error naming
// where the old file stays and that path.
func Reset(path string, s *Schema, o Options) (aside string, err error) { //nolint:gocritic // hugeParam: Options by value, like Open
	lock, err := bolttable.LockPath(path, lockWait)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, lock.Release()) }()
	st := newStore(lock, s, &o)
	aside, err = moveAside(path, st.opts.now())
	if err != nil && aside == "" {
		return "", err
	}
	if err == nil {
		if _, err = st.open(path, nil); err == nil {
			err = st.db.Update(context.Background(), func(tx *bolttable.Tx) error {
				return s.meta.writeCreated(tx, OriginReset, o.Build, st.opts.now())
			})
			err = errors.Join(err, st.db.Close())
		}
	}
	if err != nil {
		return undoReset(path, aside, err)
	}
	return aside, nil
}

// undoReset renames aside straight over what a failed reset created at path,
// or removes that file when there was no aside, so the daemon never starts on
// a new file that no reset finished: it would stamp it origin fresh and seed
// it. One rename replaces the file atomically, so no kill leaves path empty.
func undoReset(path, aside string, cause error) (string, error) {
	if aside != "" {
		if err := os.Rename(aside, path); err != nil {
			return aside, fmt.Errorf("store: reset failed; the old file stays at %s, not %s: %w", aside, path, errors.Join(cause, err))
		}
	} else if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("store: reset failed and left a new file at %s: %w", path, errors.Join(cause, err))
	}
	return "", errors.Join(cause, syncDir(filepath.Dir(path)))
}

// moveAside renames the file at path to <path>.corrupt-<UTC> and fsyncs the
// directory, so the rename survives a crash.
func moveAside(path string, now time.Time) (string, error) {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	aside := path + ".corrupt-" + now.UTC().Format(backupStamp)
	if err := os.Rename(path, aside); err != nil {
		return "", fmt.Errorf("store: move aside: %w", err)
	}
	if err := syncDir(filepath.Dir(path)); err != nil {
		return aside, fmt.Errorf("store: move aside to %s: %w", aside, err)
	}
	return aside, nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
