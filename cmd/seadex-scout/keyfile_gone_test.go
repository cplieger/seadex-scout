package main

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/status"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// madeKeyFile is a key file of no installation, at a path of its own.
func madeKeyFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "other", "other.key")
	kf, err := sealed.OpenKeyFile(t.Context(), path)
	if err == nil {
		err = errors.Join(kf.Create(t.Context()), kf.Close())
	}
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func moveFile(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

// TestTheKeyFileGoesAway: while only the app's memory has the key, nothing that the app does can
// end it or keep a secret that the next start could not open, and it says what comes first. With
// the file back all of it works again, and for a day more nothing goes by its age.
func TestTheKeyFileGoesAway(t *testing.T) {
	for name, tc := range map[string]struct {
		away   func(t *testing.T, path string)
		reason string
	}{
		"the file is gone": {reason: "missing", away: func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}},
		"its folder is gone": {reason: "missing", away: func(t *testing.T, path string) {
			if err := os.RemoveAll(filepath.Dir(path)); err != nil {
				t.Fatal(err)
			}
		}},
		"that of another installation lies there": {reason: "another_key", away: func(t *testing.T, path string) { moveFile(t, madeKeyFile(t), path) }},
		"it holds no key any more": {reason: "damaged", away: func(t *testing.T, path string) {
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			rec := capture.Default(t)
			p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
			owner := p.atHomeBrowser()
			authenticator := owner.setUp(t, "")
			session, path := p.ownerSession(t, time.Now()), p.deps.keyPath
			run := p.madeByCall(t, session)
			right, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			made, err := filepath.Glob(filepath.Join(store.BackupsDir(p.deps.dir), store.FileName+"-*.db"))
			if err != nil || len(made) == 0 {
				t.Fatalf("the backups = %v, %v, want one", made, err)
			}
			backup := filepath.Base(made[0])
			key := p.c.reach.key
			if key.look(t.Context()) || p.c.reach.lockedOut() {
				t.Fatal("the key file counts as gone while it is there")
			}
			command := func(words ...string) string {
				var said strings.Builder
				runStoreCommand(words, p.dir, &said, &said)
				return said.String()
			}
			if got := command("restore", backup); !strings.Contains(got, "Stop it first") {
				t.Errorf("store restore beside the running app says %q, want to stop it first", got)
			}
			tc.away(t, path)
			if tc.reason != "another_key" { // the command cannot tell whose key lies there
				if got := command("restore", backup); !strings.Contains(got, "a stop would lose it") || strings.Contains(got, "Stop it first") {
					t.Errorf("store restore says %q, want not to stop the app", got)
				}
				if got := command("help"); !strings.Contains(got, "put the file back before you stop it") {
					t.Errorf("store help says %q, want the key file first", got)
				}
			}
			for range 2 {
				if !key.look(t.Context()) {
					t.Fatal("nobody has seen that the key file is gone")
				}
			}
			if n := rec.CountLevel(slog.LevelError, "store.key.gone"); n != 1 || !rec.HasAttr("store.key.gone", "reason", tc.reason) || !rec.HasAttr("store.key.gone", "path", path) {
				t.Errorf("%d ERROR lines tell it, want one with the path and the reason %s: %v", n, tc.reason, rec.Messages())
			}
			if got := p.c.reach.conditions(t.Context()); len(got) != 1 || got[0].Code != "key_file_gone" {
				t.Errorf("the conditions = %+v, want key_file_gone alone", got)
			} else if err := status.Codes().Check(got[0]); err != nil {
				t.Error(err)
			}
			for _, r := range p.unhealthy() {
				if strings.HasPrefix(r, "key_file") {
					t.Errorf("/healthz says %q, though the app works and a restart is what it must not get", r)
				}
			}
			if !p.c.reach.lockedOut() {
				t.Error("something may go by its age though a restart would lock the owner out")
			}

			const first = "Put the key file back first"
			refused := func(what string, w *httptest.ResponseRecorder, status int, code string) {
				t.Helper()
				body := w.Body.String()
				if w.Code != status || !strings.Contains(body, `"code":"`+code+`"`) || !strings.Contains(body, first) || strings.Contains(body, "start it again") || !strings.Contains(envelopeOf(w).Remediation, first) {
					t.Errorf("%s = %d %s, want %d %s that says what comes first", what, w.Code, body, status, code)
				}
			}
			refused("a restore", p.call(t, session, http.MethodPost, "/api/backups/restore", []byte(`{"run":"`+run+`"}`)), http.StatusConflict, "backup_key_file_gone")
			if code, _, errs := adminRun(t, p.adminSocket(t), "new-key"); code != 1 || !strings.Contains(errs, first) {
				t.Errorf("new-key: exit %d, %q; want 1 and what comes first", code, errs)
			}
			is := section[settings.ArrConnection](t, p, session, settings.SectionSonarr)
			w := p.putSection(t, session, settings.SectionSonarr, is.Tag, is.Value, "api_key", "made-up-new-key")
			refused("a new key of Sonarr", w, http.StatusConflict, "secret_key_file_gone")
			if got := p.c.secrets.held().Secrets[settings.SecretSonarrAPIKey].Value.Reveal(); got != harnessKeys.sonarrKey {
				t.Error("the key that was refused is in use")
			}
			other := is.Value
			other.PublicURL = "http://sonarr.example.org"
			if w := p.putSection(t, session, settings.SectionSonarr, is.Tag, other); w.Code/100 != 2 {
				t.Errorf("a setting that is no secret = %d %s, want it saved", w.Code, w.Body)
			}
			b := p.atHomeBrowser()
			s := stepOf(t, b.ask(t, http.MethodPost, "/api/auth/login/password", passwordBody(harnessOwner, madeUpPassword, "")))
			s = stepOf(t, b.ask(t, http.MethodPost, "/api/auth/login/code", `{"ticket":"`+s.Pending.Ticket+`","code":"`+totpCode(t, authenticator, 1)+`"}`))
			if s.SignedIn == nil {
				t.Errorf("the code of the authenticator app = %+v, want the owner signed in", s)
			}
			w = b.ask(t, http.MethodPost, "/api/auth/totp/begin", `{}`)
			refused("a new authenticator app", w, http.StatusConflict, "secret_key_file_gone")
			for _, path := range []string{"/api/auth/totp/begin", "/api/auth/pending/totp/begin", "/api/backups/restore", "/api/settings/sonarr"} { // nobody else learns of it
				method, body := http.MethodPost, `{"ticket":"made-up"}`
				if strings.HasSuffix(path, "sonarr") {
					method = http.MethodPut
				}
				if w := p.atHomeBrowser().ask(t, method, path, body); w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), first) {
					t.Errorf("without a sign-in %s = %d %s, want 401", path, w.Code, w.Body)
				}
			}
			if n := p.again.Load(); n != 0 {
				t.Fatalf("the app has begun to start again %d times", n)
			}

			if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, right, 0o600)); err != nil {
				t.Fatal(err)
			}
			if key.look(t.Context()) || rec.CountLevel(slog.LevelInfo, "store.key.back") != 1 {
				t.Errorf("with the file back the app does not say so: %v", rec.Messages())
			}
			if got := p.c.reach.conditions(t.Context()); len(got) != 0 {
				t.Errorf("with the file back the conditions = %+v, want none", got)
			}
			if code, _, errs := adminRun(t, p.adminSocket(t), "new-key"); code != 1 || !strings.Contains(errs, "it needs no new one") {
				t.Errorf("new-key with the file back: exit %d, %q; want 1 and that it needs none", code, errs)
			}
			p.backupCall(t, session, http.MethodPost, "restore", `{"run":"`+run+`"}`, http.StatusAccepted, nil)
			if n := p.again.Load(); n != 1 {
				t.Errorf("after a restore with the file back the app has begun to start again %d times, want once", n)
			}
		})
	}
}

