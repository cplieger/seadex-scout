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
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/access/accessdb"
	"github.com/cplieger/go/health/v2"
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
	// ReasonUnreadable is a file that cannot be opened, for what OpenError.Why says.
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
	Err error
	// Files are the store's, of which the people's can be open.
	Files *Files
	// At is when it was met.
	At     time.Time
	Reason Reason
	// Why is one of the words of whyNot for ReasonUnreadable, else "".
	Why string
}

// Conditions are what is wrong, for the health and the figures of the hold state: that the
// store does not open, and what its backups say by themselves.
func (e *OpenError) Conditions() []health.Condition {
	own := health.Condition{Code: string(e.Reason), ID: FileName, Level: health.LevelProblem, Since: e.At.UTC().Truncate(time.Second), Unhealthy: true}
	if e.Why != "" {
		own.Facts.SetText(factReason, health.Text(e.Why))
	}
	return append([]health.Condition{own}, e.Files.Backups.State(time.Now()).Conditions...)
}

// People is the file of who may use the app, which opens without the app's.
func (e *OpenError) People() (*sqlitestore.DB, error) {
	if e.Files.Set() == nil {
		return nil, e.Err
	}
	return e.Files.Set().DB(peopleName)
}

func (e *OpenError) Error() string { return fmt.Sprintf("store: %s: %v", e.Reason, e.Err) }
func (e *OpenError) Unwrap() error { return e.Err }

// Release unlocks the folder.
func (e *OpenError) Release() error {
	if e.Files.Set() == nil {
		return nil
	}
	return e.Files.Set().Close(context.Background())
}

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
	// OnFactsChanged runs when Conditions can have changed. It must not write.
	OnFactsChanged func()
	// KeepAll is asked before a backup is removed, and while it says true none is. nil
	// says false.
	KeepAll func() bool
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
	// SignIn are the settings that stand in the people's file. nil is a set that nobody opens.
	SignIn *signin.Settings
	// Now is the clock of the times the store writes. nil is time.Now.
	Now func() time.Time
	// Build names this build.
	Build string
	// Signs are what only an installation has that ran before, such as its key file or a
	// backup elsewhere: beside one of them a folder with no store has lost it (Store.Lost).
	Signs []string
}

func (o *Options) sections() *settings.Sections {
	if o.Settings == nil {
		o.Settings = settings.New(nil)
	}
	return o.Settings
}

func (o *Options) signIn() *signin.Settings {
	if o.SignIn == nil {
		o.SignIn = signin.NewSettings()
	}
	return o.SignIn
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
	files    *Files
	db       *sqlitestore.DB
	// turn is held by the write that runs, until what follows it has run.
	turn chan struct{}
	// joined is what each save of Join left for Settle, by its number.
	joined   map[uint64]func()
	joinedMu sync.Mutex
	closed   func()
	// damagedAt is when a read or a write first met damage in the app's file, nil for never.
	damagedAt atomic.Pointer[time.Time]
	known     health.LastKnown
	// knownSignIn is known of the settings beside the people.
	knownSignIn health.LastKnown
	opening     string
	opts        Options
	care        []retention
	stopping    atomic.Bool
	// uncleanEnds is what UncleanEnds answers.
	uncleanEnds uint64
	// cutOff is what CutOff answers.
	cutOff bool
	// broughtBack is that one of the files came from a backup.
	broughtBack bool
}

