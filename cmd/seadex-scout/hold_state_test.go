package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/scheduler/v3/trigger"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/server/porttest"
	"github.com/cplieger/seadex-scout/internal/status"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// truncatedStore writes a store file and cuts it to three pages, so the
// open fails on the file rather than in a page read.
func truncatedStore(t *testing.T, dir string) string {
	t.Helper()
	path := writeStoreFile(t, dir)
	if err := os.Truncate(path, 3*int64(os.Getpagesize())); err != nil {
		t.Fatal(err)
	}
	return path
}

// backUp leaves a backup of another store in dir and answers its name.
func backUp(t *testing.T, dir string) string {
	t.Helper()
	st := storetest.Open(t)
	name := storetest.Backup(t, st)
	f, err := st.Files().Backups.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f.Dir, store.BackupsDir(dir)); err != nil {
		t.Fatal(err)
	}
	return name
}

// holdCommands are the two offline remedies every hold answer names.
var holdCommands = []string{"seadex-scout store restore <backup>", "seadex-scout store reset seadex-scout"}

// heldServer is the hold state's server over the people's file as it is, with its ports open.
func heldServer(t *testing.T, d *composeDeps, held *store.OpenError) (*server.Server, *reach) {
	t.Helper()
	d.listen = loopback
	re, kf := holdReach(t.Context(), d, held)
	t.Cleanup(func() { closeKeyFile(kf) })
	t.Cleanup(func() { _ = re.close() })
	srv, err := holdServer(d, held, re, newConditionLog())
	if err == nil {
		err = re.openPorts(t.Context(), d, srv)
	}
	if err != nil {
		t.Fatal(err)
	}
	return srv, re
}

