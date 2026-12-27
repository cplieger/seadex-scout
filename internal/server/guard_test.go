package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// The lattice's ranks: read < operate < admin.
const (
	readRank    = 1
	operateRank = 2
	adminRank   = 3
)

// TestEffective pins the mapping onto access: a session acts as admin;
// a key at the highest of read, operate and admin it holds, lowered to its
// owner's role; a key holding none of them, and anything that is not one of
// access's own sessions or keys, has no scope. A user-role owner caps a key
// at read, the least scope.
func TestEffective(t *testing.T) {
	type mint func(c *credentials, ctx context.Context) (access.Principal, error)
	session := func(c *credentials, ctx context.Context) (access.Principal, error) { return c.session(ctx) }
	key := func(scopes ...string) mint {
		return func(c *credentials, ctx context.Context) (access.Principal, error) { return c.key(ctx, scopes...) }
	}
	for _, tc := range []struct {
		mint mint
		name string
		role access.Role
		want int
	}{
		{name: "an admin owner's session", role: access.RoleAdmin, mint: session, want: adminRank},
		{name: "a read key", role: access.RoleAdmin, mint: key("read"), want: readRank},
		{name: "an operate key", role: access.RoleAdmin, mint: key("operate"), want: operateRank},
		{name: "an admin key", role: access.RoleAdmin, mint: key("admin"), want: adminRank},
		{name: "a key holding read and admin acts at admin", role: access.RoleAdmin, mint: key("read", "admin"), want: adminRank},
		{name: "a key holding an unknown scope and operate", role: access.RoleAdmin, mint: key("library:read", "operate"), want: operateRank},
		{name: "a key holding only an unknown scope", role: access.RoleAdmin, mint: key("library:read"), want: 0},
		{name: "a key holding no scope", role: access.RoleAdmin, mint: key(), want: 0},
		{name: "a user owner's admin key is lowered to read", role: access.RoleUser, mint: key("admin"), want: readRank},
		{name: "a user owner's operate key is lowered to read", role: access.RoleUser, mint: key("operate"), want: readRank},
		{name: "a user owner's read key", role: access.RoleUser, mint: key("read"), want: readRank},
		{name: "an unknown role's admin key has no scope", role: "auditor", mint: key("admin"), want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := newCredentials(t.Context(), tc.role)
			if err != nil {
				t.Fatal(err)
			}
			p, err := tc.mint(c, t.Context())
			if err != nil {
				t.Fatalf("authenticate: %v", err)
			}
			if got := effective(&p); got != tc.want {
				t.Errorf("effective = %d, want %d", got, tc.want)
			}
		})
	}
	t.Run("no principal has no scope", func(t *testing.T) {
		if got := effective(&access.Principal{}); got != 0 {
			t.Errorf("effective = %d, want none", got)
		}
	})
	t.Run("a principal built outside access has no scope", func(t *testing.T) {
		admin := &access.User{ID: 1, Role: access.RoleAdmin, Enabled: true}
		forged := access.Principal{User: admin, Method: access.MethodAPIKey, KeyID: 1, Scopes: []string{"admin"}}
		if got := effective(&forged); got != 0 {
			t.Errorf("effective = %d, want none", got)
		}
	})
}

