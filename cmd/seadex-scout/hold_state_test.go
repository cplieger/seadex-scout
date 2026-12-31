package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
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
	f, err := st.Backups().List(t.Context())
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

// heldServer is the hold state's server over the people's file as it is.
func heldServer(t *testing.T, d *composeDeps, held *store.OpenError) *server.Server {
	t.Helper()
	re, kf, err := holdReach(t.Context(), d, held)
	t.Cleanup(func() { closeKeyFile(kf) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = re.close() })
	srv, err := holdServer(d, held, re, kf.Sealer())
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

// TestALostStoreIsNoFirstStart: with the live folder gone and no backup, the key
// file still says that the app has run here, so it holds. A reset then makes a
// new store, in which somebody can set up an account.
func TestALostStoreIsNoFirstStart(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	p.close(t)
	if err := errors.Join(os.RemoveAll(store.LiveDir(p.dir)), os.RemoveAll(store.BackupsDir(p.dir))); err != nil {
		t.Fatal(err)
	}
	_, held, err := openOrHold(t.Context(), &p.deps)
	if err != nil || held == nil || held.Reason != store.ReasonUnreadable {
		t.Fatalf("open = hold %v, error %v; want the hold state", held, err)
	}
	_ = held.Release()
	if code := runStoreCommand([]string{"reset", "seadex-scout"}, p.dir, t.Output(), t.Output()); code != 0 {
		t.Fatalf("store reset exits %d", code)
	}
	p.compose(t, harnessOptions{noSeed: true})
	if w := p.atHomeBrowser().ask(t, http.MethodGet, "/api/auth/state", ""); !strings.Contains(w.Body.String(), `"setup_required":true`) {
		t.Errorf("the state of the sign-in after a reset = %d %s, want a setup", w.Code, w.Body)
	}
}

// TestAKeyFileOnADiskThatIsGoneIsNoFirstStart: a key file that is a link to a disk that
// is not there still says that the app has run here.
func TestAKeyFileOnADiskThatIsGoneIsNoFirstStart(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	p.close(t)
	if err := errors.Join(
		os.RemoveAll(store.LiveDir(p.dir)), os.RemoveAll(store.BackupsDir(p.dir)),
		os.Remove(p.deps.keyPath), os.Symlink(filepath.Join(t.TempDir(), "gone", "key"), p.deps.keyPath),
	); err != nil {
		t.Fatal(err)
	}
	db, held, err := openOrHold(t.Context(), &p.deps)
	if err != nil || held == nil || held.Reason != store.ReasonUnreadable {
		t.Fatalf("open = a store %t, hold %v, error %v; want the hold state", db.db != nil, held, err)
	}
	_ = held.Release()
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
	b, err := backup.New(store.BackupConfig(dir, &d.open))
	if err != nil {
		t.Fatal(err)
	}
	if f, err := b.List(t.Context()); err != nil || len(f.Backups) != 1 || f.Backups[0].Fits != "" {
		t.Fatalf("the backups = %+v, %v; want the people's alone, which fits", f.Backups, err)
	}
	if got := newestBackup(t.Context(), &d); got != "none" {
		t.Errorf("newestBackup = %q, want none", got)
	}
}

func TestHoldState(t *testing.T) {
	cases := map[string]struct {
		file  func(t *testing.T, dir string) string
		class store.Reason
	}{
		"a truncated file":   {truncatedStore, store.ReasonUnreadable},
		"an unreadable file": {garbageStore, store.ReasonUnreadable},
		"another build's":    {otherBuildStore, store.ReasonFormat},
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
			if err != nil || held == nil || held.Reason != tc.class {
				t.Fatalf("open = hold %v, error %v; want the hold state with %s", held, err, tc.class)
			}
			t.Cleanup(func() { _ = held.Release() })
			sentence := "the store cannot be opened (" + string(tc.class) + "); stop the container and run " +
				"seadex-scout store restore <backup> or seadex-scout store reset seadex-scout"
			if got := failingHealth(marks); !slices.Equal(got, []string{"seadex-scout is starting or stopping", sentence}) {
				t.Errorf("failing health checks before Ready = %v, want the status's sentence and %q", got, sentence)
			}

			srv := heldServer(t, &d, held)
			https, _, err := srv.Handlers(9119)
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
			for _, want := range append([]string{string(tc.class)}, holdCommands...) {
				if !strings.Contains(w.Body.String(), want) {
					t.Errorf("the hold text lacks %q:\n%s", want, w.Body.String())
				}
			}

			synctest.Test(t, func(t *testing.T) {
				rec := capture.Default(t)
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				ownHealth(ctx, marks)
				go func() {
					defer close(done)
					serveHold(ctx, &d, held)
				}()
				synctest.Wait()
				code, body := getHealthz(t, marks)
				var got struct {
					Status  string   `json:"status"`
					Reasons []string `json:"reasons"`
				}
				if err := json.Unmarshal([]byte(body), &got); err != nil || code != http.StatusServiceUnavailable ||
					got.Status != "unhealthy" || !slices.Equal(got.Reasons, []string{sentence}) || strings.Contains(body, dir) {
					t.Errorf("/healthz in the hold state = %d %s, want 503 naming only %q", code, body, sentence)
				}
				errorLine := func(when string, want int) {
					t.Helper()
					if n := rec.CountLevel(slog.LevelError, "the store cannot be opened"); n != want {
						t.Errorf("hold ERROR lines %s = %d, want %d: %v", when, n, want, rec.Messages())
					}
					for _, cmd := range holdCommands {
						if !rec.Contains(cmd) {
							t.Errorf("the hold ERROR line %s does not name %q: %v", when, cmd, rec.Messages())
						}
					}
					if v, _ := rec.AttrValue("the store cannot be opened", "reason"); v != string(tc.class) {
						t.Errorf("the hold ERROR line's reason %s = %q, want %s", when, v, tc.class)
					}
					if v, _ := rec.AttrValue("the store cannot be opened", "newest_backup"); v != newest {
						t.Errorf("the hold ERROR line's newest_backup %s = %q, want %s", when, v, newest)
					}
				}
				errorLine("at start", 1)
				time.Sleep(holdLogInterval)
				synctest.Wait()
				errorLine("after 10 minutes", 2)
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
