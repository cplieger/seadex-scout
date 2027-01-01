package main

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/core/envx"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/health/v2"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/status"
)

func mode(t *testing.T, path string) fs.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// TestFirstStartCreatesTheKeyFile: a first start with nothing at the key path
// creates the key file at 0600 in a 0700 directory and logs its path with the
// copy step, and a restart keeps it.
func TestFirstStartCreatesTheKeyFile(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{emptyFolder: true})
	path := p.deps.keyPath
	if got := mode(t, path); got != 0o600 {
		t.Errorf("key file mode = %v, want 0600", got)
	}
	if got := mode(t, filepath.Dir(path)); got != 0o700 {
		t.Errorf("key directory mode = %v, want 0700", got)
	}
	if n := rec.CountLevel(slog.LevelInfo, "store.key.created"); n != 1 {
		t.Errorf("creation lines = %d, want 1: %v", n, rec.Messages())
	}
	if v, _ := rec.AttrValue("store.key.created", "path"); v != path {
		t.Errorf("the creation line's path = %q, want %q", v, path)
	}
	if p.c.reach.people == nil {
		t.Fatal("nobody can sign in over the new key file")
	}
	p.reopen(t, harnessOptions{})
	if n := rec.Count("store.key.created"); n != 1 || p.c.reach.key.lost != "" {
		t.Errorf("creation lines after a restart = %d and the key file is %q, want one and the right one", n, p.c.reach.key.lost)
	}
}