// TestGuardRefusal calls the guard's mapping on each error class:
// access.ErrorFor's answer for every error it maps, and 503
// auth_unavailable, logged once at ERROR, for one it does not.
func TestGuardRefusal(t *testing.T) {
	stale := access.RequireRecentFullAuth(access.Principal{Secure: true}, time.Minute, time.Now())
	for _, tc := range []struct {
		err                  error
		name, code, reason   string
		status, errorRecords int
	}{
		{name: "a plain request", err: fmt.Errorf("verifier: %w", access.ErrHTTPSRequired), code: "auth_https_required", status: 403},
		{name: "a stale sign-in carries its reason", err: fmt.Errorf("check: %w", stale), code: "auth_recent_auth_required", reason: "full_sign_in", status: 403},
		{name: "a refused key", err: &access.InvalidCredentialError{Method: access.MethodAPIKey, Err: access.ErrInvalidAPIKey}, code: "auth_key_invalid", status: 401},
		{name: "a refused session", err: &access.InvalidCredentialError{Method: access.MethodPassword, Err: access.ErrAccountDisabled}, code: "auth_invalid_credentials", status: 401},
		{name: "no credential", err: access.ErrUnauthenticated, code: "auth_required", status: 401},
		{name: "an ended session", err: fmt.Errorf("%w: %w", access.ErrUnauthenticated, access.ErrSessionExpired), code: "auth_session_expired", status: 401},
		{name: "a store failure", err: fmt.Errorf("%w: %w", access.ErrAuthBackend, errors.New("disk")), code: "auth_unavailable", status: 503},
		{name: "an error access does not map", err: errors.New("a verifier's own error"), code: "auth_unavailable", status: 503, errorRecords: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log, rec := capture.New()
			g := &Guard{log: log}
			e := g.refusal(t.Context(), tc.err)
			if string(e.Code) != tc.code || e.Status != tc.status || e.Reason != tc.reason {
				t.Errorf("refusal = %d %s reason %q, want %d %s reason %q", e.Status, e.Code, e.Reason, tc.status, tc.code, tc.reason)
			}
			if tc.status == http.StatusServiceUnavailable && e.RetryAfter != 5*time.Second {
				t.Errorf("RetryAfter = %v, want 5s", e.RetryAfter)
			}
			errs := 0
			for _, r := range rec.Records() {
				if r.Level >= slog.LevelError {
					errs++
				}
			}
			if errs != tc.errorRecords {
				t.Errorf("%d ERROR records, want %d", errs, tc.errorRecords)
			}
		})
	}
}

// TestAccountHint: the hint is httpwire's 128-bit base64url form, the same
// for one account, and another for an account recreated with the same id.
func TestAccountHint(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)
	u := &access.User{ID: 7, CreatedAt: at}
	h := accountHint(u)
	if b, err := base64.RawURLEncoding.Strict().DecodeString(h); err != nil || len(b) != 16 || len(h) != 22 {
		t.Fatalf("hint %q, want 16 bytes of unpadded base64url", h)
	}
	if again := accountHint(&access.User{ID: 7, CreatedAt: at}); again != h {
		t.Errorf("the same account's hint = %q, then %q", h, again)
	}
	if other := accountHint(&access.User{ID: 7, CreatedAt: at.Add(time.Nanosecond)}); other == h {
		t.Errorf("a recreated account kept the hint %q", h)
	}
	if other := accountHint(&access.User{ID: 8, CreatedAt: at}); other == h {
		t.Errorf("another account has the hint %q", h)
	}
}

// guardSeen is what a guard-test row answers: who it ran as, and access's
// principal as the handlers read it.
type guardSeen struct {
	Credential string `json:"credential"`
	SessionID  string `json:"session_id"`
	User       string `json:"user"`
	KeyID      int64  `json:"key_id"`
}

type guardNoBody = httpwire.Call[httpwire.None, httpwire.None, httpwire.None, httpwire.None]

func seenRow(ctx context.Context, _ guardNoBody) (guardSeen, error) {
	ap := principalFrom(ctx)
	return guardSeen{Credential: httpwire.PrincipalOf(ctx).Credential(), SessionID: ap.SessionID, User: userIDOf(ctx), KeyID: ap.KeyID}, nil
}

// retargetRow is a row deciding its person-only action through g.
func retargetRow(g *Guard) httpwire.Handler[httpwire.None, httpwire.None, httpwire.None, httpwire.None, guardSeen] {
	return func(ctx context.Context, _ guardNoBody) (guardSeen, error) {
		if err := g.requirePerson(ctx, wirespec.PersonSecretRetarget); err != nil {
			return guardSeen{}, err
		}
		return seenRow(ctx, guardNoBody{})
	}
}