// TestAKeyFolderThatHangsHoldsNoOtherSave: the look at the key file for a new secret comes before
// the turn of its save.
func TestAKeyFolderThatHangsHoldsNoOtherSave(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	key := p.c.reach.key
	key.turn <- struct{}{} // a look that has no answer
	defer func() { <-key.turn }()
	is := section[settings.ArrConnection](t, p, owner, settings.SectionSonarr)
	filters := section[settings.Filters](t, p, owner, settings.SectionFilters)
	ctx, giveUp := context.WithCancel(t.Context())
	defer giveUp()
	waits := make(chan struct{})
	go func() {
		defer close(waits)
		r := p.request(t, owner, http.MethodPut, "/api/settings/"+settings.SectionSonarr, sectionBody(t, is.Value, "api_key", "made-up-new-key")).WithContext(ctx)
		r.Header.Set("If-Match", strconv.Quote(is.Tag))
		p.serveDaemon(t, r)
	}()
	time.Sleep(300 * time.Millisecond) // the save of the secret waits by now
	if w := p.putSection(t, owner, settings.SectionFilters, filters.Tag, wholeFilters(&settings.Filters{RequireDualAudio: true})); w.Code != http.StatusOK {
		t.Errorf("another save = %d %s, want 200", w.Code, w.Body)
	}
	select {
	case <-waits:
		t.Error("another save waited for the look at the key file")
	default:
	}
	giveUp()
	<-waits
	began := time.Now()
	p.write(t, func(tx *store.Tx) error {
		ctx, sq := tx.Read().SQL()
		_ = p.c.refuseSecret(ctx, sq, settings.SectionSonarr, []string{"secrets.api_key"}) // it goes by the last look
		return nil
	})
	if took := time.Since(began); took > keyLookLimit/2 {
		t.Errorf("inside of a save the key file is looked at for %v", took)
	}
}

