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
	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// adminCommand runs `seadex-scout admin args` from bin against dir's admin
// socket with stdin in, as cred when it is set.
func adminCommand(t *testing.T, bin, dir, in string, cred *syscall.Credential, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), bin, append([]string{"admin"}, args...)...)
	cmd.Env = cliEnv(dir)
	cmd.Stdin = strings.NewReader(in)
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

// adminLines is the daemon's diagnostics lines for command.
func (d *daemon) adminLines(command string) []logRecord {
	return d.logs.all(func(r logRecord) bool { return r.msg() == "admin command" && r.str("command") == command })
}

// setUp creates the owner with the setup file's token and ownerPassword,
// and returns the browser signed in by it.
func (s *authSite) setUp(t *testing.T) *browser {
	t.Helper()
	b := s.browser(t)
	resp, body := b.send(t, http.MethodPost, "/api/v1/auth/setup/password",
		mustJSON(t, accesshttp.SetupPasswordRequest{Token: s.setupToken(t), Username: "owner", Password: ownerPassword}), nil)
	resp, body = b.complete(t, resp, body)
	if resp.StatusCode != http.StatusOK || b.sessionCookie(t) == "" {
		t.Fatalf("setup = %d %s", resp.StatusCode, body)
	}
	return b
}

// mintKey creates a read key through b's session and returns its plaintext.
func (b *browser) mintKey(t *testing.T, label string) string {
	t.Helper()
	resp, body := b.send(t, http.MethodPost, "/api/v1/auth/apikeys",
		mustJSON(t, accesshttp.NewKeyRequest{Label: label, Scopes: []string{"read"}}), nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v1/auth/apikeys = %d %s", resp.StatusCode, body)
	}
	return decodeAs[accesshttp.KeyCreatedResponse](t, "key created", body).Key
}

// keyOnAuthKeys is what GET /api/v1/auth/apikeys answers key alone: 403
// person_required for a live key, since no key reaches an auth
// route, and 401 auth_key_invalid for one access no longer holds.
func (s *authSite) keyOnAuthKeys(t *testing.T, key string) (int, errcode.Code) {
	t.Helper()
	resp, body := s.browser(t).send(t, http.MethodGet, "/api/v1/auth/apikeys", nil, http.Header{"Authorization": {"Bearer " + key}})
	return resp.StatusCode, decodeAs[httpwire.Envelope](t, "authKeys with a key", body).Code
}

func (b *browser) me(t *testing.T) int {
	t.Helper()
	resp, _ := b.send(t, http.MethodGet, "/api/v1/auth/me", nil, nil)
	return resp.StatusCode
}

// temporarySignIn signs b in with the one-time password temp, which answers
// a set_credential step and no session, sets chosen through that step,
// which answers credential_set and still no session, then signs in with
// chosen.
func (b *browser) temporarySignIn(t *testing.T, temp, chosen string) {
	t.Helper()
	resp, body := b.send(t, http.MethodPost, "/api/v1/auth/login/password",
		mustJSON(t, accesshttp.LoginRequest{Username: "owner", Password: temp}), nil)
	out := decodeAs[accesshttp.SignInOutcome](t, "temporary sign-in", body)
	if resp.StatusCode != http.StatusOK || out.Pending == nil || out.Pending.Next != account.NextSetCredential || b.sessionCookie(t) != "" {
		t.Fatalf("sign-in with the temporary password = %d %s, session cookie %q; want a set_credential step", resp.StatusCode, body, b.sessionCookie(t))
	}
	resp, body = b.send(t, http.MethodPost, "/api/v1/auth/login/set-password",
		mustJSON(t, accesshttp.SetPasswordRequest{Ticket: out.Pending.Ticket, Password: chosen}), nil)
	resp, body = b.complete(t, resp, body)
	if set := decodeAs[accesshttp.SignInOutcome](t, "setting the chosen password", body); resp.StatusCode != http.StatusOK ||
		set.CredentialSet == nil || b.sessionCookie(t) != "" {
		t.Fatalf("setting the chosen password = %d %s, session cookie %q; want credential_set and no session", resp.StatusCode, body, b.sessionCookie(t))
	}
	b.signInWith(t, chosen)
}