type unlimited struct{}

func (unlimited) Take(string) (time.Duration, bool) { return 0, true }

// guardRig is an API of rows of each class, scope and step-up the guard
// decides, over c's authenticator, with the audit events it was handed.
type guardRig struct {
	api    *httpwire.API
	c      *credentials
	table  *httpwire.Table
	audits []access.AuditEvent
}

func newGuardRig(t *testing.T) *guardRig {
	t.Helper()
	c, err := newCredentials(t.Context(), access.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	rig := &guardRig{c: c}
	cookie := c.auth.Cookie()
	g := &Guard{
		auth: c.auth, log: slog.New(slog.DiscardHandler), now: time.Now, recentAuth: 10 * time.Minute,
		audit: func(e *access.AuditEvent) { rig.audits = append(rig.audits, *e) },
	}
	both := []string{wirespec.SchemeSession, wirespec.SchemeAPIKey}
	seen := func(name, method, path string, a httpwire.Access) httpwire.Endpoint {
		return httpwire.Endpoint{Name: name, Method: method, Path: path, Access: a, Response: reflectSeen, Summary: name, Description: name + "."}
	}
	retarget := seen("t.retarget", http.MethodPut, "/retarget", httpwire.Access{Class: httpwire.Scoped, Scope: wirespec.ScopeAdmin, Schemes: both})
	retarget.PersonActions = []string{wirespec.PersonSecretRetarget}
	table := &httpwire.Table{
		Catalog: wirespec.Catalog, Prefix: "/t",
		Areas: []httpwire.Area{{Name: "t", Description: "The guard's test rows."}},
		Schemes: []httpwire.Scheme{
			{Name: wirespec.SchemeSession, Kind: httpwire.SchemeAPIKeyCookie, Param: cookie.CookieName()},
			{Name: wirespec.SchemeAPIKey, Kind: httpwire.SchemeBearer},
		},
		Endpoints: []httpwire.Endpoint{
			seen("t.public", http.MethodGet, "/public", httpwire.Access{Class: httpwire.Public}),
			seen("t.read", http.MethodGet, "/read", httpwire.Access{Class: httpwire.Scoped, Scope: wirespec.ScopeRead, Schemes: both}),
			seen("t.operate", http.MethodGet, "/operate", httpwire.Access{Class: httpwire.Scoped, Scope: wirespec.ScopeOperate, Schemes: both}),
			seen("t.admin", http.MethodGet, "/admin", httpwire.Access{Class: httpwire.Scoped, Scope: wirespec.ScopeAdmin, Schemes: both}),
			seen("t.readstep", http.MethodGet, "/readstep", httpwire.Access{Class: httpwire.Scoped, Scope: wirespec.ScopeRead, RecentAuth: true, Schemes: both}),
			seen("t.library", http.MethodGet, "/library", httpwire.Access{Class: httpwire.Scoped, Scope: "library_read", Schemes: both}),
			seen("t.signedin", http.MethodGet, "/signedin", httpwire.Access{Class: httpwire.Session, Schemes: []string{wirespec.SchemeSession}}),
			seen("t.signedinstep", http.MethodGet, "/signedinstep", httpwire.Access{Class: httpwire.Session, RecentAuth: true, Schemes: []string{wirespec.SchemeSession}}),
			seen("t.personany", http.MethodGet, "/personany", httpwire.Access{Class: httpwire.Session, PersonOnly: true, Schemes: []string{wirespec.SchemeSession}}),
			seen("t.person", http.MethodGet, "/person", httpwire.Access{
				Class: httpwire.Session, PersonOnly: true, RecentAuth: true, Schemes: []string{wirespec.SchemeSession},
			}),
			retarget,
		},
	}
	bs := []httpwire.Binding{
		httpwire.Bind("t.public", seenRow), httpwire.Bind("t.read", seenRow), httpwire.Bind("t.operate", seenRow), httpwire.Bind("t.admin", seenRow),
		httpwire.Bind("t.readstep", seenRow), httpwire.Bind("t.library", seenRow), httpwire.Bind("t.signedin", seenRow),
		httpwire.Bind("t.signedinstep", seenRow), httpwire.Bind("t.personany", seenRow),
		httpwire.Bind("t.person", seenRow), httpwire.Bind("t.retarget", retargetRow(g)),
	}
	rig.table = table
	rig.api, err = httpwire.New(table, bs,
		httpwire.WithGuard(g), httpwire.WithCursorOwner(cursorOwner), httpwire.WithKeyRate(unlimited{}), httpwire.WithSchema([]byte("{}")),
		httpwire.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return rig
}

var reflectSeen = reflect.TypeFor[guardSeen]()

func (rig *guardRig) serve(t *testing.T, method, path string, c caller, hdr http.Header) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, "https://scout.example/t"+path, http.NoBody)
	if c != nil {
		c(r)
	}
	maps.Copy(r.Header, hdr)
	w := httptest.NewRecorder()
	rig.api.ServeHTTP(w, r)
	return w
}

