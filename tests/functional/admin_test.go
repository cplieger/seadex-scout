//go:build functional

package functional

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesshttp"
	"github.com/cplieger/access/account"
)

// adminCommand runs `seadex-scout admin args` from bin against dir's admin
// socket, as cred when it is set.
func adminCommand(t *testing.T, bin, dir string, cred *syscall.Credential, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), bin, append([]string{"admin"}, args...)...)
	cmd.Env = cliEnv(dir)
	if cred != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: cred}
	}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exitErr):
		code = exitErr.ExitCode()
	default:
		t.Fatalf("admin %q: %v", args, err)
	}
	return code, out.String(), errOut.String()
}

func adminSocket(dir string) string { return filepath.Join(dir, "admin", "admin.sock") }

// mintKey creates a key with rights through b's session and returns its
// plaintext.
func (b *browser) mintKey(t *testing.T, label string, rights ...string) string {
	t.Helper()
	key, _ := b.mintScoped(t, label, rights...)
	return key
}

// reads is what the library answers key.
func (s *authSite) reads(t *testing.T, key string) int {
	t.Helper()
	resp, _ := s.browser(t).send(t, http.MethodGet, "/api/library", nil, bearer(key))
	return resp.StatusCode
}

func (b *browser) me(t *testing.T) int {
	t.Helper()
	resp, _ := b.send(t, http.MethodGet, "/api/auth/me", nil, nil)
	return resp.StatusCode
}

// temporarySignIn signs b in with the one-time password temp and a code, which
// asks for a password of the person's own, sets chosen, and signs in with it.
func (b *browser) temporarySignIn(t *testing.T, temp, chosen string) {
	t.Helper()
	resp, body := b.send(t, http.MethodPost, "/api/auth/login/password", credentials(t, ownerName, temp), nil)
	resp, body = b.complete(t, resp, body)
	out := decodeAs[accesshttp.SignInOutcome](t, "temporary sign-in", body)
	if resp.StatusCode != http.StatusOK || out.Pending == nil || out.Pending.Next != account.NextSetCredential || b.sessionCookie(t) != "" {
		t.Fatalf("sign-in with the temporary password = %d %s, session cookie %q; want a set_credential step", resp.StatusCode, body, b.sessionCookie(t))
	}
	resp, body = b.send(t, http.MethodPost, "/api/auth/login/set-password", mustJSON(t, map[string]string{"ticket": out.Pending.Ticket, "password": chosen}), nil)
	resp, body = b.complete(t, resp, body)
	if resp.StatusCode != http.StatusOK || b.sessionCookie(t) != "" {
		t.Fatalf("setting the chosen password = %d %s, session cookie %q; want 200 and no session yet", resp.StatusCode, body, b.sessionCookie(t))
	}
	b.signInWith(t, chosen)
}

