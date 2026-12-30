package main

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/envx"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/core/slogx/capture"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/signin"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// sealedKey is the one key of the people's file, as it lies there: sealed
// under the key file.
func (p *passHarness) sealedKey(t *testing.T) string {
	t.Helper()
	db, err := p.c.db.db.People()
	if err != nil {
		t.Fatal(err)
	}
	key, err := signin.SealedKey(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func mode(t *testing.T, path string) fs.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// TestFirstStartCreatesTheKeyFile: a first start with nothing at the key path
// creates the key file at 0600 in a 0700 directory, logs its path with the
// copy step, and seals the key of the people's file under it, which a restart
// keeps.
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
	if n := rec.CountLevel(slog.LevelInfo, "key file created; copy it to a separate place"); n != 1 {
		t.Errorf("creation lines = %d, want 1: %v", n, rec.Messages())
	}
	if v, _ := rec.AttrValue("key file created", "path"); v != path {
		t.Errorf("the creation line's path = %q, want %q", v, path)
	}
	if p.c.reach.people == nil {
		t.Fatal("nobody can sign in over the new key file")
	}
	first := p.sealedKey(t)
	if first == "" {
		t.Error("the people's file holds no sealed key")
	}
	p.reopen(t, harnessOptions{})
	if again := p.sealedKey(t); again != first {
		t.Error("a restart with the same key file changed the key of the people's file")
	}
	if n := rec.Count("key file created"); n != 1 {
		t.Errorf("creation lines after a restart = %d, want 1: the restart made a new key", n)
	}
}

// TestMissingKeyFileIsAnOutage: a start over a people's file with its key
// sealed and whose key file is gone makes no new key file, logs one ERROR
// naming the path, answers sign-in 503 and still serves Torznab; every
// stored secret reads unreadable, so the next check walks no arr.
func TestMissingKeyFileIsAnOutage(t *testing.T) {
	keys := harnessKeys
	keys.feedKey = "test-key"
	o := harnessOptions{feed: true, keys: &keys}
	p := newPassHarness(t, newUpstreamFakes(t), o)
	p.close(t)
	if err := os.Remove(p.deps.keyPath); err != nil {
		t.Fatal(err)
	}
	rec := capture.Default(t)
	p.compose(t, o)
	if _, err := os.Stat(p.deps.keyPath); !os.IsNotExist(err) {
		t.Errorf("after the start the key path reads %v, want nothing there", err)
	}
	if n := rec.CountLevel(slog.LevelError, "key file"); n != 1 {
		t.Errorf("ERROR lines naming the key file = %d, want 1: %v", n, rec.Messages())
	}
	if v, _ := rec.AttrValue("key file missing", "path"); v != p.deps.keyPath {
		t.Errorf("the ERROR line's path = %q, want %q", v, p.deps.keyPath)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://192.0.2.10:9119/api/auth/login/password",
		strings.NewReader(passwordBody(harnessOwner, madeUpPassword, "")))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	w := p.serveDaemon(t, r)
	if env := envelopeOf(w); w.Code != http.StatusServiceUnavailable || env.Code != wire.CodeAccountsUnavailable {
		t.Errorf("sign-in = %d %s, want 503 accounts_unavailable", w.Code, w.Body)
	}
	p.rssRead(t, keys.feedKey)
	if s := p.c.secrets.held().Secrets[settings.SecretSonarrAPIKey]; s.State != libsettings.Again || !s.Value.IsZero() {
		t.Errorf("the Sonarr key with no key file = %v, want unreadable", s.State)
	}
	calls := p.up.fakeCalls(fakeSonarr)
	p.run(t.Context(), passes.KindFull)
	if got := p.up.fakeCalls(fakeSonarr); got != calls {
		t.Errorf("Sonarr got %d calls from a check with its key unreadable, want none", got-calls)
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
		"the people's key alone": {keys: &testSecrets{}},
		"a stored key alone":     {keys: &harnessKeys, lose: "accounts.db"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{keys: tc.keys})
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

// TestHeldKeyFileIsAnOutage: a start whose key file another process holds
// waits keyWait for the lease, then runs without a key: one ERROR naming the
// path, sign-in unavailable, and the start goes on.
func TestHeldKeyFileIsAnOutage(t *testing.T) {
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
	if n := rec.CountLevel(slog.LevelError, "key file"); n != 1 {
		t.Errorf("ERROR lines naming the key file = %d, want 1: %v", n, rec.Messages())
	}
	if !rec.HasAttr("key file", "path", p.deps.keyPath) {
		t.Errorf("no key file line names %s: %v", p.deps.keyPath, rec.Messages())
	}
	if p.c.reach.people != nil {
		t.Error("people can sign in with no key")
	}
}

// TestStoreResetKeepsTheOwner: the first start after a store reset still
// knows the accounts, with the keys they were made under.
func TestStoreResetKeepsTheOwner(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	before := p.sealedKey(t)
	p.close(t)
	if code := runStoreCommand([]string{"reset", "seadex-scout"}, p.deps.dir, io.Discard, t.Output()); code != 0 {
		t.Fatalf("store reset exit = %d, want 0", code)
	}
	p.compose(t, harnessOptions{})
	if after := p.sealedKey(t); after != before {
		t.Error("the first start after a reset made a new key for the people's file")
	}
	if w := p.call(t, owner, http.MethodGet, "/api/library", nil); w.Code != http.StatusOK {
		t.Errorf("the owner's session after a reset = %d %s, want 200", w.Code, w.Body)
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
// line that names its variable.
func TestARelativePathEndsTheStart(t *testing.T) {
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

// keysMount matches a path rooted at /keys, a key mount apart from /data;
// /data/keys and /api/feed/keys do not match.
var keysMount = regexp.MustCompile(`(^|[^\w/.-])/keys\b`)

// TestNoKeysMount: the README, compose file, image and docs name no /keys
// mount and no step that creates a key folder beside ./data.
func TestNoKeysMount(t *testing.T) {
	t.Chdir(repoRoot)
	files := []string{"README.md", "compose.yaml", "Dockerfile", "tests/image-smoke.conf"}
	docs, err := filepath.Glob("docs/*")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range append(files, docs...) {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if keysMount.MatchString(line) || strings.Contains(line, "mkdir -m 700 keys") {
				t.Errorf("%s:%d names a /keys mount: %s", f, i+1, line)
			}
		}
	}
}
