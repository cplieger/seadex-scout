package store_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/sqlitestore"
	libtest "github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

var opTest = store.Op{Name: "test.write"}

// saveKey writes a feed key, the plainest row there is.
func saveKey(name string) func(*store.Tx) error {
	return func(tx *store.Tx) error {
		_, err := tx.ExecFor([]string{store.TopicFeedKeys}, "insert into feed_keys (name, prefix, suffix, hash, created_at) values (?, 'a', 'b', ?, 1)", name, name)
		return err
	}
}

func live(dir string) string { return filepath.Join(store.LiveDir(dir), "seadex-scout.db") }

func TestOpen(t *testing.T) {
	open := func(t *testing.T, dir string, o store.Options) *store.Store {
		t.Helper()
		st, err := store.Open(t.Context(), dir, o)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		return st
	}
	held := func(t *testing.T, dir string, o store.Options, want store.Reason) *store.OpenError {
		t.Helper()
		_, err := store.Open(t.Context(), dir, o)
		oerr, ok := errors.AsType[*store.OpenError](err)
		if !ok || oerr.Reason != want {
			t.Fatalf("Open = %v, want an OpenError for %s", err, want)
		}
		return oerr
	}
	t.Run("a new folder gets a store that keeps what it is given", func(t *testing.T) {
		dir := t.TempDir()
		st := open(t, dir, store.Options{})
		first := st.Opening()
		storetest.Write(t, st, saveKey("one"))
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		st = open(t, dir, store.Options{})
		defer func() { _ = st.Close() }()
		if n := storetest.Count(t, st, "feed_keys", ""); n != 1 {
			t.Errorf("%d keys after a restart, want 1", n)
		}
		if st.Opening() == first {
			t.Error("two openings have one word")
		}
	})
	t.Run("a store that is made in the place of one that is gone says so until somebody has chosen", func(t *testing.T) {
		for what, leave := range map[string]func(t *testing.T, dir, key, place string){
			"nothing":     nil,
			"its backups": func(t *testing.T, dir, _, _ string) { backedUp(t, open(t, dir, store.Options{}), dir) },
			"its backups in a folder beside those of others": func(t *testing.T, _, _, place string) {
				was := t.TempDir()
				backedUp(t, open(t, was, store.Options{}), was)
				if err := os.CopyFS(filepath.Join(place, "usb"), os.DirFS(store.BackupsDir(was))); err != nil {
					t.Fatal(err)
				}
			},
			"its key file": func(t *testing.T, _, key, _ string) {
				if err := os.WriteFile(key, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			},
		} {
			t.Run(what, func(t *testing.T) {
				dir, place, key := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "app.key")
				if leave != nil {
					leave(t, dir, key, place)
				}
				opts := store.Options{Signs: []string{key, filepath.Join(place, "*", "seadex-scout-*.db")}}
				says := func(st *store.Store, want bool, when string) {
					t.Helper()
					n := 0
					for _, c := range st.Conditions(t.Context()) {
						if c.Code == sqlitestore.CondLost {
							n++
						}
					}
					if st.Lost() != want || n > 1 || (n == 1) != want {
						t.Errorf("%s: lost %t, and %d conditions; want %t", when, st.Lost(), n, want)
					}
				}
				st := open(t, dir, opts)
				says(st, leave != nil, "the first start")
				if at, err := st.Files().Left(t.Context()); err != nil || (len(at) == 1) != (leave != nil) {
					t.Errorf("left: %q, %v", at, err)
				}
				if err := st.Close(); err != nil {
					t.Fatal(err)
				}
				st = open(t, dir, opts)
				says(st, leave != nil, "the second start")
				if err := st.StartFresh(t.Context()); err != nil {
					t.Fatal(err)
				}
				says(st, false, "once somebody has chosen")
				if err := st.Close(); err != nil {
					t.Fatal(err)
				}
				st = open(t, dir, opts)
				defer func() { _ = st.Close() }()
				says(st, false, "the start after that")
			})
		}
	})
	t.Run("a file that is gone beside that of the people is no first start, and the people's still opens", func(t *testing.T) {
		dir := t.TempDir()
		if err := errors.Join(open(t, dir, store.Options{}).Close(), os.Remove(live(dir)), os.RemoveAll(live(dir)+"-wal")); err != nil {
			t.Fatal(err)
		}
		oerr := held(t, dir, store.Options{}, store.ReasonUnreadable)
		defer func() { _ = oerr.Release() }()
		if _, err := oerr.People(); err != nil || !errors.Is(oerr, sqlitestore.ErrMissing) {
			t.Errorf("Open = %v, and the people's file %v; want ErrMissing and nil", oerr, err)
		}
	})
	t.Run("a damaged file of the people leaves the app's open", func(t *testing.T) {
		dir := t.TempDir()
		if err := open(t, dir, store.Options{}).Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(store.LiveDir(dir), "accounts.db"), []byte("damaged"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := open(t, dir, store.Options{}).People(); err == nil {
			t.Error("the damaged file opened")
		}
	})
	t.Run("a damaged file is left as it is", func(t *testing.T) {
		dir := t.TempDir()
		if err := open(t, dir, store.Options{}).Close(); err != nil {
			t.Fatal(err)
		}
		garbage := []byte("this is no database, only a text that is long enough to be read as a page header")
		if err := os.WriteFile(live(dir), garbage, 0o600); err != nil {
			t.Fatal(err)
		}
		_ = held(t, dir, store.Options{}, store.ReasonUnreadable).Release()
		if got, err := os.ReadFile(live(dir)); err != nil || !slices.Equal(got, garbage) {
			t.Errorf("the file after the refused opening: %d bytes, %v", len(got), err)
		}
	})
	t.Run("one process at a time, also in the hold state", func(t *testing.T) {
		dir := t.TempDir()
		st := open(t, dir, store.Options{})
		if _, err := store.Open(t.Context(), dir, store.Options{}); !errors.Is(err, sqlitestore.ErrLocked) {
			t.Errorf("a second opening = %v, want ErrLocked", err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(live(dir), []byte("damaged"), 0o600); err != nil {
			t.Fatal(err)
		}
		oerr := held(t, dir, store.Options{}, store.ReasonUnreadable)
		if _, err := store.Open(t.Context(), dir, store.Options{}); !errors.Is(err, sqlitestore.ErrLocked) {
			t.Errorf("an opening beside the hold state = %v, want ErrLocked", err)
		}
		if err := oerr.Release(); err != nil {
			t.Fatal(err)
		}
		_ = held(t, dir, store.Options{}, store.ReasonUnreadable).Release()
	})
}

// backedUp leaves in dir the backups of st, which is gone then.
func backedUp(t *testing.T, st *store.Store, dir string) {
	t.Helper()
	storetest.Backup(t, st)
	if err := errors.Join(st.Close(), os.RemoveAll(store.LiveDir(dir))); err != nil {
		t.Fatal(err)
	}
}

func TestWrite(t *testing.T) {
	t.Run("an error takes everything back and tells nobody", func(t *testing.T) {
		rec := capture.Default(t)
		st := storetest.Open(t, func(o *store.Options) { o.OnSaved = func(topic string, _ []string) { t.Errorf("heard %s", topic) } })
		mine, after := errors.New("mine"), false
		err := st.Write(t.Context(), opTest, func(tx *store.Tx) error {
			tx.Log().Info("saved")
			tx.AfterCommit(func() { after = true })
			return errors.Join(saveKey("one")(tx), mine)
		})
		if !errors.Is(err, mine) || after || rec.Count("saved") != 0 {
			t.Errorf("Write = %v, after the commit %t, lines %v", err, after, rec.Messages())
		}
		if n := storetest.Count(t, st, "feed_keys", ""); n != 0 {
			t.Errorf("%d keys, want none", n)
		}
	})
	t.Run("a page hears each topic of a write once, and whose it is", func(t *testing.T) {
		heard := make(chan string, 9)
		st := storetest.Open(t, func(o *store.Options) {
			o.OnSaved = func(topic string, persons []string) { heard <- strings.Join(append([]string{topic}, persons...), " ") }
		})
		storetest.Write(t, st, func(tx *store.Tx) error {
			tx.Changed(store.TopicRuns, store.TopicRuns)
			tx.ChangedOf(store.TopicLastSeen, "anna")
			return saveKey("one")(tx)
		})
		storetest.Write(t, st, func(tx *store.Tx) error {
			_, err := tx.ExecFor([]string{store.TopicFeedKeys}, "update feed_keys set name = 'x' where id = 99")
			return err
		})
		storetest.Write(t, st, func(tx *store.Tx) error { tx.Changed(store.TopicCopy); return nil })
		for _, want := range []string{store.TopicFeedKeys, store.TopicLastSeen + " anna", store.TopicRuns, store.TopicCopy} {
			if got := <-heard; got != want {
				t.Errorf("heard %q, want %q", got, want)
			}
		}
		if n := storetest.Rev(t, st); n != 2 {
			t.Errorf("%d writes changed something, want 2", n)
		}
	})
	t.Run("a page hears of a write once what the app keeps in memory of it is new", func(t *testing.T) {
		var inMemory, early atomic.Bool
		heard := make(chan struct{}, 1)
		st := storetest.Open(t, func(o *store.Options) {
			o.OnSaved = func(string, []string) {
				early.Store(!inMemory.Load())
				heard <- struct{}{}
			}
		})
		storetest.Write(t, st, func(tx *store.Tx) error {
			tx.AfterCommit(func() {
				time.Sleep(50 * time.Millisecond) // whoever tells at once tells now
				inMemory.Store(true)
			})
			return saveKey("one")(tx)
		})
		<-heard
		if early.Load() {
			t.Error("the page heard before the copy in memory was new, so it reads the old one under the new version")
		}
	})
	t.Run("the lines of a write come after it, with who it was for", func(t *testing.T) {
		rec := capture.Default(t)
		st := storetest.Open(t)
		ctx := store.WithActor(store.WithRun(store.WithActor(t.Context(), store.ActorScout), 7), "anna")
		err := st.Write(ctx, opTest, func(tx *store.Tx) error {
			tx.Log().Info("saved", "k", "v")
			if rec.Count("saved") != 0 {
				t.Errorf("lines before the commit: %v", rec.Messages())
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for attr, want := range map[capture.AttrName]string{"actor": "anna", "run_id": "7", "k": "v"} {
			if got, _ := rec.AttrValueExact("saved", attr); got != want {
				t.Errorf("%s = %q, want %q", attr, got, want)
			}
		}
		if got := store.LineAttrs(store.WithActor(store.WithRun(t.Context(), 0), "")); len(got) != 0 {
			t.Errorf("no actor and run 0 give %v", got)
		}
	})
	t.Run("one number for everything a write changed", func(t *testing.T) {
		st := storetest.Open(t)
		var a, b, c uint64
		storetest.Write(t, st, func(tx *store.Tx) (err error) {
			if a, err = tx.Seq(); err != nil {
				return err
			}
			b, err = tx.Seq()
			return err
		})
		storetest.Write(t, st, func(tx *store.Tx) (err error) { c, err = tx.Seq(); return err })
		if a == 0 || a != b || c != a+1 {
			t.Errorf("numbers %d, %d, then %d", a, b, c)
		}
	})
	t.Run("what follows a write runs before the next write begins", func(t *testing.T) {
		st := storetest.Open(t)
		first, release := make(chan struct{}), make(chan struct{})
		var order []string
		done := make(chan error, 1)
		go func() {
			done <- st.Write(t.Context(), store.Op{Name: "first"}, func(tx *store.Tx) error {
				tx.AfterCommit(func() { close(first); <-release; order = append(order, "after the first") })
				return nil
			})
		}()
		<-first
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := st.Write(ctx, store.Op{Name: "impatient"}, func(*store.Tx) error { t.Error("a write ran beside another"); return nil }); !errors.Is(err, context.Canceled) {
			t.Errorf("a write whose caller left while it waited = %v, want canceled", err)
		}
		go close(release)
		storetest.Write(t, st, func(*store.Tx) error { order = append(order, "the second"); return nil })
		if err := <-done; err != nil || !slices.Equal(order, []string{"after the first", "the second"}) {
			t.Errorf("order %q, %v", order, err)
		}
	})
	t.Run("a full disk refuses and the store goes on", func(t *testing.T) {
		rec := capture.Default(t)
		var db *sqlitestore.DB
		st := storetest.Open(t, storetest.File(&db))
		undo := libtest.RefuseSaves(t, db, store.ErrFull)
		if err := st.Write(t.Context(), opTest, saveKey("one")); !errors.Is(err, store.ErrFull) {
			t.Errorf("Write = %v, want ErrFull", err)
		}
		if rec.CountLevel(slog.LevelError, "store.write.no_room") != 1 {
			t.Errorf("lines %v", rec.Messages())
		}
		undo()
		storetest.Write(t, st, saveKey("one"))
	})
	t.Run("a write nobody knows the end of stops the store, once", func(t *testing.T) {
		rec := capture.Default(t)
		var db *sqlitestore.DB
		stopped := 0
		st, err := store.Open(t.Context(), t.TempDir(), store.Options{
			OnUnknown: func() { stopped++ }, Opened: func(f *sqlitestore.DB) { db = f },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = st.Close() }()
		libtest.LoseTrack(t, db, libtest.Stored)
		if err := st.Write(t.Context(), opTest, saveKey("one")); !errors.Is(err, store.ErrUnknown) {
			t.Fatalf("Write = %v, want ErrUnknown", err)
		}
		if err := st.Write(t.Context(), opTest, saveKey("two")); !errors.Is(err, store.ErrStopping) {
			t.Errorf("the next write = %v, want ErrStopping", err)
		}
		if err := st.View(t.Context(), func(*store.ReadTx) error { return nil }); !errors.Is(err, store.ErrStopping) {
			t.Errorf("the next read = %v, want ErrStopping", err)
		}
		if stopped != 1 || rec.CountLevel(slog.LevelError, "store.write.failed") != 1 {
			t.Errorf("stopped %d times, lines %v", stopped, rec.Messages())
		}
	})
	t.Run("damage is told once", func(t *testing.T) {
		rec := capture.Default(t)
		var db *sqlitestore.DB
		changed := 0
		st := storetest.Open(t, storetest.File(&db), func(o *store.Options) { o.OnFactsChanged = func() { changed++ } })
		libtest.FailReads(t, db, sqlitestore.ErrDamaged)
		for range 2 {
			if err := st.View(t.Context(), func(*store.ReadTx) error { return nil }); !errors.Is(err, store.ErrDamaged) {
				t.Fatalf("View = %v, want ErrDamaged", err)
			}
		}
		if changed != 1 || rec.CountLevel(slog.LevelError, "store.file.damaged") != 1 {
			t.Errorf("told %d times, lines %v", changed, rec.Messages())
		}
		libtest.FailReads(t, db, nil)
		if all := st.Conditions(t.Context()); len(all) != 1 || all[0].Code != sqlitestore.CondDamaged || all[0].ID != store.FileName || time.Since(all[0].Since) > time.Minute {
			t.Errorf("the conditions = %+v, want the app's file damaged since now", all)
		}
	})
}

func TestCodes(t *testing.T) {
	code := func(err error) string {
		for _, c := range store.Codes {
			if errors.Is(err, c.Err) {
				return c.Code
			}
		}
		return ""
	}
	for err, want := range map[error]string{
		store.ErrUnknown: "outcome_unknown", store.ErrStopping: "store_unavailable", store.ErrFull: "store_full",
		sqlitestore.ErrBusy: "store_unavailable", sqlitestore.ErrClosed: "store_unavailable", store.ErrDamaged: "store_damaged",
		context.Canceled: "",
	} {
		if got := code(err); got != want {
			t.Errorf("%v answers %q, want %q", err, got, want)
		}
	}
}

// TestJSONColumn: a value comes back as it was, also into a variable that
// held another one.
func TestJSONColumn(t *testing.T) {
	type body struct {
		List []string `json:"list,omitzero"`
		N    int      `json:"n,omitempty"`
	}
	st := storetest.Open(t)
	storetest.Read(t, st, func(r *store.ReadTx) error {
		for _, want := range []body{{N: 1, List: []string{"b", "a"}}, {List: []string{}}, {}} {
			got := body{N: 9, List: []string{"old"}}
			_, _, err := store.One(r, func(scan store.Scan) (struct{}, error) { return struct{}{}, scan(store.JSON(&got)) }, "select ?", store.JSON(want))
			if err != nil {
				return err
			}
			if got.N != want.N || !slices.Equal(got.List, want.List) || (got.List == nil) != (want.List == nil) {
				t.Errorf("%+v came back as %+v", want, got)
			}
		}
		if _, _, err := store.One(r, store.Body[body], "select 5"); err == nil {
			t.Error("a number was read as JSON text")
		}
		return nil
	})
}

// TestAJoinedSaveThatWasTakenBackIsNeverSettled: what it left is not done, not by the
// Settle after it and not by that of the next save, which gets its number.
func TestAJoinedSaveThatWasTakenBackIsNeverSettled(t *testing.T) {
	lines := capture.Default(t)
	var file *sqlitestore.DB
	st := storetest.Open(t, storetest.File(&file))
	var done []string
	save := func(name string, end error) error {
		return file.Save(t.Context(), func(ctx context.Context, sq *sqlitestore.Tx) error {
			err := st.Join(ctx, sq, store.OpSettings, func(tx *store.Tx) error {
				tx.Log().Info("settings.section.saved", "section", name)
				tx.AfterCommit(func() { done = append(done, name) })
				return nil
			})
			return errors.Join(err, end)
		})
	}
	settle := func(want ...string) {
		t.Helper()
		if err := st.Settle(t.Context()); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(done, want) {
			t.Errorf("done %q, want %q", done, want)
		}
		if got := lines.AttrValuesExact("settings.section.saved", "section"); !slices.Equal(got, want) {
			t.Errorf("lines of the saves %q, want %q", got, want)
		}
	}
	if err := save("taken back", errTakenBack); !errors.Is(err, errTakenBack) {
		t.Fatalf("the save = %v, want it taken back", err)
	}
	settle()
	if err := save("kept", nil); err != nil {
		t.Fatal(err)
	}
	settle("kept")
}

var errTakenBack = errors.New("the disk is full")
