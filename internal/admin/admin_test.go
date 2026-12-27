package admin_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/admin"
)

// commands is the daemon side a test answers with: each call is recorded,
// and the next answer is the head of its queue.
type commands struct {
	keepKeys []bool
	issueErr []error
	token    func() (access.Secret, error)
	mu       sync.Mutex
}

const (
	temporary   = "ABCD-EFGH-JKLM-NPQR" // gitleaks:allow
	httpsOrigin = "https://scout.example.test"
)

func (c *commands) TemporaryPassword(_ context.Context, keepKeys bool) (account.IssuedTemporaryPassword, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.keepKeys = append(c.keepKeys, keepKeys)
	if len(c.issueErr) > 0 {
		err := c.issueErr[0]
		c.issueErr = c.issueErr[1:]
		return account.IssuedTemporaryPassword{}, err
	}
	return account.IssuedTemporaryPassword{
		Password:    access.NewSecret(temporary),
		HTTPSOrigin: httpsOrigin,
		ExpiresAt:   time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC),
	}, nil
}

func (c *commands) IssueSetupToken(context.Context) (access.Secret, error) { return c.token() }

func (c *commands) calls() []bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]bool(nil), c.keepKeys...)
}

type syncBuffer struct {
	b  bytes.Buffer
	mu sync.Mutex
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// shortDir is a fresh directory whose path leaves a socket under it within
// the 108 bytes of sun_path, which t.TempDir's long subtest names can pass.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "adm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// socket serves cmds on an admin socket under a fresh /config/run stand-in
// until the test ends, and returns its path and the daemon's log.
func socket(t *testing.T, cmds admin.Commands) (string, *syncBuffer) {
	t.Helper()
	path := filepath.Join(shortDir(t), "run", "admin.sock")
	ln, err := admin.Listen(path)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	logs := &syncBuffer{}
	h := admin.NewHandler(cmds, slog.New(slog.NewTextHandler(logs, nil)))
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan error, 1)
	go func() { done <- admin.Serve(ctx, ln, h) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	return path, logs
}

// terminal is a CLI's output streams.
type terminal struct {
	out bytes.Buffer
	err bytes.Buffer
}

func (tm *terminal) streams() admin.Terminal { return admin.Terminal{Out: &tm.out, Err: &tm.err} }

func run(t *testing.T, path string, tm *terminal, args ...string) int {
	t.Helper()
	req, err := admin.ParseArgs(args)
	if err != nil {
		t.Fatalf("ParseArgs(%q): %v", args, err)
	}
	return admin.Run(t.Context(), path, req, tm.streams())
}

// commandLines are the daemon's lines for a command it carried out.
func commandLines(logs, command string) []string {
	var out []string
	for line := range strings.Lines(logs) {
		if strings.Contains(line, `msg="admin command"`) && strings.Contains(line, "command="+command) {
			out = append(out, line)
		}
	}
	return out
}

func wantOneLine(t *testing.T, logs, command string) {
	t.Helper()
	got := commandLines(logs, command)
	if len(got) != 1 || !strings.Contains(got[0], "actor=admin-socket") || !strings.Contains(got[0], "level=INFO") {
		t.Errorf("daemon lines for %s = %q, want one INFO line with actor admin-socket", command, got)
	}
}

func TestTemporaryPassword(t *testing.T) {
	t.Run("it prints the password once on stdout and ends sessions and keys", func(t *testing.T) {
		cmds := &commands{}
		path, logs := socket(t, cmds)
		tm := &terminal{}
		if code := run(t, path, tm, "temporary-password"); code != 0 {
			t.Fatalf("exit %d, stderr %q", code, tm.err.String())
		}
		if got := cmds.calls(); len(got) != 1 || got[0] {
			t.Errorf("the daemon got %v, want one issue with keepKeys false", got)
		}
		if got := tm.out.String(); got != temporary+"\n" {
			t.Errorf("stdout %q, want the password and a newline", got)
		}
		errText := tm.err.String()
		for _, want := range []string{"every session ended", "API keys were deleted", httpsOrigin, "2026-12-08T12:00:00Z", "choose a new password, then sign in with it"} {
			if !strings.Contains(errText, want) {
				t.Errorf("stderr %q, want %q", errText, want)
			}
		}
		if strings.Contains(errText, temporary) || strings.Contains(logs.String(), temporary) {
			t.Error("the password reached stderr or the daemon's log")
		}
		wantOneLine(t, logs.String(), "temporary-password")
	})

	t.Run("--keep-keys keeps the keys", func(t *testing.T) {
		cmds := &commands{}
		path, _ := socket(t, cmds)
		tm := &terminal{}
		if code := run(t, path, tm, "temporary-password", "--keep-keys"); code != 0 {
			t.Fatalf("exit %d, stderr %q", code, tm.err.String())
		}
		if got := cmds.calls(); len(got) != 1 || !got[0] {
			t.Errorf("the daemon got %v, want keepKeys", got)
		}
		if got := tm.err.String(); !strings.Contains(got, "API keys were kept") {
			t.Errorf("stderr %q, want the keys named as kept", got)
		}
	})

	t.Run("with no account it names how to create one", func(t *testing.T) {
		path, _ := socket(t, &commands{issueErr: []error{accounts.ErrNoOwner}})
		tm := &terminal{}
		if code := run(t, path, tm, "temporary-password"); code != 1 {
			t.Fatalf("exit %d, want 1", code)
		}
		want := "no account exists yet: run seadex-scout admin setup-token and enter the token it prints on the setup page"
		if !strings.Contains(tm.err.String(), want) || tm.out.Len() != 0 {
			t.Errorf("stdout %q, stderr %q, want only %q on stderr", tm.out.String(), tm.err.String(), want)
		}
	})
}

func TestSetupToken(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" // gitleaks:allow

	t.Run("it prints the token on stdout only", func(t *testing.T) {
		path, logs := socket(t, &commands{token: func() (access.Secret, error) { return access.NewSecret(token), nil }})
		tm := &terminal{}
		if code := run(t, path, tm, "setup-token"); code != 0 {
			t.Fatalf("exit %d, stderr %q", code, tm.err.String())
		}
		if got := tm.out.String(); got != token+"\n" {
			t.Errorf("stdout %q, want the token and a newline", got)
		}
		if strings.Contains(tm.err.String(), token) || strings.Contains(logs.String(), token) {
			t.Error("the token reached stderr or the daemon's log")
		}
		wantOneLine(t, logs.String(), "setup-token")
	})

	t.Run("after setup it exits 1 with setup complete", func(t *testing.T) {
		path, _ := socket(t, &commands{token: func() (access.Secret, error) { return access.Secret{}, account.ErrSetupComplete }})
		tm := &terminal{}
		if code := run(t, path, tm, "setup-token"); code != 1 {
			t.Fatalf("exit %d, want 1", code)
		}
		if tm.out.Len() != 0 || !strings.Contains(tm.err.String(), "setup is complete") {
			t.Errorf("stdout %q, stderr %q, want only setup complete on stderr", tm.out.String(), tm.err.String())
		}
	})
}

func TestUnavailableCommands(t *testing.T) {
	cases := map[string]struct {
		cmds admin.Commands
		want string
	}{
		"in the hold state": {cmds: admin.Hold("store_format"), want: "the store cannot be opened (store_format)"},
		"with no account service": {cmds: &commands{
			issueErr: []error{admin.ErrUnavailable},
			token:    func() (access.Secret, error) { return access.Secret{}, admin.ErrUnavailable },
		}, want: "the account service did not start"},
		"on a fault": {cmds: &commands{
			issueErr: []error{errors.New("disk on fire")},
			token:    func() (access.Secret, error) { return access.Secret{}, errors.New("disk on fire") },
		}, want: "the daemon's log says why"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			path, _ := socket(t, tc.cmds)
			for _, args := range [][]string{{"temporary-password"}, {"setup-token"}} {
				tm := &terminal{}
				if code := run(t, path, tm, args...); code != 1 {
					t.Errorf("%s: exit %d, want 1", args[0], code)
				}
				if got := tm.err.String(); !strings.Contains(got, tc.want) || strings.Contains(got, "disk on fire") {
					t.Errorf("%s: stderr %q, want %q and no raw error", args[0], got, tc.want)
				}
			}
		})
	}
}