func config(dir string, o *Options) sqlitestore.Config {
	return sqlitestore.Config{
		Dir: LiveDir(dir), Version: o.Build, Signs: o.Signs,
		Files: []sqlitestore.File{
			{Name: peopleName, Parts: []sqlitestore.Part{accessdb.Part(), o.signIn().Part()}},
			{Name: FileName, Parts: append(o.sections().Parts(), appPart())},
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

// Files are the files of the store and their backups, from before they are open.
type Files struct {
	Backups *backup.Backups
	set     atomic.Pointer[sqlitestore.Set]
	conf    backup.Config
	opts    Options
	// keyGone is what GoByKey has been given.
	keyGone atomic.Pointer[func() bool]
}

// GoByKey has the backups ask gone from now on whether the key file has gone and the app alone still
// has its key. While it says so no restore is taken, which would start the app anew, and no backup
// goes.
func (f *Files) GoByKey(gone func() bool) { f.keyGone.Store(&gone) }

// NewFiles answers the files in dir as o opens them, and touches none.
func NewFiles(dir string, o Options) (*Files, error) { //nolint:gocritic // hugeParam: they keep a copy
	f := &Files{opts: o}
	f.conf = BackupConfig(dir, &f.opts)
	f.conf.Open, f.conf.KeyGone = f.Set, func() bool { gone := f.keyGone.Load(); return gone != nil && (*gone)() }
	var err error
	f.Backups, err = backup.New(f.conf)
	return f, err
}

// Set are the open files, nil before Open. After an *OpenError they are those that opened.
func (f *Files) Set() *sqlitestore.Set { return f.set.Load() }

// Config is what the files are opened with.
func (f *Files) Config() sqlitestore.Config { return f.conf.Store }

// Open opens the store in dir as Files.Open does.
func Open(ctx context.Context, dir string, o Options) (*Store, error) { //nolint:gocritic // hugeParam: the store keeps a copy
	f, err := NewFiles(dir, o)
	if err != nil {
		return nil, err
	}
	return f.Open(ctx)
}

// Open opens the store and, when there is none, makes it. Its error matches
// sqlitestore.ErrLocked when another process has it open, sqlitestore.ErrNotMounted when a
// new one would be gone with the container, and is an *OpenError for every other failure.
func (f *Files) Open(ctx context.Context) (*Store, error) {
	st := &Store{files: f, opts: f.opts, turn: make(chan struct{}, 1), joined: map[uint64]func(){}, opening: rand.Text()}
	set, err := sqlitestore.Open(ctx, f.conf.Store)
	if errors.Is(err, sqlitestore.ErrMissing) && !errors.Is(err, sqlitestore.ErrLogAlone) {
		set, err = f.create(ctx)
	}
	if err != nil {
		return nil, f.classifyOpen(err)
	}
	f.set.Store(set)
	if st.db, err = set.DB(FileName); err != nil {
		return nil, f.classifyOpen(err)
	}
	from, at, _, err := f.Backups.Source(ctx, FileName)
	if err != nil {
		return nil, f.classifyOpen(err)
	}
	var off Millis
	if err = st.View(ctx, func(r *ReadTx) (err error) {
		if off, err = Value[Millis](r, "select feed_keys_off_at from meta"); err != nil {
			return err
		}
		return st.readEnds(r)
	}); err != nil {
		return nil, f.classifyOpen(err)
	}
	st.restored = Restore{At: at, BackupAt: from.Made, FeedKeysOff: off != 0}
	if at.IsZero() {
		st.restored.At = off.TimeOrZero()
	}
	_, peopleAt, _, _ := f.Backups.Source(ctx, peopleName) // the sign-in tells of people that are not open
	st.broughtBack = !at.IsZero() || !peopleAt.IsZero()
	if f.opts.Opened != nil {
		f.opts.Opened(st.db)
	}
	st.follow()
	return st, nil
}

// create makes a new store, which remembers it where one of before has left something.
func (f *Files) create(ctx context.Context) (*sqlitestore.Set, error) {
	set, err := sqlitestore.Create(ctx, f.conf.Store)
	if errors.Is(err, sqlitestore.ErrLost) || errors.Is(err, sqlitestore.ErrSilent) {
		return sqlitestore.CreateAnew(ctx, f.conf.Store)
	}
	return set, err
}

// BroughtBack reports that a backup has taken the place of one of the files.
func (st *Store) BroughtBack() bool { return st.broughtBack }

// Lost reports that the store stands in the place of one that is gone, and nobody has chosen yet
// between a backup and a fresh start. It holds over a restart. A restore ends it.
func (st *Store) Lost() bool { return st.files.Set().Lost() }

// Left names where something of a store of before lies, and says what could not be read.
func (f *Files) Left(ctx context.Context) ([]string, error) {
	return sqlitestore.Left(ctx, f.conf.Store)
}

// StartFresh is for a person who has chosen to begin with nothing.
func (st *Store) StartFresh(ctx context.Context) error {
	if !st.Lost() {
		return nil
	}
	defer st.factsChanged()
	return st.files.Set().StartFresh(ctx)
}

// follow hears of the saves that the settings' calls make by themselves: which section
// is new, and that nobody knows how one ended.
func (st *Store) follow() {
	hear := func(all []sqlitestore.Change) {
		for _, c := range all {
			if section, is := strings.CutPrefix(c.Kind, "settings."); is && st.opts.OnSaved != nil {
				st.opts.OnSaved(SectionTopic(section), nil)
			}
		}
	}
	st.db.OnSaved(hear)
	if people, err := st.People(); err == nil {
		people.OnSaved(hear)
	}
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

// Files are the store's files and their backups.
func (st *Store) Files() *Files { return st.files }

// File is the app's own file, for a library that saves in it by itself (Join).
func (st *Store) File() (*sqlitestore.DB, error) {
	if st.stopping.Load() {
		return nil, fmt.Errorf("%w: %w", ErrStopping, sqlitestore.ErrClosed)
	}
	return st.db, nil
}

// People is the file of who may use the app, or why it does not open.
func (st *Store) People() (*sqlitestore.DB, error) { return st.files.Set().DB(peopleName) }

func (f *Files) classifyOpen(err error) error {
	switch {
	case errors.Is(err, sqlitestore.ErrLocked), errors.Is(err, sqlitestore.ErrNotMounted):
		return err
	case errors.Is(err, sqlitestore.ErrNewer), errors.Is(err, sqlitestore.ErrEdited):
		return &OpenError{Reason: ReasonFormat, Err: err, Files: f, At: f.opts.now()}
	case errors.Is(err, sqlitestore.ErrRule), errors.Is(err, sqlitestore.ErrNoRoom):
		return &OpenError{Reason: ReasonUpdateFailed, Err: err, Files: f, At: f.opts.now()}
	default:
		return &OpenError{Reason: ReasonUnreadable, Why: whyOf(err, keptFrom(f.conf.Store.Dir)), Err: err, Files: f, At: f.opts.now()}
	}
}

// Opening is a word of its own for each opening: a place a client read under
// another one may name other rows, since a restore comes between two.
func (st *Store) Opening() string { return st.opening }

// Close waits for every write and read and closes the store.
func (st *Store) Close() error {
	st.closed()
	return st.files.Set().Close(context.Background())
}

func (st *Store) noteDamage(op string, err error) {
	now := st.opts.now()
	if !errors.Is(err, sqlitestore.ErrDamaged) || !st.damagedAt.CompareAndSwap(nil, &now) {
		return
	}
	slog.Error("store.file.damaged", "detail", "stop the container and restore a backup", "op", op, "error", err)
	st.factsChanged()
}

func (st *Store) factsChanged() {
	if st.opts.OnFactsChanged != nil {
		st.opts.OnFactsChanged()
	}
}
