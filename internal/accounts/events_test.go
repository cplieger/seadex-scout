package accounts_test

import (
	"context"
	"crypto/tls"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/seadex-scout/internal/accounts"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// declaredEventKinds reads every EventKind constant from the pinned access
// module's account package source, so a kind a later tag adds is seen here
// before anything emits it.
func declaredEventKinds(t *testing.T) map[string]account.EventKind {
	t.Helper()
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/cplieger/access").Output()
	if err != nil {
		t.Fatalf("go list the access module: %v", err)
	}
	dir := filepath.Join(strings.TrimSpace(string(out)), "account")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]account.EventKind{}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				vs := spec.(*ast.ValueSpec)
				if typ, ok := vs.Type.(*ast.Ident); !ok || typ.Name != "EventKind" {
					continue
				}
				for i, id := range vs.Names {
					lit, ok := vs.Values[i].(*ast.BasicLit)
					if !ok {
						t.Fatalf("%s: EventKind %s is not a string literal", name, id.Name)
					}
					v, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					kinds[id.Name] = account.EventKind(v)
				}
			}
		}
	}
	if len(kinds) == 0 {
		t.Fatalf("no EventKind constant found in %s", dir)
	}
	return kinds
}

func TestEndsSessionsCoversEveryKind(t *testing.T) {
	for name, kind := range declaredEventKinds(t) {
		if _, listed := accounts.EndsSessions(kind); !listed {
			t.Errorf("account.%s (%q) is not classified as ending sessions or not", name, kind)
		}
	}
}

func TestEndsSessions(t *testing.T) {
	closing := []account.EventKind{
		account.EventSessionRevoked, account.EventUserSessionsRevoked, account.EventSessionsExpired,
		account.EventUserDisabled, account.EventUserDeleted, account.EventRoleChanged, account.EventRoleSynced,
	}
	for name, kind := range declaredEventKinds(t) {
		got, _ := accounts.EndsSessions(kind)
		if want := slices.Contains(closing, kind); got != want {
			t.Errorf("account.%s ends sessions = %v, want %v", name, got, want)
		}
	}
}

// closes records what the hooks asked to close.
type closes struct {
	sessions []string
	keys     []int64
	mu       sync.Mutex
}

func (c *closes) CloseSessions(ids []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sessions = append(c.sessions, ids...)
}

func (c *closes) CloseKeys(ids []int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.keys = append(c.keys, ids...)
}

func (c *closes) closed() (sessions []string, keys []int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.sessions), slices.Clone(c.keys)
}

// slowHandler takes delay over each auth line, as a slow log sink does, so a
// line written after its hook returned is still missing when it returns.
type slowHandler struct {
	slog.Handler
	delay time.Duration
}

func (h slowHandler) Handle(ctx context.Context, r slog.Record) error {
	if strings.HasPrefix(r.Message, "auth ") {
		time.Sleep(h.delay)
	}
	return h.Handler.Handle(ctx, r)
}

func (h slowHandler) WithAttrs(as []slog.Attr) slog.Handler {
	return slowHandler{Handler: h.Handler.WithAttrs(as), delay: h.delay}
}

func (h slowHandler) WithGroup(name string) slog.Handler {
	return slowHandler{Handler: h.Handler.WithGroup(name), delay: h.delay}
}

// warnCounter counts the WARN auth request lines as they are written.
type warnCounter struct {
	slog.Handler
	n *atomic.Int64
}

func (h warnCounter) Handle(ctx context.Context, r slog.Record) error {
	if r.Level == slog.LevelWarn && r.Message == "auth request" {
		h.n.Add(1)
	}
	return h.Handler.Handle(ctx, r)
}

func (h warnCounter) WithAttrs(as []slog.Attr) slog.Handler {
	return warnCounter{Handler: h.Handler.WithAttrs(as), n: h.n}
}

func (h warnCounter) WithGroup(name string) slog.Handler {
	return warnCounter{Handler: h.Handler.WithGroup(name), n: h.n}
}

func revoked(id string) account.Event {
	return account.Event{Kind: account.EventSessionRevoked, SessionIDs: []string{id}, UserID: 1}
}

func lines(logs, needle string) int {
	n := 0
	for l := range strings.Lines(logs) {
		if strings.Contains(l, needle) {
			n++
		}
	}
	return n
}

func grepLines(logs, needle string) string {
	var b strings.Builder
	for l := range strings.Lines(logs) {
		if strings.Contains(l, needle) {
			b.WriteString(l)
		}
	}
	return b.String()
}

// passwordRoute is the composition's mounted password sign-in route.
func passwordRoute(t *testing.T, c *composition) http.Handler {
	t.Helper()
	for _, rt := range c.auth.Routes() {
		if rt.Name == "authLoginPassword" {
			return rt.Handler
		}
	}
	t.Fatal("authLoginPassword is not mounted")
	return nil
}

