package boltstore

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/cplieger/bolttable"
)

// lockWait is how long Open waits for another holder of the file's lock.
var lockWait = 5 * time.Second

// compactPolicy is when Open compacts: free pages at both 50 % of the file
// and 64 MiB.
var compactPolicy = bolttable.CompactPolicy{MinFreeRatio: 0.5, MinFreeBytes: 64 << 20}

// beforeReopen runs between the corrupt-row reset's Close and the second Open;
// tests set it to probe that the lock stays held.
var beforeReopen func()

// Reason is why the store could not be opened for writing: the class of the
// daemon's hold state.
type Reason string

// The open failures' reasons.
const (
	ReasonUnreadable  Reason = "store_unreadable"
	ReasonFormat      Reason = "store_format"
	ReasonResetFailed Reason = "store_reset_failed"
)

// OpenError is an Open failure the daemon answers with its hold state. The
// file is left as it was, and its lock stays held until Release, so a store
// command run beside the daemon refuses.
type OpenError struct {
	Err    error
	lock   *bolttable.Lock
	Reason Reason
}

func (e *OpenError) Error() string { return fmt.Sprintf("store: %s: %v", e.Reason, e.Err) }
func (e *OpenError) Unwrap() error { return e.Err }

// Release gives back the file's lock the failed Open kept; it is nil when
// the Open took none.
func (e *OpenError) Release() error {
	if e.lock == nil {
		return nil
	}
	return e.lock.Release()
}

// failOpen ends a failed Open over lock: an *OpenError keeps it, any other
// error releases it.
func failOpen(lock *bolttable.Lock, err error) error {
	if oerr, ok := errors.AsType[*OpenError](err); ok {
		oerr.lock = lock
		return oerr
	}
	_ = lock.Release()
	return err
}

// ErrLocked matches an Open refused because another process holds the
// file; the daemon exits 1 on it, because two writers on one file is the
// one state no mode can serve.
var ErrLocked = bolttable.ErrLocked

// Options configures Open. Every hook is nil in the daemon.
type Options struct {
	// CommitFault is passed to bolttable's Options.CommitFault; OpOf reads
	// the failing write's op from its context.
	CommitFault func(ctx context.Context) error
	// BeforeLines runs after a write committed and before its queued
	// diagnostics lines are written.
	BeforeLines func(ctx context.Context)
	// OnCommit is passed to bolttable's Options.OnCommit: it receives each
	// committed change in revision order and must not block or write.
	OnCommit func(bolttable.Change)
	// OnCommitUnknown runs once, after the first write whose commit failed:
	// its outcome is unknown, so the process must stop. It must not write.
	OnCommitUnknown func()
	// OnFactsChanged runs after the corrupt set or the backup outcome
	// changed, outside the store's locks: it may read Corrupt and
	// BackupHealth, but must not write.
	OnFactsChanged func()
	// OpenStarted runs once the lock is held, before bolttable's Open.
	OpenStarted func()
	// Now is the clock of meta.store's times and the moved-aside files'
	// names. nil is time.Now.
	Now func() time.Time
	// Build names the build that creates a new file, in meta.store.
	Build string
	// BackupDir is where Backup writes and where Open removes the backup
	// temporaries a crash stranded; "" when the store keeps no backups.
	BackupDir string
}

// Store is the open file and the write helper over it.
type Store struct {
	db      *bolttable.DB
	lock    *bolttable.Lock
	schema  *Schema
	opts    Options
	backups backupHealth
	corrupt corruptSet
	report  bolttable.OpenReport
	// forced is the corrupt-row reset's report, zero when none ran.
	forced   bolttable.OpenReport
	created  atomic.Bool
	stopping atomic.Bool
	restored bool
}

// Open takes the file's lock and opens path, resetting a derived or retired
// namespace whose format changed and refusing any other format change. It
// returns an error matching ErrLocked when another process holds the file and
// an *OpenError holding the lock for every other failure, which the hold
// state serves. A derived namespace the start-time Verify finds an undecodable
// row in is reset by a second open under the same lock.
func Open(path string, s *Schema, o Options) (*Store, error) { //nolint:gocritic // hugeParam: Options by value, as bolttable.Open takes its own; the store keeps a copy
	lock, err := bolttable.LockPath(path, lockWait)
	if err != nil {
		if errors.Is(err, bolttable.ErrLocked) {
			return nil, err
		}
		return nil, &OpenError{Reason: ReasonUnreadable, Err: err}
	}
	if o.OpenStarted != nil {
		o.OpenStarted()
	}
	removeBackupTemps(o.BackupDir)
	st := newStore(lock, s, &o)
	report, err := st.open(path, nil)
	if err != nil {
		return nil, failOpen(lock, err)
	}
	st.report = report
	logReport(&report, "store namespace reset on a format change", resetFormat)
	corrupt := st.verifyAtOpen()
	row, err := st.metaAtOpen()
	if err == nil {
		st.restored = row.Restored.Backup != ""
		if len(corrupt) > 0 {
			st.forced, err = st.reopen(path, corrupt)
		}
	}
	if err != nil {
		_ = st.db.Close()
		return nil, failOpen(lock, err)
	}
	return st, nil
}

