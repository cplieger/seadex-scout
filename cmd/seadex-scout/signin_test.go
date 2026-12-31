package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/go/storewire/backupapi"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// asksForTheCode reports whether the sign-in's state asks b for the setup
// code.
func asksForTheCode(t *testing.T, b *browser) bool {
	t.Helper()
	w := b.ask(t, http.MethodGet, "/api/auth/state", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/state = %d %s", w.Code, w.Body)
	}
	return strings.Contains(w.Body.String(), `"setup_token_required":true`)
}

// TestSetupAtHome: who opens the address in numbers in the home network is
// asked for no code, also when the app holds something already, and a second setup is refused.
func TestSetupAtHome(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	p.saveOverride(t, 1, movieOverride(1, 11))
	b := p.atHomeBrowser()
	if asksForTheCode(t, b) {
		t.Fatal("somebody at home is asked for the setup code")
	}
	b.setUp(t, "")
	if w := b.ask(t, http.MethodGet, "/api/library", ""); w.Code != http.StatusOK {
		t.Errorf("the library after the setup = %d %s, want 200", w.Code, w.Body)
	}
	w := p.atHomeBrowser().ask(t, http.MethodPost, "/api/auth/setup/password", passwordBody("bob@example.com", madeUpPassword, ""))
	if w.Code != http.StatusConflict {
		t.Errorf("a second setup = %d %s, want 409", w.Code, w.Body)
	}
}

// TestSetupAsksForTheCode: everybody but a direct caller at home gives the
// code the command on the server prints. TestRestoreOnANewServer has the backup in the folder,
// for which everybody does.
func TestSetupAsksForTheCode(t *testing.T) {
	t.Parallel()
	proxied := harnessOptions{trustedProxies: []string{"192.168.1.2"}}
	for name, tc := range map[string]struct {
		o       harnessOptions
		browser func(*browser)
	}{
		"by a name":           {o: harnessOptions{hosts: []string{"scout.lan"}}, browser: func(b *browser) { b.host = "scout.lan" }},
		"from outside":        {browser: func(b *browser) { b.peer = "198.51.100.8:1234" }},
		"through their proxy": {o: proxied, browser: func(b *browser) { b.peer, b.proto = "192.168.1.2:1234", "https" }},
	} {
		t.Run(name, func(t *testing.T) {
			tc.o.noSeed = true
			p := newPassHarness(t, newUpstreamFakes(t), tc.o)
			b := p.atHomeBrowser()
			tc.browser(b)
			if !asksForTheCode(t, b) {
				t.Fatal("no setup code is asked for")
			}
			if w := b.ask(t, http.MethodPost, "/api/auth/setup/password", passwordBody(harnessOwner, madeUpPassword, "")); w.Code != http.StatusUnauthorized && w.Code != http.StatusForbidden {
				t.Errorf("a setup without the code = %d %s, want it refused", w.Code, w.Body)
			}
			code, out, errs := adminRun(t, p.adminSocket(t), "setup-token")
			if code != 0 {
				t.Fatalf("setup-token: exit %d, %s", code, errs)
			}
			b.setUp(t, strings.TrimSpace(out))
		})
	}
}

// TestSignInAfterARestart: a session and a key count on after a restart, and
// signing in again asks for the second factor.
func TestSignInAfterARestart(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	b := p.atHomeBrowser()
	authenticator := b.setUp(t, "")
	key := p.ownerKey(t, reading...)
	p.reopen(t, harnessOptions{noSeed: true})
	if w := b.ask(t, http.MethodGet, "/api/library", ""); w.Code != http.StatusOK {
		t.Errorf("the session of before = %d %s, want 200", w.Code, w.Body)
	}
	if w := p.call(t, key, http.MethodGet, "/api/library", nil); w.Code != http.StatusOK {
		t.Errorf("the key of before = %d %s, want 200", w.Code, w.Body)
	}
	again := p.atHomeBrowser()
	s := stepOf(t, again.ask(t, http.MethodPost, "/api/auth/login/password", passwordBody(harnessOwner, madeUpPassword, "")))
	if s.Pending == nil || s.Pending.Next != "second_factor" {
		t.Fatalf("after the password: %+v, want the second factor asked for", s)
	}
	s = stepOf(t, again.ask(t, http.MethodPost, "/api/auth/login/code", `{"ticket":"`+s.Pending.Ticket+`","code":"`+totpCode(t, authenticator, 1)+`"}`))
	if s.SignedIn == nil {
		t.Errorf("after the code: %+v, want to be signed in", s)
	}
}

