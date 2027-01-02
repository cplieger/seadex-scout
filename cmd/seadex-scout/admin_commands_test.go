package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/ownersock"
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
	ln, err := ownersock.Listen(ownersock.Config{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := serveAdmin(ctx, ln, p.c.reach)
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
	var out, errOut bytes.Buffer
	code = runAdminClient(t.Context(), args, socket, &out, &errOut)
	return code, out.String(), errOut.String()
}

// logText is every captured line with its attributes.
func logText(t *testing.T, rec *capture.Recorder) string {
	t.Helper()
	var logs strings.Builder
	h := slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})
	for _, r := range rec.Records() {
		if err := h.Handle(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	return logs.String()
}

// TestAdminTemporaryPassword: the printed password signs in once and asks for
// one of the person's own, and the sessions of before have ended.
func TestAdminTemporaryPassword(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	session := p.ownerSession(t, time.Now())
	socket := p.adminSocket(t)
	code, out, errs := adminRun(t, socket, "temporary-password", harnessOwner)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if w := p.call(t, session, http.MethodGet, "/api/library", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("a session from before = %d %s, want 401", w.Code, w.Body)
	}
	s := stepOf(t, p.atHomeBrowser().ask(t, http.MethodPost, "/api/auth/login/password", passwordBody(harnessOwner, strings.TrimSpace(out), "")))
	if s.Pending == nil || s.Pending.Next != "set_credential" {
		t.Errorf("signing in with the printed password = %+v, want a password of one's own asked for", s)
	}
	if code, out, _ := adminRun(t, socket, "temporary-password", "bob@example.com"); code != 1 || out != "" {
		t.Errorf("for nobody there: exit %d, stdout %q; want 1 and nothing", code, out)
	}
}

func TestAdminSetupToken(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	socket := p.adminSocket(t)
	code, out, errs := adminRun(t, socket, "setup-token")
	token := strings.TrimSpace(out)
	if code != 0 || token == "" {
		t.Fatalf("exit %d, stdout of %d bytes: %s", code, len(out), errs)
	}
	p.owner(t)
	if code, out, _ := adminRun(t, socket, "setup-token"); code != 1 || out != "" {
		t.Errorf("after a setup: exit %d, stdout %q; want 1 and nothing on stdout", code, out)
	}
	if strings.Contains(logText(t, rec), token) {
		t.Error("the setup code reached the log")
	}
}

// TestAdminCertificate: the fingerprints are those of the certificate the
// HTTPS port shows, and the root changes only to the one that was staged.
func TestAdminCertificate(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	socket := p.adminSocket(t)
	certs := p.c.reach.ports.Load().Certs()
	serving, root := certs.ServingFingerprint(), certs.RootFingerprint()
	code, out, errs := adminRun(t, socket, "fingerprint")
	if want := "certificate " + words(serving) + "\nroot        " + words(root) + "\n"; code != 0 || out != want {
		t.Errorf("fingerprint: exit %d, %q, %q; want 0 and %q", code, out, errs, want)
	}
	if code, _, errs := adminRun(t, socket, "activate-root", hex.EncodeToString(root[:4])); code != 1 || !strings.Contains(errs, "stage-root") {
		t.Errorf("activate-root with half a fingerprint: exit %d, %q; want 1 and where it comes from", code, errs)
	}
	code, next, errs := adminRun(t, socket, "stage-root")
	next = strings.TrimSpace(next)
	if code != 0 || next == words(root) || certs.RootFingerprint() != root {
		t.Fatalf("stage-root: exit %d, %q, %q; want the next root and today's in use", code, next, errs)
	}
	if code, _, errs := adminRun(t, socket, "activate-root", next); code != 0 || words(certs.RootFingerprint()) != next {
		t.Errorf("activate-root: exit %d, %q; want the staged root in use", code, errs)
	}
}

func TestAdminArguments(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		args []string
		want int
	}{
		"help":                          {want: 0},
		"no such command":               {args: []string{"reset"}, want: 2},
		"the removed reset-password":    {args: []string{"reset-password", "--keep-keys"}, want: 2},
		"the removed key create":        {args: []string{"key", "create", "--label", "x", "--scope", "read"}, want: 2},
		"the removed sessions":          {args: []string{"sessions", "revoke-all"}, want: 2},
		"temporary-password for nobody": {args: []string{"temporary-password"}, want: 2},
		"a fingerprint of something":    {args: []string{"fingerprint", "x"}, want: 2},
		"activate-root of nothing":      {args: []string{"activate-root"}, want: 2},
		"no daemon behind the socket":   {args: []string{"fingerprint"}, want: 1},
		"no daemon for a person either": {args: []string{"setup-token"}, want: 1},
	} {
		t.Run(name, func(t *testing.T) {
			if code, _, errs := adminRun(t, filepath.Join(t.TempDir(), "none.sock"), tc.args...); code != tc.want {
				t.Errorf("exit %d, %q; want %d", code, errs, tc.want)
			}
		})
	}
}

// TestAdminWithPeopleUnreadable: the commands about people say that they
// cannot, and the certificate's still answer.
func TestAdminWithPeopleUnreadable(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	people := p.c.reach.people
	p.c.reach.people = nil
	t.Cleanup(func() { p.c.reach.people = people })
	socket := p.adminSocket(t)
	if code, out, errs := adminRun(t, socket, "setup-token"); code != 1 || out != "" || errs == "" {
		t.Errorf("setup-token: exit %d, %q, %q; want 1 and why", code, out, errs)
	}
	if code, _, errs := adminRun(t, socket, "fingerprint"); code != 0 {
		t.Errorf("fingerprint: exit %d, %q; want 0", code, errs)
	}
}

// TestAdminLineNamesNoTypedCommand: another program on the socket can send any
// word, which the log does not repeat.
func TestAdminLineNamesNoTypedCommand(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	socket := p.adminSocket(t)
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", socket)
	}}}
	defer c.CloseIdleConnections()
	rec := capture.Default(t)
	for _, verb := range []string{"typed-by-somebody", verbFingerprint} {
		resp, err := c.Post("http://admin"+certificatePath, "application/json", strings.NewReader(`{"verb":"`+verb+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	for line, want := range map[capture.Message]string{"admin.command.refused": "unknown", "admin.command.done": verbFingerprint} {
		if got := rec.AttrValuesExact(line, "command"); !slices.Equal(got, []string{want}) {
			t.Errorf("%s names the commands %q, want %q alone", line, got, want)
		}
	}
}