// TestTheDataGoesAwayWithItsKeyFile: one message tells both, since whoever follows it brings both
// back. The key file has its own one once the data is back without it, and at all times where it
// lies elsewhere.
func TestTheDataGoesAwayWithItsKeyFile(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.owner(t)
	away := filepath.Join(t.TempDir(), "away")
	if err := os.Mkdir(away, 0o700); err != nil {
		t.Fatal(err)
	}
	live, keys := store.LiveDir(p.deps.dir), filepath.Dir(p.deps.keyPath)
	take := func(dir string) { moveFile(t, dir, filepath.Join(away, filepath.Base(dir))) }
	back := func(dir string) { moveFile(t, filepath.Join(away, filepath.Base(dir)), dir) }
	want := func(when string, lines int, codes ...string) {
		t.Helper()
		var got []string
		wrong, _ := p.c.reads.Wrong(t.Context())
		for i := range wrong {
			got = append(got, strings.TrimSuffix(wrong[i].Code+" "+wrong[i].ID, " "))
		}
		if slices.Sort(got); !slices.Equal(got, codes) {
			t.Errorf("%s the conditions are %q, want %q", when, got, codes)
		}
		if n := rec.CountLevel(slog.LevelError, "store.key.gone"); n != lines {
			t.Errorf("%s %d lines tell of the key file, want %d", when, n, lines)
		}
	}
	want("before it", 0)
	for range 2 {
		take(live)
		take(keys)
		p.c.reach.key.look(t.Context())
		want("with all of it away", 0, "store_gone accounts", "store_gone seadex-scout")
		if !p.c.reach.lockedOut() {
			t.Error("something may go by its age though a restart would lose the key")
		}
		back(live)
		back(keys)
		want("with all of it back", 0)
	}
	take(live)
	take(keys)
	p.c.reach.key.look(t.Context())
	back(live)
	want("with the data back alone", 1, "key_file_gone")
	back(keys)
	p.c.reach.key.look(t.Context())
	want("with the key file back", 1)

	p.close(t)
	p.deps.keyPath = filepath.Join(t.TempDir(), "elsewhere", "seadex-scout.key")
	moveFile(t, keys, filepath.Dir(p.deps.keyPath))
	p.compose(t, harnessOptions{noSeed: true, keyPath: p.deps.keyPath})
	take(live)
	if err := os.Remove(p.deps.keyPath); err != nil {
		t.Fatal(err)
	}
	p.c.reach.key.look(t.Context())
	want("with a key file that lay elsewhere", 2, "key_file_gone", "store_gone accounts", "store_gone seadex-scout")
}

