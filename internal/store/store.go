// Package store opens the app's SQLite files and is the one way to save to
// them and read from them. The tables stand in schema.sql; the package that
// owns a table holds its SQL.
package store

import (
	"context"
	"crypto/rand"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/access/accessdb"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/signin"
)

//go:embed schema.sql
var schema string

// The files in the live folder: the app's own, and that of the people who may
// use it. Each opens without the other.
const (
	// FileName is the app's own, by which its backups name it too.
	FileName   = "seadex-scout"
	peopleName = "accounts"
)

// LiveDir is the live files' folder below dir, which nothing but the app
// opens and no backup tool copies.
func LiveDir(dir string) string { return filepath.Join(dir, "sqlite-live") }

// Reason is why the store could not be opened: the class of the daemon's
// hold state.
type Reason string

// The open failures' reasons.
const (
	// ReasonUnreadable is a file that is gone, damaged or not readable.
	ReasonUnreadable Reason = "store_unreadable"
	// ReasonFormat is a file another version of the app wrote.
	ReasonFormat Reason = "store_format"
	// ReasonUpdateFailed is an update of the tables that did not go through.
	// The files are as they were.
	ReasonUpdateFailed Reason = "store_update_failed"
)

// OpenError is an Open failure of the app's file the daemon answers with its
// hold state. The files are left as they were, and their folder stays locked
// until Release, so a store command run beside the daemon refuses.
type OpenError struct {
	Err    error
	set    *sqlitestore.Set
	Reason Reason
}

// People is the file of who may use the app, which opens without the app's.
func (e *OpenError) People() (*sqlitestore.DB, error) {
	if e.set == nil {
		return nil, e.Err
	}
	return e.set.DB(peopleName)
}

func (e *OpenError) Error() string { return fmt.Sprintf("store: %s: %v", e.Reason, e.Err) }
func (e *OpenError) Unwrap() error { return e.Err }

// Release unlocks the folder.
func (e *OpenError) Release() error {
	if e.set == nil {
		return nil
	}
	return e.set.Close(context.Background())
}

// ErrLocked matches an Open refused because another process has the store
// open; the daemon exits 1 on it.
var ErrLocked = sqlitestore.ErrLocked

// Options configures Open. Every hook is nil in the daemon.
type Options struct {
	// BeforeLines runs after a write is on the disk and before its queued
	// diagnostics lines are written.
	BeforeLines func(ctx context.Context)
	// OnSaved receives each topic a write changed, with whose rows changed where
	// the topic is of persons, once that is on the disk and what the write left
	// for AfterCommit has run, so that whoever reads now reads the new state. The
	// next write waits for it, so it must neither write nor wait.
	OnSaved func(topic string, persons []string)
	// OnUnknown runs once, after the first write nobody knows the end of: the
	// process must stop. It must not write.
	OnUnknown func()
	// OnFactsChanged runs after Damaged or BackupFault changed. It must not write.
	OnFactsChanged func()
	// Refuse, when set, is asked at the end of each write, by its op's name;
	// its error refuses the write as a full disk does. Tests set it.
	Refuse func(op string) error
	// Told runs after each write that changed topics, before Write returns. Tests
	// set it.
	Told func(topics []string)
	// Opened receives the open file, for a test that lets its saves fail.
	Opened func(*sqlitestore.DB)
	// Settings are the sections whose tables stand in the app's file. nil is a set
	// that opens no secret, enough for a command beside the stopped app.
	Settings *settings.Sections
	// Now is the clock of the times the store writes. nil is time.Now.
	Now func() time.Time
	// Build names this build.
	Build string
	// RanBefore says that the app has run here, so that a folder with no store
	// has lost it and gets no new one.
	RanBefore bool
}