// TestRightTakenAway: a right counts from the next call on, and the refusal
// names the one that is missing.
func TestRightTakenAway(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	key := p.ownerKey(t, working...)
	recheck := func() *httptest.ResponseRecorder {
		return p.call(t, key, http.MethodPost, "/api/entries/1/ignore", nil)
	}
	if w := recheck(); w.Code != http.StatusOK {
		t.Fatalf("with the right = %d %s, want 200", w.Code, w.Body)
	}
	owner := p.principal(t, p.ownerSession(t, time.Now()))
	if err := p.c.reach.people.SetAPIKeyRights(t.Context(), owner, key.keyID, reading); err != nil {
		t.Fatal(err)
	}
	w := recheck()
	if env := envelopeOf(w); w.Code != http.StatusForbidden || env.Code != access.CodeRightRequired || !strings.Contains(env.Message, "triage") {
		t.Errorf("without it = %d %s, want 403 auth_right_required naming triage", w.Code, w.Body)
	}
}

// TestSignInNeedsHTTPS signs the owner in over TLS and behind a trusted proxy
// that says https, and in each way that is plain HTTP: those are refused with
// no cookie set, the last with a word on where to go.
func TestSignInNeedsHTTPS(t *testing.T) {
	t.Parallel()
	const proxy = "192.168.1.2:1234"
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true, trustedProxies: []string{"192.168.1.2"}})
	authenticator := p.atHomeBrowser().setUp(t, "")
	skew := int64(-1) // each code counts once, and the setup spent this one
	for _, tc := range []struct {
		name  string
		peer  string
		proto string
		tls   bool
		want  int
	}{
		{name: "over TLS", peer: "198.51.100.8:1234", tls: true, want: http.StatusOK},
		{name: "behind a trusted proxy saying https", peer: proxy, proto: "https", want: http.StatusOK},
		{name: "behind a trusted proxy over TLS saying http", peer: proxy, proto: "http", tls: true, want: http.StatusForbidden},
		{name: "behind a trusted proxy saying nothing", peer: proxy, want: http.StatusForbidden},
		{name: "from a stranger saying https", peer: "198.51.100.7:1234", proto: "https", want: http.StatusForbidden},
		{name: "over plain HTTP", peer: homePeer, want: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			post := func(path, body string) *httptest.ResponseRecorder {
				r := httptest.NewRequest(http.MethodPost, plainURL+path, strings.NewReader(body))
				r.RemoteAddr = tc.peer
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Sec-Fetch-Site", "same-origin")
				if tc.proto != "" {
					r.Header.Set("X-Forwarded-Proto", tc.proto)
					r.Header.Set("X-Forwarded-For", "192.168.1.30")
				}
				if tc.tls {
					r.TLS = &tls.ConnectionState{}
				}
				return p.serveDaemon(t, r)
			}
			w := post("/api/auth/login/password", passwordBody(harnessOwner, madeUpPassword, ""))
			if tc.want == http.StatusOK {
				skew++
				w = post("/api/auth/login/code", `{"ticket":"`+stepOf(t, w).Pending.Ticket+`","code":"`+totpCode(t, authenticator, skew)+`"}`)
			}
			var got *http.Cookie
			for _, c := range w.Result().Cookies() {
				if strings.HasSuffix(c.Name, "seadex_scout_session") {
					got = c
				}
			}
			if tc.want != http.StatusOK {
				if w.Code != tc.want || got != nil {
					t.Errorf("sign-in = %d %s, cookie %+v; want %d and no cookie", w.Code, w.Body, got, tc.want)
				}
				return
			}
			if w.Code != http.StatusOK {
				t.Fatalf("sign-in = %d %s", w.Code, w.Body)
			}
			if got == nil || got.Name != "__Host-seadex_scout_session" || !got.Secure || !got.HttpOnly || got.Path != "/" || got.Domain != "" {
				t.Errorf("session cookie = %+v, want __Host-seadex_scout_session, Secure, HttpOnly, Path=/, no Domain", got)
			}
		})
	}
}