type guardBody struct {
	Code       string `json:"code"`
	Reason     string `json:"reason"`
	Credential string `json:"credential"`
}

func bodyOf(t *testing.T, w *httptest.ResponseRecorder) guardBody {
	t.Helper()
	var b guardBody
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
		t.Fatalf("body %q: %v", w.Body, err)
	}
	return b
}

// TestGuardAdmit serves each class's row as each caller and checks the
// answer, its challenge and the audit event handed over: one per refusal of
// a presented credential, none otherwise.
func TestGuardAdmit(t *testing.T) {
	rig := newGuardRig(t)
	now := time.Now()
	session := rig.c.sessionCaller(t, now, time.Time{})
	stale := rig.c.sessionCaller(t, now.Add(-time.Hour), time.Time{})
	read, readID := rig.c.bearer(t, time.Time{}, "read")
	admin, adminID := rig.c.bearer(t, time.Time{}, "admin")
	expired, expiredID := rig.c.bearer(t, now.Add(-time.Minute), "admin")
	unknown := caller(func(r *http.Request) { r.Header.Set("Authorization", "Bearer sxk_unknown") })
	sessionCred := "session:"
	for _, tc := range []struct {
		c                        caller
		name, path, code, reason string
		credential, challenge    string
		auditKind, auditReason   string
		status                   int
		auditKey                 int64
	}{
		{name: "anyone on a public row runs anonymous", path: "/public", c: admin, status: 200},
		{name: "no credential", path: "/read", status: 401, code: "auth_required", challenge: `Bearer realm="access"`},
		{name: "a session on a read row", path: "/read", c: session, status: 200, credential: sessionCred},
		{name: "a session on an admin row", path: "/admin", c: session, status: 200, credential: sessionCred},
		{name: "a read key on a read row", path: "/read", c: read, status: 200, credential: "key:" + strconv.FormatInt(readID, 10)},
		{
			name: "a read key on an admin row", path: "/admin", c: read, status: 403, code: "auth_scope_required",
			challenge: `Bearer realm="access", error="insufficient_scope", scope="admin"`, auditKind: "gate.forbidden", auditReason: "scope_required", auditKey: readID,
		},
		{
			name: "an admin key on a person row", path: "/person", c: admin, status: 403, code: "person_required",
			auditKind: "gate.forbidden", auditReason: "person_required", auditKey: adminID,
		},
		{name: "a recent session on a person row", path: "/person", c: session, status: 200, credential: sessionCred},
		{
			name: "a stale session on a person row", path: "/person", c: stale, status: 403, code: "auth_recent_auth_required",
			auditKind: "gate.forbidden", auditReason: "recent_auth_required",
		},
		{
			name: "an unknown key", path: "/read", c: unknown, status: 401, code: "auth_key_invalid",
			challenge: `Bearer realm="access", error="invalid_token"`, auditKind: "gate.failure", auditReason: "key_invalid",
		},
		{
			name: "an expired key names its id", path: "/read", c: expired, status: 401, code: "auth_key_invalid",
			challenge: `Bearer realm="access", error="invalid_token"`, auditKind: "gate.failure", auditReason: "key_invalid", auditKey: expiredID,
		},
		{
			name: "a session cookie with a key", path: "/read", c: func(r *http.Request) { session(r); read(r) },
			status: 400, code: "auth_bad_request", reason: "mixed_credentials",
			challenge: `Bearer realm="access", error="invalid_request"`, auditKind: "gate.failure", auditReason: "bad_request",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig.audits = nil
			w := rig.serve(t, http.MethodGet, tc.path, tc.c, nil)
			b := bodyOf(t, w)
			if w.Code != tc.status || b.Code != tc.code || b.Reason != tc.reason {
				t.Fatalf("= %d %s, want %d %s reason %q", w.Code, w.Body, tc.status, tc.code, tc.reason)
			}
			if !strings.HasPrefix(b.Credential, tc.credential) || (tc.credential == "" && b.Credential != "") {
				t.Errorf("ran as %q, want %q", b.Credential, tc.credential)
			}
			if got := w.Header().Get("WWW-Authenticate"); got != tc.challenge {
				t.Errorf("WWW-Authenticate = %q, want %q", got, tc.challenge)
			}
			checkGuardAudit(t, rig.audits, tc.auditKind, tc.auditReason, tc.auditKey)
		})
	}
	t.Run("a session's answer names its account", func(t *testing.T) {
		w := rig.serve(t, http.MethodGet, "/read", session, nil)
		if got, want := w.Header().Get("Account-Hint"), strconv.Quote(accountHint(&rig.c.owner)); got != want {
			t.Errorf("Account-Hint = %q, want %q", got, want)
		}
	})
}