func TestNoDaemon(t *testing.T) {
	path := filepath.Join(shortDir(t), "admin.sock")
	tm := &terminal{}
	if code := run(t, path, tm, "setup-token"); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if got := tm.err.String(); !strings.Contains(got, "no seadex-scout daemon is listening on "+path) {
		t.Errorf("stderr %q, want the missing daemon named", got)
	}
}

func TestListen(t *testing.T) {
	path := filepath.Join(shortDir(t), "run", "admin.sock")
	ln, err := admin.Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	sock, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if sock.Mode()&os.ModeSocket == 0 || sock.Mode().Perm() != 0o600 {
		t.Errorf("socket mode %v, want an owner-only socket", sock.Mode())
	}
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if dir.Mode().Perm() != 0o700 {
		t.Errorf("directory mode %o, want 700", dir.Mode().Perm())
	}
}

// TestListenRefusesAnUnsafeDir: a socket directory that already exists is
// proved owner-only and owned before the socket is bound in it.
func TestListenRefusesAnUnsafeDir(t *testing.T) {
	for _, tc := range []struct {
		dir  func(t *testing.T) string
		want error
		name string
	}{
		{name: "open to group and other", want: filesafe.ErrModeTooOpen, dir: func(t *testing.T) string {
			dir := runDir(t)
			if err := os.Chmod(dir, 0o777); err != nil {
				t.Fatal(err)
			}
			return dir
		}},
		{name: "owned by another uid", want: filesafe.ErrNotOwned, dir: func(t *testing.T) string {
			if os.Geteuid() != 0 {
				t.Skip("chown to another uid needs root")
			}
			dir := runDir(t)
			if err := os.Chown(dir, 65534, 65534); err != nil {
				t.Fatal(err)
			}
			return dir
		}},
		{name: "owned by root, unprivileged", want: filesafe.ErrNotOwned, dir: func(t *testing.T) string {
			if os.Geteuid() == 0 {
				t.Skip("root owns /")
			}
			return "/"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := tc.dir(t)
			path := filepath.Join(dir, "admin.sock")
			ln, err := admin.Listen(path)
			if err == nil {
				_ = ln.Close()
				t.Fatalf("Listen(%q) = nil, want %v", path, tc.want)
			}
			if !errors.Is(err, tc.want) || strings.Contains(err.Error(), dir) {
				t.Errorf("Listen = %q, want %v and no path", err, tc.want)
			}
			if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("socket: %v, want none bound", err)
			}
		})
	}
}