// TestAStartWithoutItsKeyFile: the key file is gone or holds no key, or that of another
// installation lies in its place before the app has started a second time. The app goes on and says which file it
// needs. Who is signed in and who has an API key goes on. A code of an authenticator app lets
// nobody in and is the server's fault, no new secret is stored and no key is made. With the
// right file back all is as before.
func TestAStartWithoutItsKeyFile(t *testing.T) {
	other := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	other.close(t)
	foreign, err := os.ReadFile(other.deps.keyPath)
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		put          []byte
		code, reason string
		line         capture.Message
	}{
		"gone":                    {code: "key_file_missing", line: "store.key.missing"},
		"of another installation": {put: foreign, code: "key_file_foreign", line: "store.key.foreign"},
		"damaged":                 {put: []byte("made-up rubbish"), code: "key_file_unusable", line: "store.key.unread", reason: "damaged"},
	} {
		t.Run(name, func(t *testing.T) {
			keys := harnessKeys
			keys.feedKey = "test-key"
			o := harnessOptions{feed: true, keys: &keys}
			p := newPassHarness(t, newUpstreamFakes(t), o)
			owner := p.atHomeBrowser()
			authenticator := owner.setUp(t, "")
			recovery := owner.recovery
			session, key := p.ownerSession(t, time.Now()), p.ownerKey(t, allOfThe...)
			right, err := os.ReadFile(p.deps.keyPath)
			if err != nil {
				t.Fatal(err)
			}
			p.close(t)
			if tc.put == nil {
				err = os.Remove(p.deps.keyPath)
			} else {
				err = os.WriteFile(p.deps.keyPath, tc.put, 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			o.noSeed = true
			rec := capture.Default(t)
			p.compose(t, o)

			if n := rec.CountLevel(slog.LevelError, string(tc.line)); n != 1 || !rec.HasAttr(tc.line, "path", p.deps.keyPath) {
				t.Errorf("%d ERROR lines say %q with the path, want one: %v", n, tc.line, rec.Messages())
			}
			if rec.Contains("arr.key.missing") || !rec.HasAttr("arr.key.unopened", "secret", "sonarr.api_key") {
				t.Errorf("the lines = %v, want the one about Sonarr to say that its key does not open", rec.Messages())
			}
			if got := p.c.reach.conditions(t.Context()); len(got) != 1 || got[0].Code != tc.code {
				t.Errorf("the conditions = %+v, want %s alone", got, tc.code)
			} else if at, _ := got[0].Facts.Text("path"); at != p.deps.keyPath {
				t.Errorf("the condition names %q, want the path", at)
			} else if why, _ := got[0].Facts.Text("reason"); why != tc.reason {
				t.Errorf("the condition says why %q, want %q", why, tc.reason)
			} else if err := status.Codes().Check(got[0]); err != nil {
				t.Error(err)
			}
			if got := p.unhealthy(); !slices.ContainsFunc(got, func(r string) bool { return strings.HasPrefix(r, "key_file_") }) {
				t.Errorf("/healthz says %q, want the key file", got)
			}
			if !p.c.reach.lockedOut() {
				t.Error("something may go by its age while the owner cannot sign in")
			}
			for who, c := range map[string]credential{"the session of before": session, "the API key": key} {
				if w := p.call(t, c, http.MethodGet, "/api/activity?limit=1", nil); w.Code != http.StatusOK {
					t.Errorf("a list with %s = %d %s, want 200", who, w.Code, w.Body)
				}
			}
			b := p.atHomeBrowser()
			s := stepOf(t, b.ask(t, http.MethodPost, "/api/auth/login/password", passwordBody(harnessOwner, madeUpPassword, "")))
			if s.SignedIn != nil || s.Pending == nil || s.Pending.Next != "second_factor" {
				t.Fatalf("after the password = %+v, want the second factor asked for", s)
			}
			code := `{"ticket":"` + s.Pending.Ticket + `","code":"` + totpCode(t, authenticator, 1) + `"}`
			if w := b.ask(t, http.MethodPost, "/api/auth/login/code", code); w.Code != http.StatusServiceUnavailable || envelopeOf(w).Code != "auth_second_factor_unavailable" {
				t.Errorf("the code = %d %s, want 503 auth_second_factor_unavailable", w.Code, w.Body)
			}
			if w := b.ask(t, http.MethodPost, "/api/auth/login/recovery-code", `{"ticket":"`+s.Pending.Ticket+`","code":"`+recovery+`"}`); w.Code < 400 {
				t.Errorf("the recovery code = %d %s, want it refused until the key file is back", w.Code, w.Body)
			}
			p.rssRead(t, keys.feedKey)
			if s := p.c.secrets.held().Secrets[settings.SecretSonarrAPIKey]; s.State != libsettings.Again || !s.Value.IsZero() {
				t.Errorf("the Sonarr key = %v, want it to be typed again", s.State)
			}
			calls := p.up.fakeCalls(fakeSonarr)
			p.run(t.Context(), passes.KindFull)
			if got := p.up.fakeCalls(fakeSonarr); got != calls {
				t.Errorf("Sonarr got %d calls from a check with its key unreadable, want none", got-calls)
			}
			is := section[settings.ArrConnection](t, p, session, settings.SectionSonarr)
			if w := p.putSection(t, session, settings.SectionSonarr, is.Tag, is.Value, "api_key", "made-up-new-key"); w.Code/100 == 2 {
				t.Errorf("a new secret without the key file = %d, want it refused", w.Code)
			}
			if now, err := os.ReadFile(p.deps.keyPath); tc.put == nil && !os.IsNotExist(err) || tc.put != nil && !bytes.Equal(now, tc.put) {
				t.Errorf("the start has written a key file (%v)", err)
			}

			p.close(t)
			if err := os.WriteFile(p.deps.keyPath, right, 0o600); err != nil {
				t.Fatal(err)
			}
			p.compose(t, o)
			if got := p.c.reach.conditions(t.Context()); len(got) != 0 {
				t.Errorf("with the right file back the conditions = %+v, want none", got)
			}
			if got := p.c.secrets.held().Secrets[settings.SecretSonarrAPIKey].Value.Reveal(); got != keys.sonarrKey {
				t.Error("with the right file back the Sonarr key is not the one of before")
			}
			s = stepOf(t, b.ask(t, http.MethodPost, "/api/auth/login/password", passwordBody(harnessOwner, madeUpPassword, "")))
			if s = stepOf(t, b.ask(t, http.MethodPost, "/api/auth/login/code", `{"ticket":"`+s.Pending.Ticket+`","code":"`+totpCode(t, authenticator, 1)+`"}`)); s.SignedIn == nil {
				t.Errorf("with the right file back the code = %+v, want to be signed in", s)
			}
		})
	}
}

// TestEachUselessKeyFileHasItsStep: each reason that a key file is of no use asks for another
// step, so each has words of its own.
func TestEachUselessKeyFileHasItsStep(t *testing.T) {
	t.Parallel()
	said := map[string]string{}
	for _, f := range health.KeyFileUnusable().Facts {
		for _, reason := range f.Values {
			if was, is := said[useless(reason)]; is {
				t.Errorf("%s and %s have the same words", was, reason)
			}
			said[useless(reason)] = reason
		}
	}
	if len(said) != 4 {
		t.Errorf("%d reasons have words, want 4: look whether the library has another one", len(said))
	}
}

// TestAPasswordLetsNobodyInWhoHasAPasskey: without its key file the app asks for a second
// factor as ever, also of somebody whose only one is a passkey that does not work here.
func TestAPasswordLetsNobodyInWhoHasAPasskey(t *testing.T) {
	t.Parallel()
	for name, away := range map[string]bool{"with the key file": false, "without it": true} {
		t.Run(name, func(t *testing.T) {
			p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
			p.atHomeBrowser().setUp(t, "")
			p.savePeople(t, func(tx account.Tx) error {
				return errors.Join(tx.DeleteTOTP(t.Context(), p.ownerUser.ID), tx.CreatePasskey(t.Context(), &access.PasskeyCredential{
					UserID: p.ownerUser.ID, CredentialID: []byte("made-up"), PublicKey: []byte("made-up"), RPID: "scout.example.org", Name: "a phone", CreatedAt: time.Now(),
				}))
			})
			p.close(t)
			if away {
				if err := os.Remove(p.deps.keyPath); err != nil {
					t.Fatal(err)
				}
			}
			p.compose(t, harnessOptions{noSeed: true})
			w := p.atHomeBrowser().ask(t, http.MethodPost, "/api/auth/login/password", passwordBody(harnessOwner, madeUpPassword, ""))
			if strings.Contains(w.Body.String(), `"signed_in":{`) || len(w.Result().Cookies()) > 0 && w.Code == http.StatusOK && !strings.Contains(w.Body.String(), `"pending":{`) {
				t.Errorf("the password alone = %d %s, want nobody signed in", w.Code, w.Body)
			}
		})
	}
}

// TestNewKey: the key file is lost for good. The command makes another one for the next start,
// says how much no longer opens, and never replaces a file. The owner comes back by their
// recovery code, or by a temporary password that takes their second factor along and leaves the
// API keys.
func TestNewKey(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	owner := p.atHomeBrowser()
	owner.setUp(t, "")
	key := p.ownerKey(t, reading...)
	right, err := os.ReadFile(p.deps.keyPath)
	if err != nil {
		t.Fatal(err)
	}
	newKey := func(want int, says string) {
		t.Helper()
		if code, _, errs := adminRun(t, p.adminSocket(t), "new-key"); code != want || !strings.Contains(errs, says) {
			t.Errorf("new-key: exit %d, %q; want %d and %q", code, errs, want, says)
		}
	}
	newKey(1, "it needs no new one")
	if now, err := os.ReadFile(p.deps.keyPath); err != nil || !bytes.Equal(now, right) {
		t.Fatalf("the key file is another one now (%v)", err)
	}
	p.close(t)
	if err := os.Remove(p.deps.keyPath); err != nil {
		t.Fatal(err)
	}
	p.compose(t, harnessOptions{noSeed: true})
	newKey(0, "Stored values that no longer open: 4.") // the authenticator app and the keys of Sonarr, Radarr and Prowlarr
	newKey(1, "it needs no new one")
	if p.c.reach.key.lost == "" {
		t.Error("the app goes by the new key before its next start")
	}
	p.reopen(t, harnessOptions{noSeed: true})
	if got := p.c.reach.conditions(t.Context()); len(got) != 0 {
		t.Errorf("after the start with the new key the conditions = %+v, want none", got)
	}
	b := p.atHomeBrowser()
	s := stepOf(t, b.ask(t, http.MethodPost, "/api/auth/login/password", passwordBody(harnessOwner, madeUpPassword, "")))
	s = stepOf(t, b.ask(t, http.MethodPost, "/api/auth/login/recovery-code", `{"ticket":"`+s.Pending.Ticket+`","code":"`+owner.recovery+`"}`))
	if s.Pending == nil || s.Pending.Next != "enrol" {
		t.Fatalf("after the recovery code = %+v, want a new authenticator app", s)
	}

	// The old file turns up after all and is put back: it opens nothing that was saved since,
	// so the app says which one it needs, and goes on with the old one when somebody says so.
	p.close(t)
	now, err := os.ReadFile(p.deps.keyPath)
	if err = errors.Join(err, os.WriteFile(p.deps.keyPath, right, 0o600)); err != nil {
		t.Fatal(err)
	}
	p.compose(t, harnessOptions{noSeed: true})
	got := p.c.reach.conditions(t.Context())
	if len(got) != 1 || got[0].Code != "key_file_older" || !p.c.reach.lockedOut() {
		t.Fatalf("with the key file from before the conditions = %+v, want key_file_older alone", got)
	}
	if since, _ := got[0].Facts.Instant("later_key_at"); time.Since(since) > time.Hour {
		t.Errorf("the later key is of %v, want today", since)
	}
	if is, err := os.ReadFile(p.deps.keyPath); err != nil || !bytes.Equal(is, right) {
		t.Errorf("the start has changed the key file (%v)", err)
	}
	putKey := func(b []byte) {
		t.Helper()
		if err := os.WriteFile(p.deps.keyPath, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	otherPath := filepath.Join(t.TempDir(), "other", "other.key")
	other, err := sealed.OpenKeyFile(t.Context(), otherPath)
	if err == nil {
		err = errors.Join(other.Create(t.Context()), other.Close())
	}
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := os.ReadFile(otherPath)
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		file []byte
		says string
	}{
		"of another installation": {foreign, "belongs to another installation. Put the right one back in its place and start seadex-scout again. If that one is lost for good, move this file away first"},
		"that is the right one":   {now, "it needs no new one. Start seadex-scout again"},
		"without a key in it":     {nil, "there is no key in the key file"},
	} {
		putKey(tc.file)
		if newKey(1, tc.says); t.Failed() {
			t.Fatalf("with a key file %s in its place", name)
		}
		if is, err := os.ReadFile(p.deps.keyPath); err != nil || !bytes.Equal(is, tc.file) {
			t.Fatalf("the command has changed a key file %s (%v)", name, err)
		}
	}
	putKey(right)
	newKey(0, "Stored values that no longer open: ")
	p.reopen(t, harnessOptions{noSeed: true})
	if got := p.c.reach.conditions(t.Context()); len(got) != 0 {
		t.Errorf("after the yes to the old key the conditions = %+v, want none", got)
	}
	p.close(t)
	putKey(now)
	p.compose(t, harnessOptions{noSeed: true})
	if got := p.c.reach.conditions(t.Context()); len(got) != 1 || got[0].Code != "key_file_older" {
		t.Errorf("with the one in between the conditions = %+v, want key_file_older: the old one is the last again", got)
	}
	newKey(0, "Stored values that no longer open: ")
	p.reopen(t, harnessOptions{noSeed: true})

	code, out, errs := adminRun(t, p.adminSocket(t), "temporary-password", harnessOwner, "--reset-second-factor", "--keep-keys")
	if code != 0 {
		t.Fatalf("temporary-password: exit %d, %s", code, errs)
	}
	if w := p.call(t, key, http.MethodGet, "/api/activity?limit=1", nil); w.Code != http.StatusOK {
		t.Errorf("an API key after a temporary password with --keep-keys = %d %s, want 200", w.Code, w.Body)
	}
	s = stepOf(t, b.ask(t, http.MethodPost, "/api/auth/login/password", passwordBody(harnessOwner, strings.TrimSpace(out), "")))
	if s.Pending == nil {
		t.Fatalf("the temporary password = %+v, want the next step", s)
	}
	s = stepOf(t, b.ask(t, http.MethodPost, "/api/auth/login/set-password", `{"ticket":"`+s.Pending.Ticket+`","password":"another made-up passphrase 2"}`))
	if s.Pending == nil || s.Pending.Next != "enrol" {
		t.Fatalf("after the new password = %+v, want a new authenticator app", s)
	}
	authenticator, w := b.addFactor(t, s.Pending.Ticket)
	if w.Code != http.StatusOK {
		t.Fatalf("the new authenticator app = %d %s", w.Code, w.Body)
	}
	s = stepOf(t, b.ask(t, http.MethodPost, "/api/auth/login/password", passwordBody(harnessOwner, "another made-up passphrase 2", "")))
	s = stepOf(t, b.ask(t, http.MethodPost, "/api/auth/login/code", `{"ticket":"`+s.Pending.Ticket+`","code":"`+totpCode(t, authenticator, 0)+`"}`))
	if s.SignedIn == nil {
		t.Errorf("the owner with the new authenticator app = %+v, want to be signed in", s)
	}
}

// TestMissingKeyFileBesideEitherSealedValue: what one of the two files alone
// holds sealed keeps a start from making a new key file, which would open
// neither.
func TestMissingKeyFileBesideEitherSealedValue(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		keys *testSecrets
		lose string
	}{
		"an authenticator app alone": {keys: &testSecrets{}},
		"a stored key alone":         {keys: &harnessKeys, lose: "accounts.db"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{keys: tc.keys})
			p.atHomeBrowser().setUp(t, "")
			p.close(t)
			if err := os.Remove(p.deps.keyPath); err != nil {
				t.Fatal(err)
			}
			if tc.lose != "" {
				losePeopleFile(t, p.dir)
			}
			p.compose(t, harnessOptions{noSeed: true})
			if _, err := os.Stat(p.deps.keyPath); !os.IsNotExist(err) {
				t.Errorf("after the start the key path reads %v, want nothing there", err)
			}
		})
	}
}