func checkGuardAudit(t *testing.T, audits []access.AuditEvent, kind, reason string, keyID int64) {
	t.Helper()
	if kind == "" {
		if len(audits) != 0 {
			t.Errorf("audit events %+v, want none", audits)
		}
		return
	}
	if len(audits) != 1 {
		t.Fatalf("audit events %+v, want one", audits)
	}
	a := audits[0]
	if a.Kind != kind || a.Reason != reason || a.KeyID != keyID || a.Success {
		t.Errorf("audit event %+v, want kind %s reason %s key %d", a, kind, reason, keyID)
	}
	if a.IP == "" {
		t.Errorf("audit event %+v names no client address", a)
	}
}

// TestGuardPerson: a person-only action asks a session for a recent full
// sign-in, so a code step-up alone is refused full_sign_in, and refuses a
// key person_required with the action as its reason.
func TestGuardPerson(t *testing.T) {
	rig := newGuardRig(t)
	now := time.Now()
	expect := http.Header{"Sec-Fetch-Site": {"same-origin"}, "Account-Expect": {strconv.Quote(accountHint(&rig.c.owner))}}
	t.Run("a recent full sign-in", func(t *testing.T) {
		rig.audits = nil
		w := rig.serve(t, http.MethodPut, "/retarget", rig.c.sessionCaller(t, now, time.Time{}), expect)
		if w.Code != http.StatusOK {
			t.Fatalf("= %d %s, want 200", w.Code, w.Body)
		}
		checkGuardAudit(t, rig.audits, "", "", 0)
	})
	t.Run("a code step-up alone", func(t *testing.T) {
		rig.audits = nil
		w := rig.serve(t, http.MethodPut, "/retarget", rig.c.sessionCaller(t, now.Add(-time.Hour), now), expect)
		if b := bodyOf(t, w); w.Code != http.StatusForbidden || b.Code != "auth_recent_auth_required" || b.Reason != "full_sign_in" {
			t.Fatalf("= %d %s, want 403 auth_recent_auth_required full_sign_in", w.Code, w.Body)
		}
		checkGuardAudit(t, rig.audits, "gate.forbidden", "recent_auth_required", 0)
	})
	t.Run("an admin key", func(t *testing.T) {
		key, keyID := rig.c.bearer(t, time.Time{}, "admin")
		rig.audits = nil
		w := rig.serve(t, http.MethodPut, "/retarget", key, http.Header{"Sec-Fetch-Site": {"same-origin"}})
		if b := bodyOf(t, w); w.Code != http.StatusForbidden || b.Code != "person_required" || b.Reason != wirespec.PersonSecretRetarget {
			t.Fatalf("= %d %s, want 403 person_required %s", w.Code, w.Body, wirespec.PersonSecretRetarget)
		}
		checkGuardAudit(t, rig.audits, "gate.forbidden", "person_required", keyID)
	})
}

