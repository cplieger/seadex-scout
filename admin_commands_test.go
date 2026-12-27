package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/admin"
)

// adminSocket serves the composed daemon's admin commands as the daemon
// does, on a socket under a fresh short directory, until the test ends. The
// harness's own directory is not used: its path grows with the subtest name
// and can pass the 108 bytes of sun_path.
func (p *passHarness) adminSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "adm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "run", "admin.sock")
	ln, err := admin.Listen(path)
	if err != nil {
		t.Fatalf("admin.Listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := serveAdmin(ctx, ln, adminCommands{c: &p.c})
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return path
}

// adminRun runs `seadex-scout admin args` against socket, returning its exit
// code, stdout and stderr.
func adminRun(t *testing.T, socket string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	req, err := admin.ParseArgs(args)
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code = admin.Run(t.Context(), socket, req, admin.Terminal{Out: &out, Err: &errOut})
	if code != 0 {
		t.Logf("admin %s stderr: %s", args[0], errOut.String())
	}
	return code, out.String(), errOut.String()
}

func TestAdminTemporaryPassword(t *testing.T) {
	const chosen = "the owner's new passphrase after the socket"
	p, _ := securityHarness(t, localURL, harnessOptions{})
	session := p.ownerSession(t, time.Now())
	socket := p.adminSocket(t)

	code, out, _ := adminRun(t, socket, "temporary-password")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	temporary := strings.TrimSpace(out)
	if err := p.passwordSignIn(t); err == nil {
		t.Error("the old password still signs in")
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://192.0.2.10:9118/api/v1/bootstrap", http.NoBody)
	session.apply(p, r)
	if _, err := p.c.auth.Authenticator().Authenticate(r); err == nil {
		t.Error("a session from before the issue still authenticates")
	}
	svc := p.c.auth.Service()
	in, err := svc.PasswordLogin(t.Context(), lanClient, account.Credentials{Username: "owner", Password: access.NewSecret(temporary)})
	if err != nil || in.Pending == nil || in.Pending.Next != account.NextSetCredential {
		t.Fatalf("sign-in with the printed password = %+v, %v; want a set_credential step", in.Pending, err)
	}
	set, err := svc.SetCredentialPassword(t.Context(), lanClient, in.Pending.Ticket, access.NewSecret(chosen))
	if err != nil || set.Pending == nil || set.Pending.Next != account.NextEnrol {
		t.Fatalf("SetCredentialPassword = %+v, %v; want an enrolment, the temporary password having removed the authenticator app", set.Pending, err)
	}
	p.enrol(t, lanClient, set.Pending.Ticket)
	in, err = svc.PasswordLogin(t.Context(), lanClient, account.Credentials{Username: "owner", Password: access.NewSecret(chosen)})
	if err != nil || in.Pending == nil || in.Pending.Next != account.NextSecondFactor {
		t.Errorf("the chosen password = %+v, %v; want the code step", in.Pending, err)
	}
}

func TestAdminSetupToken(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	socket := p.adminSocket(t)
	startup, err := os.ReadFile(p.deps.setupToken)
	if err != nil {
		t.Fatal(err)
	}

	code, out, _ := adminRun(t, socket, "setup-token")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	file, err := os.ReadFile(p.deps.setupToken)
	if err != nil {
		t.Fatal(err)
	}
	if out != string(file) || len(strings.TrimSpace(out)) != 64 {
		t.Errorf("stdout %q, want the token the file holds (%d bytes)", out, len(file))
	}

	p.owner(t)
	if code, out, _ := adminRun(t, socket, "setup-token"); code != 1 || out != "" {
		t.Errorf("after setup: exit %d, stdout %q; want 1 and nothing on stdout", code, out)
	}
	var logs strings.Builder
	h := slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})
	for _, r := range rec.Records() {
		if err := h.Handle(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	for _, token := range []string{strings.TrimSpace(string(startup)), strings.TrimSpace(out)} {
		if strings.Contains(logs.String(), token) {
			t.Errorf("a setup token reached the log:\n%s", logs.String())
		}
	}
}

func TestAdminWithNoAccountService(t *testing.T) {
	cmds := adminCommands{c: &composed{}}
	if _, err := cmds.TemporaryPassword(t.Context(), false); !errors.Is(err, admin.ErrUnavailable) {
		t.Errorf("TemporaryPassword = %v", err)
	}
	if _, err := cmds.IssueSetupToken(t.Context()); !errors.Is(err, admin.ErrUnavailable) {
		t.Errorf("IssueSetupToken = %v", err)
	}
}