// TestAdminTemporaryPassword: the printed password lets the owner back in
// once, ends every session, and takes the keys unless it is told to keep them.
func TestAdminTemporaryPassword(t *testing.T) {
	const kept, cleared = "a chosen made-up passphrase", "a second made-up passphrase"
	site := startAuthSite(t, startUpstream(t))
	owner := site.setUp(t)
	key := owner.mintKey(t, "first", access.RightView)
	if got := site.reads(t, key); got != http.StatusOK {
		t.Fatalf("the library with a new key = %d, want 200", got)
	}
	var temps []string
	issue := func(t *testing.T, args ...string) string {
		t.Helper()
		code, out, errOut := adminCommand(t, binary, site.dir, nil, append([]string{"temporary-password", ownerName}, args...)...)
		temp := strings.TrimSuffix(out, "\n")
		if code != 0 || temp == "" || strings.Contains(temp, "\n") || strings.Contains(errOut, temp) {
			t.Fatalf("exit %d, stdout of %d bytes, stderr %q; want the password alone on stdout", code, len(out), errOut)
		}
		temps = append(temps, temp)
		return temp
	}

	t.Run("with --keep-keys it ends the sessions and keeps the keys", func(t *testing.T) {
		temp := issue(t, "--keep-keys")
		if got := owner.me(t); got != http.StatusUnauthorized {
			t.Errorf("the old session's /api/auth/me = %d, want 401", got)
		}
		if got := site.reads(t, key); got != http.StatusOK {
			t.Errorf("the library with the kept key = %d, want 200", got)
		}
		site.browser(t).temporarySignIn(t, temp, kept)
	})
	t.Run("without --keep-keys it deletes them too", func(t *testing.T) {
		temp := issue(t)
		if got := site.reads(t, key); got != http.StatusUnauthorized {
			t.Errorf("the library with the deleted key = %d, want 401", got)
		}
		site.browser(t).temporarySignIn(t, temp, cleared)
		resp, body := site.browser(t).send(t, http.MethodPost, "/api/auth/login/password", credentials(t, ownerName, temp), nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("the spent temporary password signs in again: %d %s", resp.StatusCode, body)
		}
	})
	t.Run("no password is in an answer or the log", func(t *testing.T) {
		for _, pw := range append(temps, kept, cleared) {
			if where := site.leaked(pw); len(where) > 0 {
				t.Errorf("a password appears in %v", where)
			}
		}
	})
	t.Run("reset-password is no command", func(t *testing.T) {
		if code, out, errOut := adminCommand(t, binary, site.dir, nil, "reset-password"); code != 2 || out != "" || !strings.Contains(errOut, "temporary-password") {
			t.Errorf("admin reset-password: exit %d, stdout %q, stderr %q; want 2 and the commands there are", code, out, errOut)
		}
	})
}

// TestAdminSetupToken: each code ends the one before, and there is none once
// somebody has an account.
func TestAdminSetupToken(t *testing.T) {
	site := startAuthSite(t, startUpstream(t))
	issue := func() (int, string, string) { return adminCommand(t, binary, site.dir, nil, "setup-token") }
	code, first, errOut := issue()
	if code != 0 || strings.TrimSpace(first) == "" {
		t.Fatalf("exit %d, stderr %q; want a code", code, errOut)
	}
	_, second, _ := issue()
	if first == second {
		t.Error("two commands print one code")
	}
	site.setUp(t)
	if code, out, errOut := issue(); code != 1 || out != "" || errOut == "" {
		t.Errorf("after the setup: exit %d, stdout %q, stderr %q; want 1 and why", code, out, errOut)
	}
	for _, token := range []string{strings.TrimSpace(first), strings.TrimSpace(second)} {
		if where := site.leaked(token); len(where) > 0 {
			t.Errorf("a setup code appears in %v", where)
		}
	}
}

// TestAdminSocketOwnerOnly is the unprivileged witness of
// TestAdminSocketAsAnotherUser: the modes that refuse another uid.
func TestAdminSocketOwnerOnly(t *testing.T) {
	u := startUpstream(t)
	dir := t.TempDir()
	startDaemon(t, u.env(dir))
	for path, want := range map[string]os.FileMode{
		filepath.Dir(adminSocket(dir)): os.ModeDir | 0o700,
		adminSocket(dir):               os.ModeSocket | 0o600,
	} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode() & (os.ModeType | os.ModePerm); got != want {
			t.Errorf("%s mode = %v, want %v", path, got, want)
		}
	}
}

func TestAdminSocketAsAnotherUser(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("dropping to another uid needs root")
	}
	u := startUpstream(t)
	dir := worldDir(t)
	d := startDaemon(t, u.env(dir))
	code, out, errOut := adminCommand(t, executableCopy(t), dir, &syscall.Credential{Uid: 65534, Gid: 65534}, "setup-token")
	if code != 1 || out != "" || errOut == "" {
		t.Fatalf("setup-token as uid 65534: exit %d, stdout of %d bytes, stderr %q; want 1, nothing and why", code, len(out), errOut)
	}
	if lines := d.logs.all(func(r logRecord) bool { return strings.Contains(r.str("kind"), "setup_token") }); len(lines) != 0 {
		t.Errorf("the daemon ran a refused user's setup-token: %v", lines)
	}
}