func TestAdminTemporaryPassword(t *testing.T) {
	const kept, cleared = "a chosen passphrase after the first issue", "a second passphrase after the keys went"
	site := startAuthSite(t, mfaIdP(t))
	owner := site.setUp(t)
	first := owner.mintKey(t, "first")
	if status, code := site.keyOnAuthKeys(t, first); status != http.StatusForbidden || code != wire.CodePersonRequired {
		t.Fatalf("a live key on authKeys = %d %s, want 403 person_required", status, code)
	}
	var temps []string
	issue := func(t *testing.T, args ...string) (temp, message string) {
		t.Helper()
		code, out, errOut := adminCommand(t, binary, site.dir, "", nil, append([]string{"temporary-password"}, args...)...)
		temp = strings.TrimSuffix(out, "\n")
		if code != 0 || temp == "" || strings.Contains(temp, "\n") || strings.Contains(errOut, temp) || !strings.Contains(errOut, site.public) {
			t.Fatalf("exit %d, stdout %q, stderr %q; want the password alone on stdout and the HTTPS address on stderr", code, out, errOut)
		}
		temps = append(temps, temp)
		return temp, errOut
	}

	t.Run("with --keep-keys it ends the sessions and keeps the keys", func(t *testing.T) {
		temp, message := issue(t, "--keep-keys")
		if !strings.Contains(message, "keys were kept") {
			t.Errorf("stderr %q, want it saying the keys were kept", message)
		}
		if got := owner.me(t); got != http.StatusUnauthorized {
			t.Errorf("the old session's /api/v1/auth/me = %d, want 401", got)
		}
		if status, code := site.keyOnAuthKeys(t, first); status != http.StatusForbidden || code != wire.CodePersonRequired {
			t.Errorf("the kept key on authKeys = %d %s, want 403 person_required", status, code)
		}
		site.browser(t).temporarySignIn(t, temp, kept)
	})

	again := site.browser(t)
	again.signInWith(t, kept)
	second := again.mintKey(t, "second")

	t.Run("without --keep-keys it ends the sessions and deletes the keys", func(t *testing.T) {
		temp, message := issue(t)
		if !strings.Contains(message, "keys were deleted") {
			t.Errorf("stderr %q, want it saying the keys were deleted", message)
		}
		if got := again.me(t); got != http.StatusUnauthorized {
			t.Errorf("the old session's /api/v1/auth/me = %d, want 401", got)
		}
		for name, key := range map[string]string{"the kept key": first, "the newer key": second} {
			if status, code := site.keyOnAuthKeys(t, key); status != http.StatusUnauthorized || code != wire.CodeAuthKeyInvalid {
				t.Errorf("%s on authKeys = %d %s, want 401 auth_key_invalid", name, status, code)
			}
		}
		site.browser(t).temporarySignIn(t, temp, cleared)
		site.browser(t).signInWith(t, cleared)
		resp, body := site.browser(t).send(t, http.MethodPost, "/api/v1/auth/login/password",
			mustJSON(t, accesshttp.LoginRequest{Username: "owner", Password: temp}), nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("the spent temporary password signs in again: %d %s", resp.StatusCode, body)
		}
	})

	t.Run("each issue writes one line with the socket's actor and no password", func(t *testing.T) {
		lines := site.d.adminLines("temporary-password")
		if len(lines) != 2 {
			t.Fatalf("temporary-password lines = %d, want 2; output:\n%s", len(lines), site.d.logs.output())
		}
		for i, keep := range []string{"true", "false"} {
			if lines[i].str("actor") != "admin-socket" || lines[i].str("keep_keys") != keep {
				t.Errorf("line %d = %v, want actor admin-socket and keep_keys %s", i, lines[i], keep)
			}
		}
		for _, pw := range append(temps, kept, cleared) {
			if where := site.leaked(pw); len(where) > 0 {
				t.Errorf("a password appears in %v", where)
			}
		}
	})

	t.Run("reset-password is an unknown command", func(t *testing.T) {
		if code, out, errOut := adminCommand(t, binary, site.dir, kept+"\n", nil, "reset-password"); code != 2 {
			t.Errorf("admin reset-password: exit %d, stdout %q, stderr %q; want exit 2", code, out, errOut)
		}
	})
}