// TestALostStoreIsNoFirstStart: with the live folder gone, the key file or a backup still says
// that the app has run here. So each start waits at the first setup, which asks everybody for
// the code where there is a backup; the container is unhealthy, the log says both ways on and
// where something lies, and before somebody has chosen no backup is made and no check runs,
// also none that a schedule outside asks for.
func TestALostStoreIsNoFirstStart(t *testing.T) {
	remove := func(t *testing.T, all ...string) {
		t.Helper()
		for _, at := range all {
			if err := os.RemoveAll(at); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, tc := range map[string]struct {
		leave    func(t *testing.T, p *passHarness)
		left     func(p *passHarness) string
		backup   bool
		unsigned bool // the key file cannot be read, so nobody can sign in
	}{
		"its key file alone": {
			leave: func(t *testing.T, p *passHarness) { remove(t, store.BackupsDir(p.dir)) },
			left:  func(p *passHarness) string { return p.deps.keyPath },
		},
		"its key file on a disk that is gone": {
			unsigned: true,
			leave: func(t *testing.T, p *passHarness) {
				remove(t, store.BackupsDir(p.dir), p.deps.keyPath)
				if err := os.Symlink(filepath.Join(t.TempDir(), "gone", "key"), p.deps.keyPath); err != nil {
					t.Fatal(err)
				}
			},
			left: func(p *passHarness) string { return p.deps.keyPath },
		},
		"a backup alone": {
			backup: true,
			leave:  func(t *testing.T, p *passHarness) { remove(t, p.deps.keyPath) },
			left:   func(p *passHarness) string { return store.BackupsDir(p.dir) },
		},
		"a backup alone, on another disk": {
			backup: true,
			leave: func(t *testing.T, p *passHarness) {
				if err := os.Rename(store.BackupsDir(p.dir), filepath.Join(p.deps.backupPlace, "usb")); err != nil {
					t.Fatal(err)
				}
				remove(t, p.deps.keyPath)
			},
			left: func(p *passHarness) string { return filepath.Join(p.deps.backupPlace, "usb") },
		},
	} {
		t.Run(name, func(t *testing.T) {
			o := harnessOptions{noSeed: true, place: t.TempDir()}
			p := newPassHarness(t, newUpstreamFakes(t), o)
			if tc.backup {
				p.owner(t)
				storetest.Backup(t, p.c.db.db)
			}
			p.close(t)
			remove(t, store.LiveDir(p.dir))
			tc.leave(t, p)
			before := len(p.backupFiles(t))
			rec := capture.Default(t)
			for _, when := range []string{"the first start", "the second start"} {
				if when != "the first start" {
					p.close(t)
				}
				p.compose(t, o)
				sayLost(t.Context(), p.c.db.db, p.deps.keyPath)
				wantAPIStore(t, p.c.reads, "in the place of the one that is gone, "+when, wire.HealthFailing, sqlitestore.CondLost)
				ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
				p.c.runNights(ctx)
				cancel()
				if after := len(p.backupFiles(t)); after != before || !p.c.db.db.Lost() {
					t.Errorf("%s: %d backups and lost %t before anybody has set the app up, want the %d of before and true", when, after, p.c.db.db.Lost(), before)
				}
			}
			at := rec.AttrValuesExact("store.data.missing", "found_at")
			if n := rec.CountLevel(slog.LevelError, "store.data.missing"); n != 2 || len(at) != 2 || !strings.Contains(at[1], tc.left(p)) || strings.Count(at[1], " ") > 0 {
				t.Errorf("%d ERROR lines of two starts say that the store is gone, and something at %q; want two, and %s", n, at, tc.left(p))
			}
			people := p.c.reach.people
			p.c.reach.people = nil
			if p.c.setUp(t.Context()) || !p.c.db.db.Lost() {
				t.Error("with accounts that do not open the app counts as set up, so as if somebody had chosen")
			}
			p.c.reach.people = people
			p.runComposedExecutor(t)
			deadline := func(when string, want bool) {
				t.Helper()
				if got := p.c.ex.Deadline(p.c.cadence); got.IsZero() == want || p.c.ex.Overdue(p.c.cadence, p.clock.now().Add(1000*time.Hour)) != want {
					t.Errorf("%s the next check has to be done by %v, want a deadline: %t", when, got, want)
				}
				if page, _ := p.scrape(t).value(seriesDeadline, nil); (page != 0) != want {
					t.Errorf("%s /metrics has the deadline %v, want one: %t", when, page, want)
				}
			}
			deadline("before anybody has chosen", false)
			if says := p.torznabAnswer(t, "/nyaa/api?t=caps", "k").Body.String(); !strings.Contains(says, "data is gone") {
				t.Errorf("before anybody has chosen the feed says %q, want that the data is gone", says)
			}
			if got := p.asked(t); got.OK || got.Reason != "store_lost" || len(p.runRows(t)) != 0 {
				t.Errorf("a check before anybody has chosen = %+v with %d rows, want it refused without one", got, len(p.runRows(t)))
			}
			if tc.unsigned {
				return
			}
			if asked := asksForTheCode(t, p.atHomeBrowser()); asked != tc.backup {
				t.Errorf("the setup code is asked for at home: %t, want %t", asked, tc.backup)
			}
			code, out, errs := adminRun(t, p.adminSocket(t), "setup-token")
			if code != 0 {
				t.Fatalf("setup-token: exit %d, %s", code, errs)
			}
			p.atHomeBrowser().setUp(t, strings.TrimSpace(out))
			ctx, cancel := context.WithCancel(t.Context())
			ended := make(chan struct{})
			go func() { defer close(ended); p.c.runNights(ctx) }()
			for deadline := time.Now().Add(2 * time.Minute); len(p.backupFiles(t)) <= before && time.Now().Before(deadline); {
				time.Sleep(20 * time.Millisecond) // a busy disk takes many seconds for one file
			}
			cancel()
			<-ended
			if p.c.db.db.Lost() {
				t.Error("after somebody has set the app up the store still counts as lost")
			}
			if after := len(p.backupFiles(t)); after <= before {
				t.Errorf("%d backups within two minutes of the setup, want more than the %d of before", after, before)
			}
			deadline("after the choice", true)
			if got := p.asked(t); got.Reason == "store_lost" {
				t.Error("after the choice a check is still refused")
			}
		})
	}
}

// asked is what somebody hears who has asked for a check, as a schedule outside does.
func (p *passHarness) asked(t *testing.T) trigger.Result {
	t.Helper()
	ticket, err := p.c.ex.Submit(passes.Request{Kind: passes.KindFull, Source: passes.SourcePoll})
	if err != nil {
		t.Fatal(err)
	}
	return <-ticket.Result()
}

// backupFiles are the files in the folder of the backups.
func (p *passHarness) backupFiles(t *testing.T) []string {
	t.Helper()
	all, err := filepath.Glob(filepath.Join(store.BackupsDir(p.dir), "*.db"))
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// TestHoldNamesNoBackupOfThePeople: a night makes a file of the people too,
// and that one brings back no store.
func TestHoldNamesNoBackupOfThePeople(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	truncatedStore(t, dir)
	marks := healthmark.New()
	defer marks.Close()
	d := storeDeps(t, dir, marks)
	if err := os.Remove(filepath.Join(store.BackupsDir(dir), backUp(t, dir))); err != nil {
		t.Fatal(err)
	}
	files, err := store.NewFiles(dir, d.open)
	if err != nil {
		t.Fatal(err)
	}
	if f, err := files.Backups.List(t.Context()); err != nil || len(f.Backups) != 1 || f.Backups[0].Fits != "" {
		t.Fatalf("the backups = %+v, %v; want the people's alone, which fits", f.Backups, err)
	}
	if got := newestBackup(t.Context(), files); got != "none" {
		t.Errorf("newestBackup = %q, want none", got)
	}
}

// TestOneCauseKeepsBothFilesShut: a full disk, or a folder that belongs to somebody else, keeps the
// accounts shut with the store, and what helps the one helps both. So one code tells it. For a file
// that is damaged each has its own, since each needs a backup of its own.
func TestOneCauseKeepsBothFilesShut(t *testing.T) {
	for why, tc := range map[string]struct {
		err  error
		says bool
	}{
		store.WhyNoAccess: {err: &fs.PathError{Op: "open", Path: "x", Err: syscall.EACCES}}, store.WhyReadOnly: {err: &fs.PathError{Op: "open", Path: "x", Err: syscall.EROFS}},
		"damaged": {err: sqlitestore.ErrDamaged, says: true},
	} {
		t.Run(why, func(t *testing.T) {
			d := storeDeps(t, t.TempDir(), nil)
			files, err := store.NewFiles(d.dir, d.open)
			if err != nil {
				t.Fatal(err)
			}
			held := &store.OpenError{Why: why, Err: tc.err, Files: files}
			re, kf := holdReach(t.Context(), &d, held)
			t.Cleanup(func() { _ = re.close(); closeKeyFile(kf) })
			_, access := heldConditions(held, re)(t.Context())
			if got := slices.ContainsFunc(access, func(c health.Condition) bool { return c.Code == healthstate.CodeAccountsUnavailable }); got != tc.says {
				t.Errorf("the conditions %+v have accounts_unavailable: %t, want %t", access, got, tc.says)
			}
		})
	}
}

func TestHoldState(t *testing.T) {
	cases := map[string]struct {
		file func(t *testing.T, dir string) string
		why  string
	}{
		"a truncated file":   {truncatedStore, "damaged"},
		"an unreadable file": {garbageStore, "damaged"},
		"another build's":    {otherBuildStore, "other"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := tc.file(t, dir)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			marks := healthmark.New()
			defer marks.Close()
			d := storeDeps(t, dir, marks)
			newest := backUp(t, dir)
			damaged := filepath.Join(store.BackupsDir(dir), "seadex-scout-20991231T000000Z.db")
			if err := os.WriteFile(damaged, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			_, held, err := openOrHold(t.Context(), &d)
			if err != nil || held == nil || held.Why != tc.why {
				t.Fatalf("open = hold %v, error %v; want the hold state with %s", held, err, tc.why)
			}
			t.Cleanup(func() { _ = held.Release() })
			loop, err := marks.Loop(healthmark.LoopHold, holdLease)
			if err != nil {
				t.Fatal(err)
			}

			srv, re := heldServer(t, &d, held)
			https, _, err := porttest.Handlers(re.ports.Load(), srv.Site(), slog.Default())
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			https.ServeHTTP(w, httptest.NewRequest(http.MethodGet, secureURL+"/library", nil))
			if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "60" ||
				w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
				t.Errorf("GET /library = %d, Retry-After %q, Content-Type %q; want the fixed plain-text 503",
					w.Code, w.Header().Get("Retry-After"), w.Header().Get("Content-Type"))
			}
			for _, want := range append([]string{"store_unreadable, " + tc.why}, holdCommands...) {
				if !strings.Contains(w.Body.String(), want) {
					t.Errorf("the hold text lacks %q:\n%s", want, w.Body.String())
				}
			}

			synctest.Test(t, func(t *testing.T) {
				rec := capture.Default(t)
				ctx, cancel := context.WithCancel(t.Context())
				done, said := make(chan struct{}), newConditionLog()
				ownHealth(ctx, marks)
				go func() {
					defer close(done)
					serveHold(ctx, &d, held, said, loop, func(context.Context) (stored, access []health.Condition) { return held.Conditions(), nil }, func(int) bool { return false })
				}()
				synctest.Wait()
				time.Sleep(10 * time.Second) // the verdict is set each 5 seconds
				code, body := getHealthz(t, checksOf(marks, said))
				var got struct {
					Status  string   `json:"status"`
					Reasons []string `json:"reasons"`
				}
				if err := json.Unmarshal([]byte(body), &got); err != nil || code != http.StatusServiceUnavailable ||
					got.Status != "unhealthy" || len(got.Reasons) != 1 || !strings.HasPrefix(got.Reasons[0], sqlitestore.CondUnreadable+": ") || strings.Contains(body, "restore") || strings.Contains(body, dir) {
					t.Errorf("/healthz in the hold state = %d %s, want 503 naming only store_unreadable, and no backup, which helps not for each reason", code, body)
				}
				errorLine := func(when string, want int) {
					t.Helper()
					if n := rec.CountLevel(slog.LevelError, "store.file.open_failed"); n != want {
						t.Errorf("hold ERROR lines %s = %d, want %d: %v", when, n, want, rec.Messages())
					}
					for _, cmd := range holdCommands {
						if !rec.AttrContains("store.file.open_failed", "detail", cmd) {
							t.Errorf("the hold ERROR line %s does not name %q: %v", when, cmd, rec.Messages())
						}
					}
					if v, _ := rec.AttrValue("store.file.open_failed", "reason"); v != tc.why {
						t.Errorf("the hold ERROR line's reason %s = %q, want %s", when, v, tc.why)
					}
					if v, _ := rec.AttrValue("store.file.open_failed", "newest_backup"); v != newest {
						t.Errorf("the hold ERROR line's newest_backup %s = %q, want %s", when, v, newest)
					}
				}
				errorLine("at start", 1)
				time.Sleep(holdLook*holdLogLooks - 10*time.Second)
				synctest.Wait()
				errorLine("after 10 minutes", 2)
				if n := rec.CountLevel(slog.LevelError, "condition.state.began"); n != 1 || !rec.HasAttr("condition.state.began", "code", sqlitestore.CondUnreadable) {
					t.Errorf("%d lines say that store_unreadable began, want one, as over an open store: %v", n, rec.Messages())
				}
				cancel()
				<-done
			})

			if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
				t.Errorf("the hold state changed the store file (read error %v)", err)
			}
		})
	}
}

// The hold state keeps the store's lock, so an offline command run beside the
// daemon refuses and the file stays as it was.
func TestHoldStateKeepsTheLock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := truncatedStore(t, dir)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	marks := healthmark.New()
	defer marks.Close()
	d := storeDeps(t, dir, marks)
	_, held, err := openOrHold(t.Context(), &d)
	if err != nil || held == nil {
		t.Fatalf("open = hold %v, error %v; want the hold state", held, err)
	}
	t.Cleanup(func() { _ = held.Release() })
	key := filepath.Join(dir, "keys", "seadex-scout.key")
	if err := os.MkdirAll(filepath.Dir(key), 0o700); err != nil {
		t.Fatal(err)
	}
	moveFile(t, madeKeyFile(t), key)
	var said strings.Builder
	if code := runStoreCommand([]string{"reset", "seadex-scout"}, dir, io.Discard, &said); code != 1 || !strings.Contains(said.String(), "is running. Stop it first.") {
		t.Errorf("store reset while the daemon holds = exit %d, %q; want 1 and to stop it first", code, said.String())
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Errorf("the refused reset changed the store file (read error %v)", err)
	}
}