func (o *Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// Store is the open file.
type Store struct {
	restored Restore
	set      *sqlitestore.Set
	db       *sqlitestore.DB
	// turn is held by the write that runs, until what follows it has run.
	turn chan struct{}
	// joined is what each save of Join left for Settle, by its number.
	joined   map[uint64]func()
	joinedMu sync.Mutex
	closed   func()
	backups  *backup.Backups
	// peopleDamagedAt is PeopleDamagedAt, nil for never.
	peopleDamagedAt atomic.Pointer[time.Time]
	opening         string
	conf            backup.Config
	opts            Options
	care            []retention
	stopping        atomic.Bool
	damaged         atomic.Bool
}

func config(dir string, o *Options) sqlitestore.Config {
	sections := o.Settings
	if sections == nil {
		sections = settings.New(nil)
	}
	return sqlitestore.Config{
		Dir: LiveDir(dir), Version: o.Build,
		Files: []sqlitestore.File{
			{Name: peopleName, Parts: []sqlitestore.Part{accessdb.Part(), signin.Part}},
			{Name: FileName, Parts: []sqlitestore.Part{sections.All.Part(), appPart()}},
		},
	}
}

// appPart is the app's tables. Before the app's 1.0 with this store, a
// change of schema.sql needs a new file and the release note says so; from
// then on it is a new step.
func appPart() sqlitestore.Part {
	return sqlitestore.Part{
		Name:     "app",
		Steps:    []sqlitestore.Step{{SQL: schema}},
		NoBackup: noBackup,
		Restored: restored,
		WentBack: wentBack,
	}
}

// Open opens the store in dir and, when dir holds nothing of a store and no
// backup and the app never ran here, makes it. Its error matches ErrLocked when
// another process has the store open and is an *OpenError for every other
// failure.
func Open(ctx context.Context, dir string, o Options) (*Store, error) { //nolint:gocritic // hugeParam: the store keeps a copy
	st := &Store{opts: o, turn: make(chan struct{}, 1), joined: map[uint64]func(){}, opening: rand.Text()}
	st.conf = BackupConfig(dir, &st.opts)
	st.conf.Open = func() *sqlitestore.Set { return st.set }
	if err := os.MkdirAll(st.conf.Store.Dir, 0o700); err != nil {
		return nil, &OpenError{Reason: ReasonUnreadable, Err: err}
	}
	var err error
	if st.backups, err = backup.New(st.conf); err != nil {
		return nil, &OpenError{Reason: ReasonUnreadable, Err: err}
	}
	st.set, err = sqlitestore.Open(ctx, st.conf.Store)
	if errors.Is(err, sqlitestore.ErrMissing) && !errors.Is(err, sqlitestore.ErrLogAlone) && st.firstStart(ctx) {
		st.set, err = sqlitestore.Create(ctx, st.conf.Store)
	}
	if err != nil {
		return nil, classifyOpen(err, nil)
	}
	if st.db, err = st.set.DB(FileName); err != nil {
		return nil, classifyOpen(err, st.set)
	}
	from, at, _, err := st.backups.Source(ctx, FileName)
	if err != nil {
		return nil, classifyOpen(err, st.set)
	}
	st.restored = Restore{At: at, BackupAt: from.Made}
	if o.Opened != nil {
		o.Opened(st.db)
	}
	st.follow()
	return st, nil
}

// follow hears of the saves that the settings' calls make by themselves: which section
// is new, and that nobody knows how one ended.
func (st *Store) follow() {
	st.db.OnSaved(func(all []sqlitestore.Change) {
		for _, c := range all {
			if section, is := strings.CutPrefix(c.Kind, "settings."); is && st.opts.OnSaved != nil {
				st.opts.OnSaved(SectionTopic(section), nil)
			}
		}
	})
	closed := make(chan struct{})
	st.closed = sync.OnceFunc(func() { close(closed) })
	go func() {
		select {
		case <-st.db.Stopped():
			st.turn <- struct{}{} // a Write that met it tells of it first
			defer func() { <-st.turn }()
			st.classify(context.Background(), OpSettings, ErrUnknown)
		case <-closed:
		}
	}()
}

// firstStart reports that nothing says the app has run here: a store that is
// gone beside its backups or its key file is an outage, never a new install.
func (st *Store) firstStart(ctx context.Context) bool {
	if st.opts.RanBefore {
		return false
	}
	found, err := st.HasBackup(ctx)
	return err == nil && !found
}

// File is the app's own file, for a library that saves in it by itself (Join).
func (st *Store) File() (*sqlitestore.DB, error) {
	if st.stopping.Load() {
		return nil, fmt.Errorf("%w: %w", ErrStopping, sqlitestore.ErrClosed)
	}
	return st.db, nil
}

// People is the file of who may use the app, or why it does not open.
func (st *Store) People() (*sqlitestore.DB, error) { return st.set.DB(peopleName) }

func classifyOpen(err error, set *sqlitestore.Set) error {
	switch {
	case errors.Is(err, sqlitestore.ErrLocked):
		return err
	case errors.Is(err, sqlitestore.ErrNewer), errors.Is(err, sqlitestore.ErrEdited):
		return &OpenError{Reason: ReasonFormat, Err: err, set: set}
	case errors.Is(err, sqlitestore.ErrRule), errors.Is(err, sqlitestore.ErrNoRoom):
		return &OpenError{Reason: ReasonUpdateFailed, Err: err, set: set}
	default:
		return &OpenError{Reason: ReasonUnreadable, Err: err, set: set}
	}
}

// Opening is a word of its own for each opening: a place a client read under
// another one may name other rows, since a restore comes between two.
func (st *Store) Opening() string { return st.opening }

// Close waits for every write and read and closes the store.
func (st *Store) Close() error {
	st.closed()
	return st.set.Close(context.Background())
}

// Damaged reports that a read or a write met damage in the file.
func (st *Store) Damaged() bool { return st.damaged.Load() }

func (st *Store) noteDamage(op string, err error) {
	if !errors.Is(err, sqlitestore.ErrDamaged) || !st.damaged.CompareAndSwap(false, true) {
		return
	}
	slog.Error("the store is damaged; stop the container and restore a backup", "op", op, "error", err)
	st.factsChanged()
}

func (st *Store) factsChanged() {
	if st.opts.OnFactsChanged != nil {
		st.opts.OnFactsChanged()
	}
}