// newStore is a Store over s holding lock, before its file is open.
func newStore(lock *bolttable.Lock, s *Schema, o *Options) *Store {
	return &Store{lock: lock, schema: s, opts: *o}
}

// now is Now's time, the wall clock's when Now is nil.
func (o *Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// ResetAtOpen reports whether this open's format reset or corrupt-row reset
// emptied a namespace, or the open found a restore Start has not yet closed.
func (st *Store) ResetAtOpen() bool {
	return st.restored || len(st.report.Reset) > 0 || len(st.forced.Reset) > 0
}

func (st *Store) open(path string, force []string) (bolttable.OpenReport, error) {
	st.schema.sealed = true
	sizeBefore := fileSize(path)
	db, err := bolttable.Open(path, st.schema.bt, bolttable.Options{
		OnCommit:    st.opts.OnCommit,
		CommitFault: st.opts.CommitFault,
		Lock:        st.lock,
		Reset:       bolttable.ResetPolicy{Allow: st.allowReset, Force: force, Keep: 2},
		Compact:     compactPolicy,
		Retention:   20000,
		InvalidFile: bolttable.InvalidFileFail,
	})
	if err != nil {
		return bolttable.OpenReport{}, classifyOpen(err)
	}
	st.db = db
	if err := st.loadCreated(); err != nil {
		_ = db.Close()
		return bolttable.OpenReport{}, &OpenError{Reason: ReasonUnreadable, Err: err}
	}
	report := db.OpenReport()
	if report.Compacted {
		slog.Info("store compacted", "size_before", sizeBefore, "size_after", fileSize(path))
	}
	return report, nil
}

// fileSize is the size of the file at path, 0 when it cannot be read.
func fileSize(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
}

// removeBackupTemps removes the backup temporaries a crash inside Backup
// stranded in dir, and the snapshot directories a crash inside a Snapshot
// download stranded; bolttable names its temporaries .<base>.bolttable-tmp
// beside the backup, and removes only its own beside the live file.
func removeBackupTemps(dir string) {
	if dir == "" {
		return
	}
	temps, err := filepath.Glob(filepath.Join(dir, "."+backupPrefix+"*"+backupSuffix+".bolttable-tmp"))
	if err != nil {
		return
	}
	snaps, err := filepath.Glob(filepath.Join(dir, snapshotDirPrefix+"*"))
	if err != nil {
		return
	}
	for _, tmp := range append(temps, snaps...) {
		if err := os.RemoveAll(tmp); err != nil {
			slog.Warn("store could not remove a stranded backup temporary", "path", tmp, "error", err)
		}
	}
}

// classifyOpen keeps ErrLocked (bbolt's own file lock held by a process
// that is not bolttable) and answers every other failure with the hold
// state. A file found unreadable during a reset wraps only ErrInvalidFile,
// so it stays store_unreadable.
func classifyOpen(err error) error {
	switch {
	case errors.Is(err, bolttable.ErrLocked):
		return err
	case errors.Is(err, bolttable.ErrReset):
		return &OpenError{Reason: ReasonResetFailed, Err: err}
	case errors.Is(err, bolttable.ErrFormat):
		return &OpenError{Reason: ReasonFormat, Err: err}
	default:
		return &OpenError{Reason: ReasonUnreadable, Err: err}
	}
}

func (st *Store) allowReset(d bolttable.NamespaceDigest) bool { //nolint:gocritic // bolttable's ResetPolicy.Allow signature
	return st.schema.derivedOrRetired(d.Name)
}

func logReport(r *bolttable.OpenReport, resetMsg, reason string) {
	for i := range r.Reset {
		d := &r.Reset[i]
		slog.Warn(resetMsg, "namespace", d.Name, "reason", reason,
			"stored", hex.EncodeToString(d.Stored[:8]), "want", hex.EncodeToString(d.Want[:8]), "kept", r.Kept)
	}
	if r.CompactErr != nil {
		slog.Warn("store compaction failed; the file stays uncompacted", "error", r.CompactErr)
	}
}

// loadCreated notes whether meta.store exists, so Write knows whether its
// transaction must create it.
func (st *Store) loadCreated() error {
	return st.db.View(context.Background(), func(r *bolttable.ReadTx) error {
		_, found, err := st.schema.meta.store.Get(r, metaKey)
		st.created.Store(found)
		return err
	})
}

// ensureCreated writes meta.store in the first transaction that commits to
// a new file, so its absence means nothing has ever committed. A file that
// already has the row keeps its origin.
func (st *Store) ensureCreated(tx *bolttable.Tx, origin string) error {
	if st.created.Load() {
		return nil
	}
	_, found, err := st.schema.meta.store.Get(tx.Read(), metaKey)
	if err != nil || found {
		return err
	}
	return st.schema.meta.writeCreated(tx, origin, st.opts.Build, st.opts.now())
}

// writeCreated is the one writer of meta.store's creation fields. It takes
// no Store, so a reset can stamp a file it opened itself, and it sets only
// those fields, so the marker and records other writers own stay as they
// are.
func (m *metaTables) writeCreated(tx *bolttable.Tx, origin, build string, now time.Time) error {
	row, _, err := m.store.Get(tx.Read(), metaKey)
	if err != nil {
		return err
	}
	row.CreatedAt = MillisOf(now)
	row.CreatedBy = build
	row.Origin = origin
	return m.store.Put(tx, metaKey, &row)
}

// metaAtOpen reads meta.store's row after the first open.
func (st *Store) metaAtOpen() (metaStoreRow, error) {
	var row metaStoreRow
	err := st.db.View(context.Background(), func(r *bolttable.ReadTx) error {
		var err error
		row, _, err = st.schema.meta.store.Get(r, metaKey)
		return err
	})
	if err != nil {
		return row, &OpenError{Reason: ReasonUnreadable, Err: err}
	}
	return row, nil
}

// reopen closes the file and opens it again with Reset.Force over force,
// under the held lock.
func (st *Store) reopen(path string, force []string) (bolttable.OpenReport, error) {
	if err := st.db.Close(); err != nil {
		return bolttable.OpenReport{}, &OpenError{Reason: ReasonUnreadable, Err: err}
	}
	if beforeReopen != nil {
		beforeReopen()
	}
	report, err := st.open(path, force)
	if err != nil {
		return bolttable.OpenReport{}, err
	}
	logReport(&report, "store namespace reset after a corrupt row", resetCorrupt)
	return report, nil
}

// OpenReport is what the first bolttable Open did to the file; the
// corrupt-row reset's second open is not in it.
func (st *Store) OpenReport() bolttable.OpenReport { return st.report }

// Close closes the file and releases its lock.
func (st *Store) Close() error {
	err := st.db.Close()
	return errors.Join(err, st.lock.Release())
}

// View runs fn over one consistent snapshot. A corrupt row it meets is
// recorded as Write records one. View must not run inside a Write's fn:
// bbolt can deadlock a read transaction opened under a write in the same
// goroutine (https://github.com/etcd-io/bbolt/blob/v1.5.0/README.md#transactions).
func (st *Store) View(ctx context.Context, fn func(*bolttable.ReadTx) error) error {
	err := st.db.View(ctx, fn)
	if errors.Is(err, bolttable.ErrCorrupt) {
		st.markCorrupt("read", err)
	}
	return err
}

// Origin reads how the file was created (OriginFresh, OriginReset).
func (st *Store) Origin(r *bolttable.ReadTx) (string, error) {
	row, _, err := st.schema.meta.store.Get(r, metaKey)
	return row.Origin, err
}

// Commits counts the commits that reached the file since Open: one per
// grouped Batch commit, so concurrent grouped writes count once. Its
// consumer is the accounts store contract's Publishes count.
func (st *Store) Commits(ctx context.Context) (uint64, error) {
	stats, err := st.db.Stats(ctx)
	return stats.Commits, err
}

// SeqHead reads the change sequence's head: every stamped seq a read sees
// is at most this value.
func (st *Store) SeqHead(r *bolttable.ReadTx) (uint64, error) {
	row, _, err := st.schema.meta.seq.Get(r, metaKey)
	return row.Head, err
}