// A held lock is no hold state: the daemon exits.
func TestHoldStateNotOnAHeldLock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	holder, err := store.Open(t.Context(), dir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	marks := healthmark.New()
	defer marks.Close()
	d := storeDeps(t, dir, marks)
	_, held, err := openOrHold(t.Context(), &d)
	if !errors.Is(err, sqlitestore.ErrLocked) || held != nil {
		t.Errorf("openOrHold = hold %v, error %v; want ErrLocked and no hold state", held, err)
	}
	if got := failingHealth(marks); !slices.Equal(got, []string{"seadex-scout is starting or stopping"}) {
		t.Errorf("failing health checks = %v, want the status's sentence alone", got)
	}
}

// TestAHoldEndsInTheLog: once the store opens that could not be opened before, the log says that this
// is over, and the next check has its time from then, however long the hold was.
func TestAHoldEndsInTheLog(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	f := skipFixture()
	f.serve(t, p.up, p.clock.now())
	p.runExecuted(t, passes.KindFull)
	held := &store.OpenError{Why: store.WhyNoAccess, Err: errors.New("made-up"), Files: p.c.db.db.Files(), At: time.Now()}
	said, rec := newConditionLog(), capture.Default(t)
	loop, err := healthmark.New().Loop(healthmark.LoopHold, holdLease)
	if err != nil {
		t.Fatal(err)
	}
	over, cancel := context.WithCancel(t.Context())
	cancel()
	serveHold(over, &p.deps, held, said, loop, heldConditions(held, p.c.reach), func(int) bool { return true })
	p.clock.advance(20 * time.Hour)
	p.reopen(t, harnessOptions{held: said, noSeed: true})
	p.c.tell(t.Context())
	const code = sqlitestore.CondUnreadable
	began, ended := rec.AttrValuesExact("condition.state.began", "code"), rec.AttrValuesExact("condition.state.ended", "code")
	if !slices.Contains(began, code) || !slices.Equal(ended, []string{code}) {
		t.Errorf("the log says of %q that it began and of %q that it ended, want %s in both, and nothing else over", began, ended, code)
	}
	if got, want := p.c.ex.Deadline(p.c.cadence), p.clock.now().Add(3*time.Hour); !got.Equal(want) {
		t.Errorf("the next check has to be done by %v, want %v", got, want)
	}
}