// TestGuardShape: a principal's shape is its kind and every scope its rank
// on the lattice passes, so a session and an admin key hold all three, a
// user-role owner's admin key only read, and a key of no known scope none.
func TestGuardShape(t *testing.T) {
	all := []string{wirespec.ScopeAdmin, wirespec.ScopeOperate, wirespec.ScopeRead}
	type mint func(c *credentials, ctx context.Context) (access.Principal, error)
	key := func(scopes ...string) mint {
		return func(c *credentials, ctx context.Context) (access.Principal, error) { return c.key(ctx, scopes...) }
	}
	for _, tc := range []struct {
		mint mint
		name string
		role access.Role
		want httpwire.Shape
	}{
		{name: "a session", role: access.RoleAdmin, mint: (*credentials).session, want: httpwire.Shape{Principal: httpwire.ShapeSession, Scopes: all}},
		{name: "a read key", role: access.RoleAdmin, mint: key("read"), want: httpwire.Shape{Principal: httpwire.ShapeKey, Scopes: []string{"read"}}},
		{name: "an operate key", role: access.RoleAdmin, mint: key("operate"), want: httpwire.Shape{Principal: httpwire.ShapeKey, Scopes: []string{"operate", "read"}}},
		{name: "an admin key", role: access.RoleAdmin, mint: key("admin"), want: httpwire.Shape{Principal: httpwire.ShapeKey, Scopes: all}},
		{name: "a user owner's admin key", role: access.RoleUser, mint: key("admin"), want: httpwire.Shape{Principal: httpwire.ShapeKey, Scopes: []string{"read"}}},
		{name: "a key of no known scope", role: access.RoleAdmin, mint: key("library:read"), want: httpwire.Shape{Principal: httpwire.ShapeKey}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := newCredentials(t.Context(), tc.role)
			if err != nil {
				t.Fatal(err)
			}
			ap, err := tc.mint(c, t.Context())
			if err != nil {
				t.Fatalf("authenticate: %v", err)
			}
			p, _, ok := principalOf(&ap)
			if !ok {
				t.Fatal("principalOf refused an authenticated principal")
			}
			got := (&Guard{}).Shape(p)
			if got.Principal != tc.want.Principal || !slices.Equal(got.Scopes, tc.want.Scopes) {
				t.Errorf("Shape = %+v, want %+v", got, tc.want)
			}
			// wirespec.GuardCodes lists ClassRule's codes over PrincipalShapes, so a
			// shape outside them could be refused a code its row does not declare.
			if !slices.ContainsFunc(wirespec.PrincipalShapes(), sameShape(got)) {
				t.Errorf("Shape %+v is not among wirespec.PrincipalShapes", got)
			}
		})
	}
	t.Run("anonymous", func(t *testing.T) {
		if got := (&Guard{}).Shape(httpwire.Anonymous()); got.Principal != httpwire.ShapeAnonymous || len(got.Scopes) != 0 {
			t.Errorf("Shape = %+v, want anonymous with no scope", got)
		}
	})
}