// TestSignInFromAnotherSite: a sign-in that another site's page sends, or
// that does not say where it comes from, is refused before the password is
// looked at.
func TestSignInFromAnotherSite(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.owner(t)
	for name, site := range map[string]string{"another site": "cross-site", "no word on it": ""} {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, secureURL+"/api/auth/login/password", strings.NewReader(passwordBody(harnessOwner, madeUpPassword, "")))
			r.Header.Set("Content-Type", "application/json")
			if site != "" {
				r.Header.Set("Sec-Fetch-Site", site)
			}
			if w := p.serveDaemon(t, r); w.Code != http.StatusForbidden || len(w.Result().Cookies()) != 0 {
				t.Errorf("= %d %s, want 403 and no cookie", w.Code, w.Body)
			}
		})
	}
}

// TestPeopleUnreadableGoesOn: with the people's file no database, the start
// says so once, checks and the feed go on, and signing in answers that it is
// not possible.
func TestPeopleUnreadableGoesOn(t *testing.T) {
	keys := harnessKeys
	keys.feedKey = "test-key"
	o := harnessOptions{feed: true, keys: &keys}
	p := newPassHarness(t, newUpstreamFakes(t), o)
	p.owner(t)
	p.close(t)
	breakPeopleFile(t, p.dir)
	rec := capture.Default(t)
	p.compose(t, o)
	if n := rec.CountLevel(slog.LevelError, "nobody can sign in"); n != 1 {
		t.Errorf("ERROR lines = %d, want one: %v", n, rec.Messages())
	}
	w := p.atHomeBrowser().ask(t, http.MethodPost, "/api/auth/login/password", passwordBody(harnessOwner, madeUpPassword, ""))
	if env := envelopeOf(w); w.Code != http.StatusServiceUnavailable || env.Code != wire.CodeAccountsUnavailable {
		t.Errorf("signing in = %d %s, want 503 accounts_unavailable", w.Code, w.Body)
	}
	p.scrape(t).want(t, "with no people's file", seriesCondition, map[string]string{"code": healthstate.CodeAccountsUnavailable}, 1)
	p.rssRead(t, keys.feedKey)
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed {
		t.Errorf("a full check = %+v, want it to run", rep)
	}
}

// TestAnotherKeyFileIsNamed: the accounts are sound and only their key file is
// not the one they were made with, so the line names that file and no restore.
func TestAnotherKeyFileIsNamed(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.owner(t)
	p.close(t)
	other := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	other.owner(t)
	other.close(t)
	if err := os.Rename(other.deps.keyPath, p.deps.keyPath); err != nil {
		t.Fatal(err)
	}
	rec := capture.Default(t)
	p.compose(t, harnessOptions{noSeed: true})
	if n := rec.CountLevel(slog.LevelError, "until this is repaired"); n != 0 {
		t.Errorf("%d ERROR lines name a repair of the accounts, want none: %v", n, rec.Messages())
	}
	const line = "the key file is not the one the accounts were made with"
	if n := rec.CountLevel(slog.LevelError, line); n != 1 || !rec.HasAttr(line, "path", p.deps.keyPath) {
		t.Errorf("%d ERROR lines name the key file at %s, want one: %v", n, p.deps.keyPath, rec.Messages())
	}
}