// TestNoAdviceToReplaceAStoreThatCanOpenAgain: where the disk is full or the files are kept from the app,
// the log says how to put that right, with no word of a backup, nor on how the data is, which nobody has
// looked at. The hold ends at the first look at which the store can be opened.
func TestNoAdviceToReplaceAStoreThatCanOpenAgain(t *testing.T) {
	for why, step := range map[string]string{
		"full":            "Make room",
		store.WhyNoAccess: fmt.Sprintf("with the right to read and write them. It looks again each minute and then goes on by itself. For that, run `chown -R %d:%d` and `chmod -R u+rwX` as root", os.Getuid(), os.Getgid()),
		store.WhyReadOnly: "without :ro",
	} {
		t.Run(why, func(t *testing.T) {
			p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
			held := &store.OpenError{Why: why, Err: errors.New("made-up"), Files: p.c.db.db.Files(), At: time.Now()}
			synctest.Test(t, func(t *testing.T) {
				rec, began := capture.Default(t), time.Now()
				loop, err := healthmark.New().Loop(healthmark.LoopHold, holdLease)
				if err != nil {
					t.Fatal(err)
				}
				var looks []int
				opens := serveHold(t.Context(), &p.deps, held, newConditionLog(), loop, heldConditions(held, p.c.reach), func(look int) bool {
					looks = append(looks, look)
					return look == 3
				})
				if !opens || !slices.Equal(looks, []int{1, 2, 3}) || time.Since(began) != 3*time.Minute {
					t.Errorf("the hold ends %t after %v with the looks %v, want it at the third, one a minute", opens, time.Since(began), looks)
				}
				if !rec.AttrContains("store.file.open_failed", "detail", step) || !rec.HasAttr("store.file.open_failed", "reason", why) {
					t.Errorf("the line does not say %q: %v", step, rec.Messages())
				}
				for _, wrong := range append([]string{"whole", "every row"}, holdCommands...) {
					if rec.AttrContains("store.file.open_failed", "detail", wrong) {
						t.Errorf("the line says %q of a store that nobody has looked into", wrong)
					}
				}
			})
			if c := held.Conditions()[0]; c.Code != "store_unreadable" {
				t.Errorf("the condition = %+v, want store_unreadable", c)
			} else if is, _ := c.Facts.Text("reason"); is != why {
				t.Errorf("the condition says why %q, want %q", is, why)
			} else if err := status.Codes().Check(c); err != nil {
				t.Error(err)
			}
		})
	}
}