// TestGuardAdmitsMatchesAdmit serves each Scoped and Session row of the rig
// to each kind of caller through the bound API and checks the status, the
// refusal code and, on a 200, that the row answered as the caller. A refusal
// the row's Codes did not declare would answer internal_not_run, so the grid
// also proves each class refusal is in the row's union. For a caller with no
// recent sign-in, Admit admits exactly when Admits, the access matrix's
// decision, does.
func TestGuardAdmitsMatchesAdmit(t *testing.T) {
	rig := newGuardRig(t)
	now := time.Now()
	rows := []string{"read", "operate", "admin", "readstep", "library", "signedin", "signedinstep", "personany", "person"}
	const (
		none   = "auth_required"
		scope  = "auth_scope_required"
		person = "person_required"
		recent = "auth_recent_auth_required"
	)
	key := func(scopes ...string) caller {
		c, _ := rig.c.bearer(t, time.Time{}, scopes...)
		return c
	}
	for _, tc := range []struct {
		c      caller
		name   string
		want   []string
		recent bool
	}{
		{name: "no credential", want: []string{none, none, none, none, none, none, none, none, none}},
		{name: "a session signed in now", c: rig.c.sessionCaller(t, now, time.Time{}), want: []string{"", "", "", "", "", "", "", "", ""}, recent: true},
		{name: "a session stepped up now", c: rig.c.sessionCaller(t, now.Add(-time.Hour), now), want: []string{"", "", "", "", "", "", "", "", ""}, recent: true},
		{name: "a stale session", c: rig.c.sessionCaller(t, now.Add(-time.Hour), time.Time{}), want: []string{"", "", "", recent, "", "", recent, "", recent}},
		{name: "a read key", c: key("read"), want: []string{"", scope, scope, recent, scope, person, person, person, person}},
		{name: "an operate key", c: key("operate"), want: []string{"", "", scope, recent, scope, person, person, person, person}},
		{name: "an admin key", c: key("admin"), want: []string{"", "", "", recent, scope, person, person, person, person}},
		{name: "a key of a scope no rank names", c: key("library_read"), want: []string{scope, scope, scope, scope, scope, person, person, person, person}},
	} {
		shape := callerShape(t, rig, tc.c)
		for i, row := range rows {
			t.Run(tc.name+" on the "+row+" row", func(t *testing.T) {
				w := rig.serve(t, http.MethodGet, "/"+row, tc.c, nil)
				b := bodyOf(t, w)
				wantStatus := http.StatusForbidden
				switch tc.want[i] {
				case "":
					wantStatus = http.StatusOK
				case none:
					wantStatus = http.StatusUnauthorized
				}
				if w.Code != wantStatus || b.Code != tc.want[i] || (b.Credential != "") != (tc.want[i] == "") {
					t.Fatalf("= %d %s, want %d %q", w.Code, w.Body, wantStatus, tc.want[i])
				}
				if a := rowAccess(t, rig, "/"+row); !tc.recent && (&Guard{}).Admits(shape, a) != (tc.want[i] == "") {
					t.Errorf("Admits = %t, but Admit answered %q", tc.want[i] != "", tc.want[i])
				}
			})
		}
	}
}