// signIn posts the owner's sign-in over TLS, from another site when
// crossSite is set.
func signIn(h http.Handler, password string, crossSite bool) *httptest.ResponseRecorder {
	body := fmt.Sprintf(`{"username":"owner","password":%q}`, password)
	r := httptest.NewRequest(http.MethodPost, "https://seadex.example.com/api/v1/auth/login/password", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.TLS = &tls.ConnectionState{}
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if crossSite {
		r.Header.Set("Sec-Fetch-Site", "cross-site")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestAuthHooksWriteInline(t *testing.T) {
	t.Run("the routes and the service log and close before they return", func(t *testing.T) {
		rec := &closes{}
		c := composeWith(t, switchedOff(), composeConfig{
			handler: func(h slog.Handler) slog.Handler { return slowHandler{Handler: h, delay: 20 * time.Millisecond} },
			closers: []accounts.Closer{rec},
		})
		owner := c.setUp(t)
		if err := c.auth.Service().Logout(t.Context(), owner.SessionTokenHash()); err != nil {
			t.Fatalf("Logout: %v", err)
		}
		if sessions, _ := rec.closed(); !slices.Contains(sessions, owner.SessionID) {
			t.Error("Logout returned before its hook ended the session's stream")
		}
		route := passwordRoute(t, c)
		for _, tc := range []struct {
			name, password string
			crossSite      bool
			status         int
			want, none     []string
		}{
			{
				name: "a failed sign-in", password: "not the password", status: http.StatusUnauthorized,
				want: []string{`level=WARN msg="auth request" kind=login.failure`},
			},
			{
				// access audits no refusal made before a credential is read.
				name: "a refused cross-origin check", password: ownerPassword, crossSite: true, status: http.StatusForbidden,
				none: []string{`msg="auth request"`},
			},
			{
				name: "a sign-in", password: ownerPassword, status: http.StatusOK,
				want: []string{`level=INFO msg="auth request" kind=login.success`, `level=INFO msg="auth event" kind=signed_in`},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				before := c.logs.String()
				w := signIn(route, tc.password, tc.crossSite)
				if w.Code != tc.status {
					t.Fatalf("status = %d %s, want %d", w.Code, w.Body, tc.status)
				}
				logs := c.logs.String()[len(before):]
				for _, want := range tc.want {
					if n := lines(logs, want); n != 1 {
						t.Errorf("%d lines holding %q when the route answered, want 1:\n%s", n, want, logs)
					}
				}
				for _, want := range tc.none {
					if n := lines(logs, want); n != 0 {
						t.Errorf("%d lines holding %q when the route answered, want none:\n%s", n, want, logs)
					}
				}
			})
		}
	})

	t.Run("the owner's creation writes the seen mark in its own write, and shutdown waits for it", func(t *testing.T) {
		held, release := make(chan struct{}), make(chan struct{})
		var hold, unhold sync.Once
		c := composeWith(t, switchedOff(), composeConfig{seen: func(string) {
			hold.Do(func() {
				close(held)
				<-release
			})
		}})
		releaseOnce := func() { unhold.Do(func() { close(release) }) }
		t.Cleanup(releaseOnce)
		svc := c.auth.Service()
		token, err := svc.IssueSetupToken(t.Context(), account.OutOfBand("test"), 0)
		if err != nil {
			t.Fatalf("IssueSetupToken: %v", err)
		}
		setupDone := make(chan error, 1)
		go func() {
			_, err := svc.SetupWithPassword(context.WithoutCancel(t.Context()), secure,
				account.SetupPassword{Token: token, Username: "owner", Password: access.NewSecret(ownerPassword)})
			setupDone <- err
		}()
		select {
		case <-held:
		case <-time.After(10 * time.Second):
			t.Fatal("the seen mark's write never ran")
		}
		select {
		case err := <-setupDone:
			if err != nil {
				t.Fatalf("SetupWithPassword: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("setup waited for the seen mark's write")
		}
		shutdownDone := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Second)
			defer cancel()
			shutdownDone <- c.auth.Shutdown(ctx)
		}()
		returned := false
		select {
		case err := <-shutdownDone:
			returned = true
			t.Errorf("Shutdown returned (%v) while the seen mark's write was held", err)
		case <-time.After(200 * time.Millisecond):
		}
		releaseOnce()
		if !returned {
			if err := <-shutdownDone; err != nil {
				t.Fatalf("Shutdown: %v", err)
			}
		}
		u, found, err := c.store.UserByUsername(t.Context(), "owner")
		if err != nil || !found {
			t.Fatalf("the owner: found %t, %v", found, err)
		}
		want := markRow{UserID: accounts.UserKey(u.ID), At: store.MillisOf(u.CreatedAt)}
		if got := c.seenMarks(t); !slices.Equal(got, []markRow{want}) {
			t.Errorf("seen marks once Shutdown returned = %+v, want %+v", got, want)
		}
	})

	t.Run("an event after shutdown is logged and never panics", func(t *testing.T) {
		c := compose(t, defaultSecurity())
		onEvent, audit := accounts.HooksOf(c.auth)
		if err := c.auth.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
		onEvent(revoked("late"))
		audit(httptest.NewRequest(http.MethodGet, "/", nil), access.AuditEvent{Kind: "login.failure", Username: "late"})
		logs := c.logs.String()
		if n := lines(logs, `msg="auth event" kind=session_revoked`); n != 1 {
			t.Errorf("%d session_revoked lines after Shutdown, want 1", n)
		}
		if n := lines(logs, "kind=login.failure username=late"); n != 1 {
			t.Errorf("%d login.failure lines after Shutdown, want 1", n)
		}
	})

	t.Run("a burst of refused credentials loses no line", func(t *testing.T) {
		var warns atomic.Int64
		c := composeWith(t, defaultSecurity(), composeConfig{
			handler: func(h slog.Handler) slog.Handler { return warnCounter{Handler: h, n: &warns} },
		})
		_, audit := accounts.HooksOf(c.auth)
		r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/password", nil)
		const burst = 4097
		for i := range burst {
			audit(r, access.AuditEvent{Kind: "login.failure", Username: fmt.Sprintf("u%d", i), IP: "203.0.113.7", Reason: "invalid_credentials"})
			if got := warns.Load(); got != int64(i+1) {
				t.Fatalf("%d WARN auth request lines when refusal %d returned, want %d", got, i+1, i+1)
			}
		}
		logs := c.logs.String()
		if n := lines(logs, `level=WARN msg="auth request"`); n != burst {
			t.Errorf("%d WARN auth request lines, want %d", n, burst)
		}
		for _, u := range []string{"u0", "u4096"} {
			if n := lines(logs, "username="+u+" "); n != 1 {
				t.Errorf("refusal %s has %d lines, want 1", u, n)
			}
		}
	})
}

func TestAuthEventLines(t *testing.T) {
	rec := &closes{}
	c := composeWith(t, settings.DefaultOf[settings.Security](), composeConfig{closers: []accounts.Closer{rec}})
	onEvent, audit := accounts.HooksOf(c.auth)
	kinds := declaredEventKinds(t)
	for _, kind := range kinds {
		onEvent(account.Event{Kind: kind, SessionIDs: []string{"k-" + string(kind)}, KeyID: 7, UserID: 42})
	}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/password", nil)
	audit(r, access.AuditEvent{Kind: "login.failure", Username: "own\u202eer\nlevel=ERROR forged", IP: "192.0.2.7", Method: access.MethodPassword, Reason: "invalid_credentials"})
	audit(r, access.AuditEvent{Kind: "login.success", Success: true, Username: "owner", IP: "192.0.2.7", Method: access.MethodPassword})
	logs := c.logs.String()

	for name, kind := range kinds {
		line := grepLines(grepLines(logs, "kind="+string(kind)+" "), "user_id=42 ")
		if n := lines(line, "auth event"); n != 1 {
			t.Errorf("account.%s has %d lines, want 1", name, n)
			continue
		}
		want := "level=INFO"
		if kind == account.EventMethodLocked {
			want = "level=WARN"
		}
		if !strings.Contains(line, want) {
			t.Errorf("account.%s line %q, want %s", name, line, want)
		}
	}
	failure := grepLines(logs, "kind=login.failure")
	if n := lines(logs, "kind=login.failure"); n != 1 || !strings.Contains(failure, "level=WARN") || !strings.Contains(failure, "client=192.0.2.7") {
		t.Errorf("failed sign-in lines = %q, want one WARN naming the client", failure)
	}
	if !strings.Contains(failure, `username="own er level=ERROR forged"`) || lines(logs, "forged") != 1 {
		t.Errorf("the sentinel username reached the log unsanitised:\n%s", grepLines(logs, "forged"))
	}
	if l := grepLines(logs, "kind=login.success"); !strings.Contains(l, "level=INFO") {
		t.Errorf("sign-in line = %q, want INFO", l)
	}

	sessions, keys := rec.closed()
	for name, kind := range kinds {
		closes, _ := accounts.EndsSessions(kind)
		if got := slices.Contains(sessions, "k-"+string(kind)); got != closes {
			t.Errorf("account.%s closed its sessions = %v, want %v", name, got, closes)
		}
	}
	if !slices.Equal(keys, []int64{7}) {
		t.Errorf("closed keys = %v, want [7] from key_revoked alone", keys)
	}
}