// TestAHeldKeyFileIsOfNoUse: a start whose key file another process holds
// waits keyWait for the lease, then runs without a key, as beside a damaged
// one: one ERROR naming the path, and the condition with the reason other.
func TestAHeldKeyFileIsOfNoUse(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.close(t)
	holder, err := sealed.OpenKeyFile(t.Context(), p.deps.keyPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeKeyFile(holder) })
	rec := capture.Default(t)
	start := time.Now()
	p.compose(t, harnessOptions{keyWait: 100 * time.Millisecond})
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("the start took %v beside a held key file, want about keyWait", d)
	}
	if n := rec.CountLevel(slog.LevelError, "store.key."); n != 1 {
		t.Errorf("ERROR lines naming the key file = %d, want 1: %v", n, rec.Messages())
	}
	if !rec.HasAttr("store.key.unread", "path", p.deps.keyPath) {
		t.Errorf("no key file line names %s: %v", p.deps.keyPath, rec.Messages())
	}
	if got := p.c.reach.conditions(t.Context()); len(got) != 1 || got[0].Code != "key_file_unusable" {
		t.Errorf("the conditions = %+v, want key_file_unusable alone", got)
	} else if why, _ := got[0].Facts.Text("reason"); why != "other" {
		t.Errorf("the condition says why %q, want other", why)
	}
	if !p.c.reach.lockedOut() {
		t.Error("something may go by its age while the owner cannot sign in")
	}
}