// runDir is an owner-only directory to put a socket in.
func runDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(shortDir(t), "run")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestParseArgs(t *testing.T) {
	valid := map[string]struct {
		args []string
		want admin.Request
	}{
		"temporary-password":             {[]string{"temporary-password"}, admin.Request{Command: admin.TemporaryPassword}},
		"temporary-password --keep-keys": {[]string{"temporary-password", "--keep-keys"}, admin.Request{Command: admin.TemporaryPassword, KeepKeys: true}},
		"setup-token":                    {[]string{"setup-token"}, admin.Request{Command: admin.SetupToken}},
	}
	for name, tc := range valid {
		t.Run(name, func(t *testing.T) {
			got, err := admin.ParseArgs(tc.args)
			if err != nil || got != tc.want {
				t.Errorf("ParseArgs = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
	for _, args := range [][]string{
		nil,
		{"sessions"},
		{"setup-token", "--keep-keys"},
		{"reset-password"},
		{"reset-password", "--keep-keys"},
		{"temporary-password", "owner"},
		{"temporary-password", "--keep-keys", "--keep-keys"},
		{"enable-password-login"},
		{"key"},
		{"key", "create", "--label", "x", "--scope", "read"},
	} {
		if _, err := admin.ParseArgs(args); err == nil {
			t.Errorf("ParseArgs(%q) accepted", args)
		}
	}
}
