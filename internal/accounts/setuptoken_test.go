package accounts_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/settings"
)

var tokenFile = regexp.MustCompile(`^[0-9a-f]{64}\n$`)

// readToken reads the setup-token file, failing on any other shape.
func readToken(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the setup token file: %v", err)
	}
	if !tokenFile.Match(b) {
		t.Fatalf("the setup token file holds %d bytes, want 64 lowercase hex characters and a newline", len(b))
	}
	return strings.TrimSuffix(string(b), "\n")
}

// waitFile waits until the file's presence is gone, or its content differs
// from was when gone is false.
func waitFile(t *testing.T, path, was string, gone bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(path)
		switch {
		case gone && os.IsNotExist(err):
			return
		case !gone && err == nil && string(b) != was:
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the setup token file at %s never changed (gone %v)", path, gone)
}

// setupWith sets the owner up with token, binding an authenticator app when
// the setup asks for one.
func setupWith(c *composition, t *testing.T, token string) error {
	in, err := c.auth.Service().SetupWithPassword(t.Context(), secure,
		account.SetupPassword{Token: access.NewSecret(token), Username: "owner", Password: access.NewSecret(ownerPassword)})
	if err == nil {
		c.complete(t, in)
	}
	return err
}

func TestSetupToken(t *testing.T) {
	ticks := make(chan time.Time)
	c := composeWith(t, settings.DefaultOf[settings.Security](), composeConfig{opts: accounts.TestOptions{SetupTicks: ticks}})

	first := readToken(t, c.setupPath)
	info, err := os.Stat(c.setupPath)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("file mode %o, want 600", mode)
	}
	if dir, err := os.Stat(filepath.Dir(c.setupPath)); err != nil || dir.Mode().Perm() != 0o700 {
		t.Errorf("directory %v (%v), want mode 700", dir.Mode().Perm(), err)
	}
	if got := grepLines(c.logs.String(), "no account exists yet"); !strings.Contains(got, "level=INFO") ||
		!strings.Contains(got, "setup_token_file="+c.setupPath) ||
		!strings.Contains(got, "run `docker exec <container> seadex-scout admin setup-token` on the host and enter the token it prints on the setup page") ||
		strings.Contains(got, "anyone who reaches") {
		t.Errorf("start line = %q, want one INFO naming the docker exec command and the file, and no token-free claim", got)
	}

	ticks <- time.Now()
	waitFile(t, c.setupPath, first+"\n", false)
	second := readToken(t, c.setupPath)
	if err := setupWith(c, t, first); err == nil {
		t.Fatal("the token a reissue replaced still set up the owner")
	}
	if err := setupWith(c, t, second); err != nil {
		t.Fatalf("setup with the file's token: %v", err)
	}
	waitFile(t, c.setupPath, "", true)

	if err := os.WriteFile(c.setupPath, []byte("leftover\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ticks <- time.Now()
	waitFile(t, c.setupPath, "", true)

	if err := os.WriteFile(c.setupPath, []byte("leftover\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.auth.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.start(t)
	if _, err := os.Stat(c.setupPath); !os.IsNotExist(err) {
		t.Errorf("a start with the owner set up left the file (%v)", err)
	}

	logs := c.logs.String()
	for _, token := range []string{first, second} {
		if strings.Contains(logs, token) {
			t.Error("a setup token reached the log")
		}
	}
	if n := lines(logs, "no account exists yet"); n != 2 {
		t.Errorf("%d unclaimed-window lines, want 2: the start and the reissue", n)
	}
}

// TestSetupTokenWriteFails covers a reissue whose file write fails: the
// issue already voided the file's token, so the file goes and the ERROR
// names the command that prints a working one.
func TestSetupTokenWriteFails(t *testing.T) {
	ticks := make(chan time.Time)
	c := composeWith(t, settings.DefaultOf[settings.Security](), composeConfig{opts: accounts.TestOptions{SetupTicks: ticks}})
	readToken(t, c.setupPath)

	// A directory at the file's path refuses the rename under root too.
	if err := os.Remove(c.setupPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(c.setupPath, 0o700); err != nil {
		t.Fatal(err)
	}
	ticks <- time.Now()
	waitFile(t, c.setupPath, "", true)

	logs := c.logs.String()
	got := grepLines(logs, "could not write the setup token file")
	if !strings.Contains(got, "level=ERROR") ||
		!strings.Contains(got, "run `docker exec <container> seadex-scout admin setup-token` for a token") ||
		!strings.Contains(got, "setup_token_file="+c.setupPath) {
		t.Errorf("write failure line = %q, want one ERROR naming the docker exec command and the file", got)
	}
	if strings.Contains(logs, "the owner account exists") {
		t.Error("a failed write logged that the owner account exists")
	}
}

// TestSetupTokenRefusesAnOpenDirectory: a token directory another uid can
// write is refused before the token lands in it, with no path in the error,
// and the ERROR names the folder fix: the admin socket shares that folder.
func TestSetupTokenRefusesAnOpenDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "setup-token")
	c := composeWith(t, settings.DefaultOf[settings.Security](), composeConfig{deps: func(d *accounts.Deps) { d.SetupTokenPath = path }})

	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("token file: %v, want none written", err)
	}
	got := grepLines(c.logs.String(), "could not write the setup token file")
	_, errText, _ := strings.Cut(got, " error=")
	if !strings.Contains(got, "level=ERROR") || !strings.Contains(errText, strings.TrimPrefix(filesafe.ErrModeTooOpen.Error(), "filesafe: ")) ||
		strings.Contains(errText, dir) {
		t.Errorf("write failure line = %q, want one ERROR whose error is filesafe's mode refusal with no path", got)
	}
	if !strings.Contains(got, "chmod 700") || !strings.Contains(got, "chown") || !strings.Contains(got, "restart") ||
		strings.Contains(got, "admin setup-token") {
		t.Errorf("write failure line = %q, want the folder's chmod or chown remedy and no admin setup-token", got)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o777 {
		t.Errorf("directory mode %v (%v), want it left at 0777", fi.Mode().Perm(), err)
	}
}