// TestStoreResetKeepsTheOwner: the first start after a store reset still
// knows the accounts, and the codes of their authenticator apps.
func TestStoreResetKeepsTheOwner(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	b := p.atHomeBrowser()
	authenticator := b.setUp(t, "")
	p.close(t)
	if code := runStoreCommand([]string{"reset", "seadex-scout"}, p.deps.dir, io.Discard, t.Output()); code != 0 {
		t.Fatalf("store reset exit = %d, want 0", code)
	}
	p.compose(t, harnessOptions{})
	if w := b.ask(t, http.MethodGet, "/api/library", ""); w.Code != http.StatusOK {
		t.Errorf("the owner's session after a reset = %d %s, want 200", w.Code, w.Body)
	}
	s := stepOf(t, b.ask(t, http.MethodPost, "/api/auth/login/password", passwordBody(harnessOwner, madeUpPassword, "")))
	if s = stepOf(t, b.ask(t, http.MethodPost, "/api/auth/login/code", `{"ticket":"`+s.Pending.Ticket+`","code":"`+totpCode(t, authenticator, 1)+`"}`)); s.SignedIn == nil {
		t.Errorf("the code after a reset = %+v, want to be signed in", s)
	}
}

// TestDataDir: DATA_DIR is edge-trimmed and defaults to /data, and the key file and both
// sockets lie in it.
func TestDataDir(t *testing.T) {
	t.Setenv(envKeyPath.String(), "")
	t.Setenv(envAdminSocket.String(), "")
	for _, c := range []struct{ name, env, want string }{
		{name: "unset", want: "/data"},
		{name: "trimmed", env: "  /srv/scout\n", want: "/srv/scout"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv(envDataDir.String(), c.env)
			dir, err := readDataDir()
			key, kerr := readKeyPath(dir)
			if err := errors.Join(err, kerr); err != nil {
				t.Fatal(err)
			}
			got := []string{dir, key, adminSocketPath(dir), pollSocketPath(dir)}
			want := []string{c.want, c.want + "/keys/seadex-scout.key", c.want + "/admin/admin.sock", c.want + "/admin/poll.sock"}
			if !slices.Equal(got, want) {
				t.Errorf("the data folder, the key file and the sockets are %q, want %q", got, want)
			}
		})
	}
}