func callerShape(t *testing.T, rig *guardRig, c caller) httpwire.Shape {
	t.Helper()
	if c == nil {
		return (&Guard{}).Shape(httpwire.Anonymous())
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://scout.example/t/read", http.NoBody)
	c(r)
	ap, err := rig.c.auth.Authenticate(r)
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	p, _, ok := principalOf(&ap)
	if !ok {
		t.Fatal("principalOf refused an authenticated principal")
	}
	return (&Guard{}).Shape(p)
}

func rowAccess(t *testing.T, rig *guardRig, path string) httpwire.Access {
	t.Helper()
	for _, ep := range rig.table.Endpoints {
		if ep.Path == path {
			return ep.Access
		}
	}
	t.Fatalf("no row at %s", path)
	return httpwire.Access{}
}

// sameShape matches a shape equal to s.
func sameShape(s httpwire.Shape) func(httpwire.Shape) bool {
	return func(o httpwire.Shape) bool { return o.Principal == s.Principal && slices.Equal(o.Scopes, s.Scopes) }
}

// TestGuardShapes: Shapes are exactly anonymous and the shapes of
// wirespec.PrincipalShapes that some non-public product row admits, so a
// shape added to the lattice reaches both lists.
func TestGuardShapes(t *testing.T) {
	all := []string{wirespec.ScopeAdmin, wirespec.ScopeOperate, wirespec.ScopeRead}
	anonymous := httpwire.Shape{Principal: httpwire.ShapeAnonymous}
	want := []httpwire.Shape{
		anonymous,
		{Principal: httpwire.ShapeKey, Scopes: []string{wirespec.ScopeRead}},
		{Principal: httpwire.ShapeKey, Scopes: []string{wirespec.ScopeOperate, wirespec.ScopeRead}},
		{Principal: httpwire.ShapeKey, Scopes: all},
		{Principal: httpwire.ShapeSession, Scopes: all},
	}
	g := &Guard{}
	got := g.Shapes()
	if !slices.EqualFunc(got, want, func(a, b httpwire.Shape) bool { return sameShape(a)(b) }) {
		t.Errorf("Shapes = %+v, want %+v", got, want)
	}
	rows := wirespec.Product().Endpoints
	for _, s := range wirespec.PrincipalShapes() {
		admitted := false
		for i := range rows {
			admitted = admitted || rows[i].Access.Class != httpwire.Public && g.Admits(s, rows[i].Access)
		}
		if listed := slices.ContainsFunc(got, sameShape(s)); admitted != listed {
			t.Errorf("shape %+v: admitted on a non-public product row %t, in Shapes %t", s, admitted, listed)
		}
	}
}

// TestGuardAdmits: Admits answers Admit's class decision for a shape, and
// false on every row only a step-up passes.
func TestGuardAdmits(t *testing.T) {
	g := &Guard{}
	session := httpwire.Shape{Principal: httpwire.ShapeSession, Scopes: []string{wirespec.ScopeAdmin, wirespec.ScopeOperate, wirespec.ScopeRead}}
	readKey := httpwire.Shape{Principal: httpwire.ShapeKey, Scopes: []string{wirespec.ScopeRead}}
	adminKey := httpwire.Shape{Principal: httpwire.ShapeKey, Scopes: session.Scopes}
	anonymous := httpwire.Shape{Principal: httpwire.ShapeAnonymous}
	both := []string{wirespec.SchemeSession, wirespec.SchemeAPIKey}
	public := httpwire.Access{Class: httpwire.Public}
	read := httpwire.Access{Class: httpwire.Scoped, Scope: wirespec.ScopeRead, Schemes: both}
	admin := httpwire.Access{Class: httpwire.Scoped, Scope: wirespec.ScopeAdmin, Schemes: both}
	person := httpwire.Access{Class: httpwire.Session, PersonOnly: true, RecentAuth: true, Schemes: []string{wirespec.SchemeSession}}
	signedIn := httpwire.Access{Class: httpwire.Session, Schemes: []string{wirespec.SchemeSession}}
	for _, tc := range []struct {
		name   string
		shape  httpwire.Shape
		access httpwire.Access
		want   bool
	}{
		{name: "anyone on a public row", shape: anonymous, access: public, want: true},
		{name: "anonymous on a read row", shape: anonymous, access: read},
		{name: "a session on an admin row", shape: session, access: admin, want: true},
		{name: "a read key on a read row", shape: readKey, access: read, want: true},
		{name: "a read key on an admin row", shape: readKey, access: admin},
		{name: "an admin key on an admin row", shape: adminKey, access: admin, want: true},
		{name: "a session on a step-up row", shape: session, access: person},
		{name: "an admin key on a person row", shape: adminKey, access: person},
		{name: "a session on a signed-in row", shape: session, access: signedIn, want: true},
		{name: "an admin key on a signed-in row", shape: adminKey, access: signedIn},
	} {
		if got := g.Admits(tc.shape, tc.access); got != tc.want {
			t.Errorf("%s: Admits = %t, want %t", tc.name, got, tc.want)
		}
	}
}