// TestTheLogSaysWhatIsWrongWithAFileThatWasPutBack: whoever put a file back that is not the right one has
// done what the alert asks, and would restart next. So each new reason is a line of its own, and an
// old one is not told twice.
func TestTheLogSaysWhatIsWrongWithAFileThatWasPutBack(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.owner(t)
	key, path := p.c.reach.key, p.deps.keyPath
	right, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	since := time.Time{}
	look := func(what string, gone bool) {
		t.Helper()
		for range 2 {
			if key.look(t.Context()) != gone {
				t.Fatalf("%s: the key file counts as gone: %t, want %t", what, !gone, gone)
			}
			p.clock.advance(time.Minute)
		}
		if at := key.gone.Load(); gone && since.IsZero() {
			since = at.since
		} else if gone && !at.since.Equal(since) {
			t.Errorf("%s: it is gone since %v, want since the first look, %v", what, at.since, since)
		}
	}
	put := func(b []byte, owner int) {
		t.Helper()
		if err := errors.Join(os.Remove(path), os.WriteFile(path, b, 0o600), os.Chown(path, owner, -1)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	look("without it", true)
	// What a look cannot tell ends nothing: the folder can be made again by root, and closed to the app.
	want := []string{"missing", "damaged", "no_access", "another_key"}
	if os.Getuid() == 0 { // nobody else can give a file away, and nothing is closed to root
		want = []string{"missing", "wrong_owner", "another_key"}
		put(right, 65534)
		look("with the right one of another owner", true)
	} else {
		put(nil, -1)
		look("with an empty one", true)
		for _, mode := range []os.FileMode{0, 0o700} {
			if err := os.Chmod(filepath.Dir(path), mode); err != nil {
				t.Fatal(err)
			}
			if mode == 0 {
				look("with a folder that is closed", true)
			}
		}
	}
	if got := goneReason(&fs.PathError{Op: "open", Path: path, Err: syscall.EACCES}); got != "no_access" {
		t.Errorf("a look that may not read says %q, want no_access", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	moveFile(t, madeKeyFile(t), path)
	look("with that of another installation", true)
	put(right, -1)
	look("with the right one", false)
	if got := rec.AttrValuesExact("store.key.gone", "reason"); !slices.Equal(got, want) {
		t.Errorf("the lines have the reasons %q, want %q", got, want)
	}
	if n := rec.CountLevel(slog.LevelInfo, "store.key.back"); n != 1 {
		t.Errorf("%d lines say that it is back, want one", n)
	}
	said := rec.AttrValuesExact("store.key.gone", "detail")
	for i := range said {
		if !strings.Contains(said[i], wirespec.PutKeyFileBack) || slices.Contains(said[:i], said[i]) {
			t.Errorf("the line for %s says %q, want words of its own and what comes first", want[i], said[i])
		}
	}
}

// TestTheAppWaitsForItsKeyFileBeforeItEnds: a save whose end nobody knows makes the app start
// again, and a restore does. While only its memory has the key it waits with that, and begins
// within a minute after the file is back.
func TestTheAppWaitsForItsKeyFileBeforeItEnds(t *testing.T) {
	rec := capture.Default(t)
	path := madeKeyFile(t)
	kf, err := sealed.OpenKeyFile(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeKeyFile(kf) })
	synctest.Test(t, func(t *testing.T) {
		begin := func() (ended context.Context, e *ending) {
			ctx, cancel := context.WithCancelCause(t.Context())
			e = &ending{cancel: cancel}
			e.key.Store(&keyFile{sealer: kf.Sealer(), path: path, now: time.Now, turn: make(chan struct{}, 1)})
			go e.begin(t.Context(), errUnknownCommit)
			return ctx, e
		}
		ended, _ := begin()
		if synctest.Wait(); context.Cause(ended) != errUnknownCommit {
			t.Errorf("with the key file there the app ends for %v, want it at once for the save", context.Cause(ended))
		}

		moveFile(t, path, path+".aside")
		ended, _ = begin()
		time.Sleep(time.Hour)
		if ended.Err() != nil {
			t.Error("the app has ended though only its memory has the key")
		}
		if n := rec.CountLevel(slog.LevelWarn, "app.restart.postponed"); n != 1 || !rec.AttrContains("app.restart.postponed", "detail", "Put the key file back first") {
			t.Errorf("%d WARN lines say that the app waits and for what, want one: %v", n, rec.Messages())
		}
		moveFile(t, path+".aside", path)
		time.Sleep(time.Minute + time.Second)
		if context.Cause(ended) != errUnknownCommit {
			t.Errorf("a minute after the key file is back the app ends for %v, want the save", context.Cause(ended))
		}
	})
}

// TestTheLoopsLookAtTheKeyFile: both the running app and one whose store does not open find out
// by themselves that the key file is gone, and tell it as a condition.
func TestTheLoopsLookAtTheKeyFile(t *testing.T) {
	gone := func(c []health.Condition) bool { return len(c) == 1 && c[0].Code == "key_file_gone" }
	t.Run("while the store does not open", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		p.close(t)
		held := &store.OpenError{Why: "damaged", Err: errors.New("made-up"), Files: p.c.db.db.Files()}
		re, kf, err := holdReach(t.Context(), &p.deps, held)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = re.close(); closeKeyFile(kf) })
		if kf.Sealer().KeyIDs().Current == "" {
			t.Fatal("the key file did not open")
		}
		if err := os.Remove(p.deps.keyPath); err != nil {
			t.Fatal(err)
		}
		if _, access := heldLook(held, re)(t.Context()); !gone(slices.DeleteFunc(access, func(c health.Condition) bool { return c.Code == "accounts_unavailable" })) {
			t.Errorf("the conditions = %+v, want key_file_gone", access)
		}
	})
	t.Run("the running app, each minute", func(t *testing.T) {
		up := newUpstreamFakes(t)
		synctest.Test(t, func(t *testing.T) {
			p := newPassHarness(t, up, harnessOptions{inBubble: true})
			ctx, stop := context.WithCancel(t.Context())
			var loops sync.WaitGroup
			loops.Go(func() { _ = p.deps.marks.Run(ctx) })
			loops.Go(func() { runFeedWatch(ctx, p.c) })
			defer func() { stop(); loops.Wait() }()
			aside := filepath.Join(p.dir, "aside.key")
			for range 3 {
				time.Sleep(10*time.Minute + 20*time.Second)
				moveFile(t, p.deps.keyPath, aside)
				time.Sleep(61 * time.Second)
				if got := p.c.reach.conditions(t.Context()); !gone(got) {
					t.Errorf("a minute after the file went the conditions = %+v, want key_file_gone", got)
				}
				moveFile(t, aside, p.deps.keyPath)
				time.Sleep(61 * time.Second)
				if got := p.c.reach.conditions(t.Context()); len(got) != 0 {
					t.Errorf("a minute after it is back the conditions = %+v, want none", got)
				}
			}
		})
	})
	t.Run("the running app", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		if err := os.Remove(p.deps.keyPath); err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); runFeedWatch(ctx, p.c) }()
		defer func() { stop(); <-done }()
		for end := time.Now().Add(10 * time.Second); !gone(p.c.reach.conditions(t.Context())); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("the conditions = %+v, want key_file_gone", p.c.reach.conditions(t.Context()))
			}
		}
	})
}