// TestPeopleDamagedWhileRunning: the check of each night reads the people's file too, and
// tells its damage by a line and by the condition.
func TestPeopleDamagedWhileRunning(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.owner(t)
	p.reopen(t, harnessOptions{noSeed: true}) // which carries its log into the file
	if got := p.c.reach.conditions(t.Context()); len(got) != 0 {
		t.Fatalf("the conditions before the damage = %+v, want none", got)
	}
	f, err := os.OpenFile(peopleFile(p.dir), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(bytes.Repeat([]byte("damage"), int(fi.Size()-8192)/6), 8192); err != nil {
		t.Fatal(err)
	}
	rec := capture.Default(t)
	if faults, err := p.c.db.db.Check(t.Context()); err != nil || len(faults) == 0 {
		t.Fatalf("the check finds %v, %v; want the damage", faults, err)
	}
	if n := rec.CountLevel(slog.LevelError, "sqlitestore.damage.found"); n != 1 {
		t.Errorf("ERROR lines = %d, want one: %v", n, rec.Messages())
	}
	if got := p.c.reach.conditions(t.Context()); len(got) != 1 || got[0].Code != healthstate.CodeAccountsUnavailable || got[0].Since.IsZero() {
		t.Errorf("the conditions = %+v, want accounts_unavailable", got)
	}
	if got := p.c.db.db.Conditions(t.Context()); len(got) != 0 {
		t.Errorf("the store's own conditions = %+v, want none: the accounts say it", got)
	}
}

// TestRestoreKeepsTodaysPeople: a restore on the server brings back the
// findings and keeps who may use the app today; on an empty app the people of
// the backup come back and nothing secret of theirs does.
func TestRestoreKeepsTodaysPeople(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	b := p.atHomeBrowser()
	b.setUp(t, "")
	p.saveOverride(t, 1, movieOverride(1, 11))
	made, err := p.c.db.db.Files().Backups.Run(t.Context(), backup.ByHand, "")
	if err != nil {
		t.Fatal(err)
	}
	p.removeOverride(t, 1)
	key := p.ownerKey(t, reading...)
	p.close(t)
	names := []string{"restore"} // one file of findings and settings, one of people
	for _, b := range made {
		names = append(names, b.Name)
	}
	var said strings.Builder
	if code := runStoreCommand(names, p.dir, &said, t.Output()); code != 0 {
		t.Fatalf("store restore exits %d, want 0", code)
	}
	if _, after, listed := strings.Cut(said.String(), "These settings count now."); !listed || !strings.Contains(after, `  checks   {"quick_interval_minutes":15,"keep_days":90,"trigger_only":false}`) {
		t.Errorf("the restore says %q, want every setting that counts now", said.String())
	}
	p.compose(t, harnessOptions{noSeed: true})
	if _, found := p.storedOverride(t, 1); !found {
		t.Error("the override of the backup did not come back")
	}
	if w := p.call(t, key, http.MethodGet, "/api/library", nil); w.Code != http.StatusOK {
		t.Errorf("a key made after the backup = %d %s, want 200", w.Code, w.Body)
	}
	if w := b.ask(t, http.MethodGet, "/api/library", ""); w.Code != http.StatusOK {
		t.Errorf("today's session = %d %s, want 200", w.Code, w.Body)
	}
}

// keyOfThen is a feed key in the backup that fromBackups brings back.
const keyOfThen = "made-up-feed-key-of-then"

// fromBackups is an app on a new server that took back the files of a night of
// another app, with the person set up there and one override.
//
// Each of restores is one restore, which names the files it takes back.
func fromBackups(t *testing.T, restores ...[]string) *passHarness {
	t.Helper()
	old := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	old.atHomeBrowser().setUp(t, "")
	old.write(t, func(tx *store.Tx) error {
		_, err := old.deps.schema.feedKeys.Create(tx, &feedkeys.New{Name: "Sonarr", Hash: []byte(access.APIKeyHash(keyOfThen).Reveal())}, old.clock.now())
		return err
	})
	old.saveOverride(t, 1, movieOverride(1, 11))
	owner := old.ownerSession(t, time.Now())
	tag := section[backupapi.Settings](t, old, owner, settings.SectionBackups).Tag
	if w := old.putSection(t, owner, settings.SectionBackups, tag, backupapi.Settings{Hour: 4, Nightly: 7, ByHand: 20, ByKey: 3}); w.Code != http.StatusOK {
		t.Fatalf("more backups = %d %s", w.Code, w.Body)
	}
	made, err := old.c.db.db.Files().Backups.Run(t.Context(), backup.ByHand, "")
	if err != nil {
		t.Fatal(err)
	}
	old.close(t)
	dir := t.TempDir()
	if err := os.CopyFS(store.BackupsDir(dir), os.DirFS(store.BackupsDir(old.dir))); err != nil {
		t.Fatal(err)
	}
	for i, files := range restores {
		if i > 0 { // somebody looks at what came back before they take the next
			openPassHarness(t, dir, newUpstreamFakes(t), harnessOptions{noSeed: true}).close(t)
		}
		args := []string{"restore"}
		for _, b := range made {
			if slices.Contains(files, b.File) {
				args = append(args, b.Name)
			}
		}
		if len(args) != len(files)+1 {
			t.Fatalf("the night made %+v, want %v among them", made, files)
		}
		var said strings.Builder
		if code := runStoreCommand(args, dir, &said, &said); code != 0 {
			t.Fatalf("store restore of %v exits %d: %s", files, code, said.String())
		}
		if app := slices.Contains(files, store.FileName); strings.Contains(said.String(), store.FeedKeysOffSays) != app {
			t.Errorf("store restore of %v says %q, want it to say that the feed keys are off: %t", files, said.String(), app)
		} else if app && !strings.Contains(said.String(), `           In this backup: {"hour":4,"nightly":7,"by_hand":20,"by_key":3}. It counts once you save it.`) {
			t.Errorf("store restore of %v says %q, want what the backup has for the backups", files, said.String())
		}
		if told := strings.Contains(said.String(), "These settings count now."); told != (slices.Contains(files, store.FileName) || i == 0) {
			t.Errorf("store restore of %v lists the settings: %t; want it when they came back or begin anew", files, told)
		}
	}
	return openPassHarness(t, dir, newUpstreamFakes(t), harnessOptions{noSeed: true})
}

// TestRestoreOnANewServer: whichever files of a night come back, somebody can
// set the app up, and only with the code. The people come back with nothing
// secret of theirs, so nobody signs in as before.
func TestRestoreOnANewServer(t *testing.T) {
	t.Parallel()
	const app, people = "seadex-scout", "accounts"
	for name, tc := range map[string]struct {
		restores    [][]string
		app, people bool
	}{
		"both":                         {restores: [][]string{{app, people}}, app: true, people: true},
		"the app's alone":              {restores: [][]string{{app}}, app: true},
		"the people's alone":           {restores: [][]string{{people}}, people: true},
		"the people's after the app's": {restores: [][]string{{app}, {people}}, app: true, people: true},
		"the app's after the people's": {restores: [][]string{{people}, {app}}, app: true, people: true},
	} {
		t.Run(name, func(t *testing.T) {
			p := fromBackups(t, tc.restores...)
			if _, found := p.storedOverride(t, 1); found != tc.app {
				t.Errorf("the override is there: %t, want %t", found, tc.app)
			}
			err := p.peopleRows(t).View(t.Context(), func(r account.Tx) error {
				anna, found, err := r.UserByUsername(t.Context(), harnessOwner)
				if err == nil && (found != tc.people || found && (anna.Enabled || anna.Owner || len(anna.Rights) > 0)) {
					t.Errorf("anna = %+v (found %t), want her there: %t, switched off and without rights", anna, found, tc.people)
				}
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			if w := p.atHomeBrowser().ask(t, http.MethodPost, "/api/auth/login/password", passwordBody(harnessOwner, madeUpPassword, "")); w.Code != http.StatusUnauthorized {
				t.Errorf("signing in as before the restore = %d %s, want 401", w.Code, w.Body)
			}
			if p.c.db.db.Lost() {
				t.Error("the store counts as gone, though somebody has brought it back")
			}
			if n := apiHealth(t, p.c.reads).Notices; tc.app && (len(n) != 1 || !n[0].FeedKeysOff) {
				t.Errorf("the notices = %+v, want one of the restore that says that the feed keys are off", n)
			}
			b := p.atHomeBrowser()
			if !asksForTheCode(t, b) {
				t.Fatal("no setup code is asked for")
			}
			code, out, errs := adminRun(t, p.adminSocket(t), "setup-token")
			if code != 0 {
				t.Fatalf("setup-token: exit %d, %s", code, errs)
			}
			b.name = "berta@example.com"
			b.setUp(t, strings.TrimSpace(out))
		})
	}
}

// TestSetUpAgainAfterARestoreOnANewServer: the owner of before sets up with
// their own address, which the restored accounts hold already.
func TestSetUpAgainAfterARestoreOnANewServer(t *testing.T) {
	t.Parallel()
	p := fromBackups(t, []string{"seadex-scout", "accounts"})
	code, out, errs := adminRun(t, p.adminSocket(t), "setup-token")
	if code != 0 {
		t.Fatalf("setup-token: exit %d, %s", code, errs)
	}
	p.atHomeBrowser().setUp(t, strings.TrimSpace(out))
	if !p.ownerUser.Owner || !p.ownerUser.Enabled {
		t.Errorf("after the setup anna = %+v, want her the owner", p.ownerUser)
	}
}

// TestStoreCommandMakesNoFilesUnasked: only a restore or a reset that was done
// makes the file that is missing beside another.
func TestStoreCommandMakesNoFilesUnasked(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][]string{"nothing": nil, "restore's help": {"restore", "--help"}, "help": {"help"}, "check": {"check"}} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			code := runStoreCommand(args, dir, t.Output(), t.Output())
			if found, err := filepath.Glob(filepath.Join(store.LiveDir(dir), "*.db")); err != nil || len(found) != 0 {
				t.Errorf("exit %d and the files %v (%v), want none", code, found, err)
			}
		})
	}
}