// TestARelativePathEndsTheStart: a path that is not absolute ends the start with one
// line that names its variable, after the one with the version.
func TestARelativePathEndsTheStart(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []envx.Key{envDataDir, envKeyPath} {
		t.Run(k.String(), func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), self)
			cmd.Env = append(os.Environ(), mainHelperArgsEnv+"=", envDataDir.String()+"="+t.TempDir(), k.String()+"=data", childGORACE())
			out, err := cmd.CombinedOutput()
			if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 {
				t.Fatalf("the start with %s=data: %v, want exit 1; output:\n%s", k, err, out)
			}
			if want := `"fix":"` + k.String() + ` must be an absolute path"`; !strings.Contains(string(out), want) {
				t.Errorf("the log does not say %s:\n%s", want, out)
			}
			if first, _, _ := strings.Cut(string(out), "\n"); !strings.Contains(first, `"msg":"lifecycle.app.started"`) || !strings.Contains(first, `"version":"`) {
				t.Errorf("the first line of a start that fails has no version: %s", first)
			}
		})
	}
}

// TestKeyPath: KEY_PATH is edge-trimmed, and a key file on another disk than the data
// folder is no warning.
func TestKeyPath(t *testing.T) {
	for _, c := range []struct{ name, env, want string }{
		{name: "unset", want: "/data/keys/seadex-scout.key"},
		{name: "trimmed", env: "  /secrets/app.key\n", want: "/secrets/app.key"},
		{name: "in the data folder", env: "/data/other/app.key", want: "/data/other/app.key"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := capture.Default(t)
			t.Setenv(envKeyPath.String(), c.env)
			got, err := readKeyPath(defaultDataDir)
			if err != nil || got != c.want {
				t.Errorf("readKeyPath = %q, %v; want %q", got, err, c.want)
			}
			if n := rec.CountLevel(slog.LevelWarn, ""); n != 0 {
				t.Errorf("WARN lines = %d, want none: %v", n, rec.Messages())
			}
		})
	}
}