func TestAdminSetupToken(t *testing.T) {
	site := startAuthSite(t, mfaIdP(t))
	old := site.setupToken(t)

	code, out, errOut := adminCommand(t, binary, site.dir, "", nil, "setup-token")
	token := strings.TrimSuffix(out, "\n")
	if code != 0 || token == "" || token == old {
		t.Fatalf("exit %d, stdout %q, stderr %q; want a new token", code, out, errOut)
	}
	if file := site.setupToken(t); file != token {
		t.Errorf("the setup token file holds %q, want the printed token", file)
	}

	t.Run("the old token is refused", func(t *testing.T) {
		b := site.browser(t)
		resp, body := b.send(t, http.MethodPost, "/api/v1/auth/setup/password",
			mustJSON(t, accesshttp.SetupPasswordRequest{Token: old, Username: "owner", Password: ownerPassword}), nil)
		if env := decodeAs[httpwire.Envelope](t, "setup with the old token", body); env.Code != errcode.Code(access.CodeTokenInvalid) || b.sessionCookie(t) != "" {
			t.Errorf("setup with the old token = %d %s, want auth_token_invalid and no session", resp.StatusCode, body)
		}
	})
	t.Run("the new token sets up the owner", func(t *testing.T) {
		b := site.browser(t)
		resp, body := b.send(t, http.MethodPost, "/api/v1/auth/setup/password",
			mustJSON(t, accesshttp.SetupPasswordRequest{Token: token, Username: "owner", Password: ownerPassword}), nil)
		resp, body = b.complete(t, resp, body)
		if resp.StatusCode != http.StatusOK || b.sessionCookie(t) == "" {
			t.Fatalf("setup with the new token = %d %s", resp.StatusCode, body)
		}
	})

	t.Run("after setup it exits 1 saying setup is complete", func(t *testing.T) {
		code, out, errOut := adminCommand(t, binary, site.dir, "", nil, "setup-token")
		if code != 1 || out != "" || !strings.Contains(errOut, "setup is complete") {
			t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		if _, err := os.Stat(filepath.Join(site.dir, "run", "setup-token")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the setup token file after setup: %v, want it gone", err)
		}
	})

	t.Run("the token is in no log record", func(t *testing.T) {
		if where := site.leaked(token); len(where) > 0 || strings.Contains(errOut, token) {
			t.Errorf("the issued token appears in %v (or the command's stderr)", where)
		}
		if lines := site.d.adminLines("setup-token"); len(lines) != 1 || lines[0].str("actor") != "admin-socket" {
			t.Errorf("setup-token lines = %v, want one with actor admin-socket", lines)
		}
	})
}

// TestAdminSocketOwnerOnly is the unprivileged witness of
// TestAdminSocketAsAnotherUser: the modes that refuse another uid.
func TestAdminSocketOwnerOnly(t *testing.T) {
	u := startUpstream(t)
	dir := t.TempDir()
	startDaemon(t, u.env(dir))
	for path, want := range map[string]os.FileMode{
		filepath.Join(dir, "run"):               os.ModeDir | 0o700,
		filepath.Join(dir, "run", "admin.sock"): os.ModeSocket | 0o600,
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
	bin := executableCopy(t)
	before, err := os.ReadFile(filepath.Join(dir, "run", "setup-token"))
	if err != nil {
		t.Fatal(err)
	}

	code, out, errOut := adminCommand(t, bin, dir, "", &syscall.Credential{Uid: 65534, Gid: 65534}, "setup-token")
	if code != 1 || out != "" {
		t.Fatalf("setup-token as uid 65534: exit %d, stdout %q, want 1 and nothing on stdout", code, out)
	}
	for _, want := range []string{"refused this user", "docker exec --user"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q: %s", want, errOut)
		}
	}
	if lines := d.adminLines("setup-token"); len(lines) != 0 {
		t.Errorf("the daemon ran a refused user's setup-token: %v", lines)
	}
	if after, err := os.ReadFile(filepath.Join(dir, "run", "setup-token")); err != nil || !bytes.Equal(before, after) {
		t.Errorf("the setup token file changed after a refused user's command (%v)", err)
	}
}

// TestAdminRemovedVerbs pins that the removed account verbs are refused as
// an invalid invocation before the socket is dialled. The refusal is the
// process's one ERROR log line, which the JSON handler writes to stdout.
func TestAdminRemovedVerbs(t *testing.T) {
	site := startAuthSite(t, mfaIdP(t))
	site.setUp(t)
	for line, args := range map[string][]string{
		"enable-password-login": {"enable-password-login"},
		"key-create":            {"key", "create", "--label", "x", "--scope", "read"},
	} {
		t.Run(line, func(t *testing.T) {
			code, out, errOut := adminCommand(t, binary, site.dir, "", nil, args...)
			if code != 2 || !strings.Contains(out, `"msg":"invalid invocation"`) || !strings.Contains(out, `"error_kind":`) || !strings.Contains(out, `"valid":"valid invocations are `) || errOut != "" {
				t.Errorf("exit %d, stdout %q, stderr %q; want 2 and one invalid invocation line with its error_kind and the valid invocations", code, out, errOut)
			}
			if lines := site.d.adminLines(line); len(lines) != 0 {
				t.Errorf("the daemon ran %s: %v", line, lines)
			}
		})
	}
}