// TestAnotherNameAfterARestoreIsTheSameOwner: the app has one owner, so who sets
// it up after a restore is the owner of before, also under another name, and
// nobody else is left beside them.
func TestAnotherNameAfterARestoreIsTheSameOwner(t *testing.T) {
	t.Parallel()
	p := fromBackups(t, []string{"seadex-scout", "accounts"})
	users := func() (all []access.User) {
		t.Helper()
		if err := p.peopleRows(t).View(t.Context(), func(r account.Tx) (err error) {
			all, err = r.ListUsers(t.Context())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return all
	}
	before := users()
	code, out, errs := adminRun(t, p.adminSocket(t), "setup-token")
	if code != 0 {
		t.Fatalf("setup-token: exit %d, %s", code, errs)
	}
	berta := p.atHomeBrowser()
	berta.name = "berta@example.com"
	berta.setUp(t, strings.TrimSpace(out))
	after := users()
	if len(before) != 1 || len(after) != 1 || after[0].ID != before[0].ID || after[0].Username != "berta@example.com" || !after[0].Owner {
		t.Errorf("the accounts are %+v and were %+v, want the one of before under the new name", after, before)
	}
}

// TestTheAppHasOneOwner: no call and no command makes or lists a second person,
// the owner reads the security log of their own, and an API key begins with the
// app's name and has rights of its own, among which is none over people.
func TestTheAppHasOneOwner(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	owner := p.atHomeBrowser()
	owner.setUp(t, "")
	for _, call := range [][2]string{
		{http.MethodGet, "/api/auth/users"},
		{http.MethodPost, "/api/auth/users"},
		{http.MethodPost, "/api/auth/invites"},
		{http.MethodPost, "/api/auth/invite/password"},
		{http.MethodGet, "/api/auth/tokens"},
		{http.MethodGet, "/api/auth/admin/apikeys"},
	} {
		if w := owner.ask(t, call[0], call[1], "{}"); w.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d %s, want 404", call[0], call[1], w.Code, w.Body)
		}
	}
	if w := owner.ask(t, http.MethodGet, "/api/auth/security-log", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "user_created") {
		t.Errorf("the security log = %d %s, want it to say that the owner was made", w.Code, w.Body)
	}
	if w := owner.ask(t, http.MethodGet, "/api/auth/rights", ""); w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"users"`) || !strings.Contains(w.Body.String(), `"triage"`) {
		t.Errorf("the rights of a key = %d %s, want none over people", w.Code, w.Body)
	}
	socket := p.adminSocket(t)
	if code, out, _ := adminRun(t, socket, "create-key", "--label", "script", "--right", "users"); code == 0 || out != "" {
		t.Errorf("create-key with the right users: exit %d, stdout of %d bytes; want it refused", code, len(out))
	}
	code, out, errs := adminRun(t, socket, "create-key", "--label", "script", "--right", "view")
	key := strings.TrimSpace(out)
	if code != 0 || !strings.HasPrefix(key, "seadex_scout_") {
		t.Fatalf("create-key: exit %d, %s; a key of %d bytes, want one that begins with seadex_scout_", code, errs, len(key))
	}
	c := credential{key: access.NewSecret(key)}
	if w := p.call(t, c, http.MethodGet, "/api/library", nil); w.Code != http.StatusOK {
		t.Errorf("the key's read = %d %s, want 200", w.Code, w.Body)
	}
	if w := p.call(t, c, http.MethodPost, "/api/passes", []byte(`{"kind":"tick"}`)); w.Code != http.StatusForbidden {
		t.Errorf("a check by a key that may only see = %d %s, want 403", w.Code, w.Body)
	}
}

// TestAPasswordIsNotTheAppsName: the app's own name, whatever numbers stand
// around it, is what a stranger tries first.
func TestAPasswordIsNotTheAppsName(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	for _, word := range []string{"Seadex-Scout seadex-scout 2026", "SeaDex SeaDex SeaDex!"} {
		w := p.atHomeBrowser().ask(t, http.MethodPost, "/api/auth/setup/password", passwordBody(harnessOwner, word, ""))
		if w.Code == http.StatusOK || w.Code >= http.StatusInternalServerError {
			t.Errorf("the password %s = %d %s, want it refused", word, w.Code, w.Body)
		}
	}
	p.atHomeBrowser().setUp(t, "")
}

// TestTheFiftyFirstSessionEndsTheOldest: a program that signs in again and again
// fills the store with no more than 50.
func TestTheFiftyFirstSessionEndsTheOldest(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	first := p.atHomeBrowser()
	authenticator := first.setUp(t, "")
	var newer credential
	for i := range 49 {
		newer = p.ownerSession(t, time.Now().Add(time.Duration(i+1)*time.Second))
	}
	last := p.atHomeBrowser()
	s := stepOf(t, last.ask(t, http.MethodPost, "/api/auth/login/password", passwordBody(harnessOwner, madeUpPassword, "")))
	stepOf(t, last.ask(t, http.MethodPost, "/api/auth/login/code", `{"ticket":"`+s.Pending.Ticket+`","code":"`+totpCode(t, authenticator, 1)+`"}`))
	if w := last.ask(t, http.MethodGet, "/api/library", ""); w.Code != http.StatusOK {
		t.Errorf("the 51st session = %d %s, want 200", w.Code, w.Body)
	}
	if w := p.call(t, newer, http.MethodGet, "/api/library", nil); w.Code != http.StatusOK {
		t.Errorf("a newer session = %d %s, want 200", w.Code, w.Body)
	}
	if w := first.ask(t, http.MethodGet, "/api/library", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("the oldest session = %d %s, want 401", w.Code, w.Body)
	}
}

// TestAStartWithoutTheAccountsKey: whatever is wrong with the key the accounts
// keep, the start goes on and ends what the last process left open.
func TestAStartWithoutTheAccountsKey(t *testing.T) {
	t.Parallel()
	for name, statement := range map[string]string{
		"its first write fails": "create trigger refused before insert on scout_signin begin select raise(abort, 'made-up'); end",
		"it cannot be read":     "insert into scout_signin (name, sealed_key) values ('key', 'made-up')",
	} {
		t.Run(name, func(t *testing.T) {
			p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
			open := startedRun(passes.KindFull, passes.SourceTimer, p.clock.now())
			p.write(t, func(tx *store.Tx) error { return p.c.schema.runs.Begin(tx, open) })
			db, err := p.c.db.db.People()
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Save(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
				for _, s := range []string{"delete from scout_signin", statement} {
					if _, err := tx.ExecContext(ctx, s); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			p.reopen(t, harnessOptions{noSeed: true})
			if p.c.reach.people != nil {
				t.Error("people can sign in, so nothing here is tested")
			}
			if got := p.runByID(t, open.ID); got.Result != passes.ResultInterrupted {
				t.Errorf("the open run = %q, want interrupted", got.Result)
			}
			if rep := p.run(t.Context(), passes.KindFull); rep.Failed {
				t.Errorf("a full check = %+v, want it to run", rep)
			}
		})
	}
}

// TestFoldersOthersCanOpenRefuseNothing: many a NAS gives every file such
// rights. Everything opens, and the log says it of the key file.
func TestFoldersOthersCanOpenRefuseNothing(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	storetest.Backup(t, p.c.db.db)
	session := p.ownerSession(t, time.Now())
	p.close(t)
	if err := filepath.WalkDir(p.dir, func(path string, _ fs.DirEntry, err error) error {
		return errors.Join(err, os.Chmod(path, 0o777))
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(p.deps.keyPath), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p.deps.keyPath, 0o666); err != nil {
		t.Fatal(err)
	}
	rec := capture.Default(t)
	p.compose(t, harnessOptions{noSeed: true})
	if w := p.call(t, session, http.MethodGet, "/api/library", nil); w.Code != http.StatusOK {
		t.Errorf("the library over open folders = %d %s, want 200", w.Code, w.Body)
	}
	if n := rec.CountLevel(slog.LevelError, ""); n != 0 {
		t.Errorf("%d ERROR lines over open folders: %v", n, rec.Messages())
	}
	for _, line := range []string{"sealed.file.reachable", "sqlitestore.folder.reach_wide"} {
		if rec.CountLevel(slog.LevelWarn, line) == 0 {
			t.Errorf("no warning %s: %v", line, rec.Messages())
		}
	}
	if _, err := p.c.db.db.Files().Backups.List(t.Context()); err != nil {
		t.Errorf("the backups do not list: %v", err)
	}
}
