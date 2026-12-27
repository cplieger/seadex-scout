package main

import (
	"bytes"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/sealed"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// keyPair is the accounts key pair the composed daemon's store holds, opened
// under its key file.
func (p *passHarness) keyPair(t *testing.T) accounts.Secrets {
	t.Helper()
	var sec accounts.Secrets
	var found bool
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		sec, found, err = p.c.schema.accounts.Secrets(r, p.c.keyFile.Sealer())
		return err
	})
	if err != nil || !found {
		t.Fatalf("the accounts key pair reads found %t, %v", found, err)
	}
	return sec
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
// copy step, and seals the accounts key pair under it: the store file holds
// the sealed failure key and the generation, and no byte of either key.
func TestFirstStartCreatesTheKeyFile(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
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
	if p.c.auth == nil {
		t.Fatal("the account service did not compose over the new key file")
	}
	first := p.keyPair(t)
	p.reopen(t, harnessOptions{})
	if again := p.keyPair(t); !bytes.Equal(again.FailureKey, first.FailureKey) || !bytes.Equal(again.DeviceKey, first.DeviceKey) {
		t.Error("a restart with the same key file changed the accounts key pair")
	}
	if n := rec.Count("key file created"); n != 1 {
		t.Errorf("creation lines after a restart = %d, want 1: the restart made a new key", n)
	}
	p.close(t)
	data, err := os.ReadFile(p.deps.path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"device_generation":"`)) || !bytes.Contains(data, []byte(`"failure_key":"`)) {
		t.Error("the store file holds no sealed failure key and generation")
	}
	if bytes.Contains(data, first.DeviceKey) || bytes.Contains(data, first.FailureKey) {
		t.Error("the store file holds a byte-for-byte copy of the device key or the failure key")
	}
}

// TestMissingKeyFileIsAnOutage: a start whose store holds the accounts key
// pair and whose key file is gone makes no new key file, logs one ERROR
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
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://192.0.2.10:9118/api/v1/auth/login/password",
		strings.NewReader(`{"username":"owner","password":"correct horse battery staple"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	w := p.serveDaemon(r)
	if env := envelopeOf(w); w.Code != http.StatusServiceUnavailable || env.Code != wire.CodeAuthUnavailable {
		t.Errorf("sign-in = %d %s, want 503 auth_unavailable", w.Code, w.Body)
	}
	p.rssRead(t, keys.feedKey)
	if s := p.c.secrets.held().Secrets[settings.SecretSonarrAPIKey]; s.State != settings.SecretUnreadable || !s.Value.IsZero() {
		t.Errorf("the Sonarr key with no key file = %v, want unreadable", s.State)
	}
	calls := p.up.fakeCalls(fakeSonarr)
	p.run(t.Context(), passes.KindFull)
	if got := p.up.fakeCalls(fakeSonarr); got != calls {
		t.Errorf("Sonarr got %d calls from a check with its key unreadable, want none", got-calls)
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
	if p.c.auth != nil {
		t.Error("the account service composed with no key")
	}
}

// TestUnsafeKeyDirectory: a key directory open to other users is a key
// outage, never a reason to write a key there: one ERROR naming the path,
// no key file, and sign-in unavailable.
func TestUnsafeKeyDirectory(t *testing.T) {
	rec := capture.Default(t)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "keys"), 0o755); err != nil { // the unsafe directory under test
		t.Fatal(err)
	}
	p := openPassHarness(t, dir, newUpstreamFakes(t), harnessOptions{})
	if _, err := os.Stat(p.deps.keyPath); !os.IsNotExist(err) {
		t.Errorf("the key path reads %v, want nothing there", err)
	}
	if n := rec.CountLevel(slog.LevelError, "key file"); n != 1 {
		t.Errorf("ERROR lines naming the key file = %d, want 1: %v", n, rec.Messages())
	}
	if !rec.HasAttr("key file", "path", p.deps.keyPath) {
		t.Errorf("no key file line names %s: %v", p.deps.keyPath, rec.Messages())
	}
	if p.c.auth != nil {
		t.Error("the account service composed with no key")
	}
}

// TestStoreResetDrawsNewKeys: the first start after a store reset, with the
// key file kept, draws a new failure key and device generation.
func TestStoreResetDrawsNewKeys(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	before := p.keyPair(t)
	p.close(t)
	if code := runStoreCommand([]string{"reset"}, p.deps.path); code != 0 {
		t.Fatalf("store reset exit = %d, want 0", code)
	}
	p.compose(t, harnessOptions{})
	after := p.keyPair(t)
	if bytes.Equal(after.DeviceKey, before.DeviceKey) || bytes.Equal(after.FailureKey, before.FailureKey) {
		t.Error("the first start after a reset kept the device key or the failure key")
	}
}

// TestKeyPath: SEADEX_SCOUT_KEY_PATH is edge-trimmed, defaults to a keys
// folder beside the store file, logs no warning about where the key sits,
// and a relative path ends the start with an error naming the variable.
func TestKeyPath(t *testing.T) {
	if got, want := filepath.Dir(filepath.Dir(defaultKeyPath)), filepath.Dir(defaultStorePath); got != want {
		t.Errorf("the default key file's folder is in %s, want %s beside the store file", got, want)
	}
	for _, c := range []struct{ name, env, want string }{
		{name: "unset", want: "/config/keys/seadex-scout.key"},
		{name: "trimmed", env: "  /secrets/app.key\n", want: "/secrets/app.key"},
		{name: "on /config", env: "/config/other/app.key", want: "/config/other/app.key"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := capture.Default(t)
			t.Setenv(string(envKeyPath), c.env)
			got, err := readKeyPath()
			if err != nil || got != c.want {
				t.Errorf("readKeyPath = %q, %v; want %q", got, err, c.want)
			}
			if n := rec.CountLevel(slog.LevelWarn, ""); n != 0 {
				t.Errorf("WARN lines = %d, want none: %v", n, rec.Messages())
			}
		})
	}
	t.Run("relative", func(t *testing.T) {
		t.Setenv(string(envKeyPath), "keys/seadex-scout.key")
		marks := healthmark.New()
		t.Cleanup(marks.Close)
		if _, err := daemonDeps(marks, daemonClock()); err == nil || !strings.Contains(err.Error(), string(envKeyPath)) {
			t.Errorf("daemonDeps = %v, want an error naming %s", err, envKeyPath)
		}
	})
}

// keysMount matches a path rooted at /keys, a key mount apart from /config;
// /config/keys and /api/v1/feed/keys do not match.
var keysMount = regexp.MustCompile(`(^|[^\w/.-])/keys\b`)

// TestNoKeysMount: the README, compose file, image and docs name no /keys
// mount and no step that creates a key folder beside ./config.
func TestNoKeysMount(t *testing.T) {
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
