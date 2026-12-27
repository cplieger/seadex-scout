package server

import (
	"context"
	"crypto/tls"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesstest"
	"github.com/cplieger/seadex-scout/internal/accounts"
)

// credentials mints principals and credentials through access's own store
// and verifiers, because a principal built by hand passes neither IsSession
// nor IsAPIKey, and the guard admits a request only by what it carries.
type credentials struct {
	store *accesstest.MemStore
	auth  *access.Authenticator
	owner access.User

	mu     sync.Mutex
	audits []access.AuditEvent
}

// testRecentAuth is the window the test account side counts a sign-in as
// recent in.
const testRecentAuth = 10 * time.Minute

func newCredentials(ctx context.Context, role access.Role) (*credentials, error) {
	st := accesstest.NewMemStore()
	now := time.Now()
	owner := access.User{CreatedAt: now, UpdatedAt: now, Username: "owner", Role: role, Enabled: true}
	if err := st.CreateInitialUser(ctx, &owner); err != nil {
		return nil, err
	}
	a, err := access.New(st, access.Config{Cookie: access.CookieConfig{Name: "ssc_session"}})
	if err != nil {
		return nil, err
	}
	return &credentials{store: st, auth: a, owner: owner}, nil
}

// mustCredentials is newCredentials for an admin owner, failing t.
func mustCredentials(t testing.TB) *credentials {
	t.Helper()
	c, err := newCredentials(t.Context(), access.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// tree is the account side over c: access's descriptors, each answered by a
// handler naming its route, and c's authenticator, whose refusals the guard
// hands to c's audit list.
func (c *credentials) tree() *AuthTree {
	t := fixtureAuthTree(AuthErrorWriter(slog.New(slog.DiscardHandler)))
	t.Authenticator, t.Audit, t.RecentAuth = c.auth, c.record, testRecentAuth
	return t
}

func (c *credentials) record(e *access.AuditEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.audits = append(c.audits, *e)
}

// takeAudits answers the audit events handed over since the last call.
func (c *credentials) takeAudits() []access.AuditEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.audits
	c.audits = nil
	return out
}

// session is a new browser session of the owner's.
func (c *credentials) session(ctx context.Context) (access.Principal, error) {
	token, hash := access.GenerateSessionToken()
	now := time.Now()
	s := access.Session{
		CreatedAt: now, LastActivity: now, AuthTime: now, ID: access.HexSHA256(token.Reveal())[:32],
		TokenHash: hash, AuthMethod: access.MethodPassword, UserID: c.owner.ID, MultiFactor: true,
	}
	if err := c.store.CreateSession(ctx, &s); err != nil {
		return access.Principal{}, err
	}
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://scout.example/api/v1/bootstrap", http.NoBody)
	cookie := c.auth.Cookie()
	r.AddCookie(&http.Cookie{Name: cookie.CookieName(), Value: token.Reveal()})
	return c.auth.Authenticate(r)
}

// key is a new API key of the owner's holding scopes.
func (c *credentials) key(ctx context.Context, scopes ...string) (access.Principal, error) {
	return c.labelledKey(ctx, "script", scopes...)
}

// labelledKey is key with label as its name.
func (c *credentials) labelledKey(ctx context.Context, label string, scopes ...string) (access.Principal, error) {
	g, err := access.GenerateAPIKey("sxk_")
	if err != nil {
		return access.Principal{}, err
	}
	k := access.Key{
		CreatedAt: time.Now(), KeyHash: g.Hash, KeyPrefix: g.DisplayPrefix, KeySuffix: g.DisplaySuffix,
		Label: label, Scopes: scopes, UserID: c.owner.ID,
	}
	if err := c.store.CreateAPIKey(ctx, &k); err != nil {
		return access.Principal{}, err
	}
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "https://scout.example/api/v1/bootstrap", http.NoBody)
	r.Header.Set("Authorization", "Bearer "+g.Plaintext.Reveal())
	return c.auth.Authenticate(r)
}

// caller adds one credential to a request.
type caller func(*http.Request)

// newSession stores a session of the owner's signed in at signedIn and
// stepped up at steppedUp, and answers its caller and id. The caller's
// write also sends what the web UI sends with one, unless the request names
// its own: Sec-Fetch-Site same-origin and the account's Account-Expect.
func (c *credentials) newSession(t testing.TB, signedIn, steppedUp time.Time) (caller, string) {
	t.Helper()
	token, hash := access.GenerateSessionToken()
	s := access.Session{
		CreatedAt: signedIn, LastActivity: time.Now(), AuthTime: signedIn, StepUpTime: steppedUp,
		ID: access.HexSHA256(token.Reveal())[:32], TokenHash: hash, AuthMethod: access.MethodPassword, UserID: c.owner.ID, MultiFactor: true,
	}
	if err := c.store.CreateSession(t.Context(), &s); err != nil {
		t.Fatal(err)
	}
	cookie := c.auth.Cookie()
	name, expect := cookie.CookieName(), strconv.Quote(accountHint(&c.owner))
	return func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: name, Value: token.Reveal()})
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "" && r.Header.Get("Origin") == "" {
			r.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		if _, set := r.Header["Account-Expect"]; !set {
			r.Header.Set("Account-Expect", expect)
		}
	}, s.ID
}

// sessionCaller is newSession's caller.
func (c *credentials) sessionCaller(t testing.TB, signedIn, steppedUp time.Time) caller {
	t.Helper()
	call, _ := c.newSession(t, signedIn, steppedUp)
	return call
}

// ownerCaller is a session of the owner's signed in now.
func (c *credentials) ownerCaller(t testing.TB) caller {
	t.Helper()
	return c.sessionCaller(t, time.Now(), time.Time{})
}

// bearer stores a key of the owner's holding scopes, expiring at expires
// when set, and answers its caller and id.
func (c *credentials) bearer(t testing.TB, expires time.Time, scopes ...string) (caller, int64) {
	t.Helper()
	g, err := access.GenerateAPIKey("sxk_")
	if err != nil {
		t.Fatal(err)
	}
	k := access.Key{
		CreatedAt: time.Now().Add(-time.Hour), ExpiresAt: expires, KeyHash: g.Hash, KeyPrefix: g.DisplayPrefix, KeySuffix: g.DisplaySuffix,
		Label: "key " + strings.Join(scopes, " "), Scopes: scopes, UserID: c.owner.ID,
	}
	if err := c.store.CreateAPIKey(t.Context(), &k); err != nil {
		t.Fatal(err)
	}
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+g.Plaintext.Reveal()) }, k.ID
}

// overTLS marks r as having arrived over TLS, as the shipped client's
// requests do behind an HTTPS public URL, so a session cookie is not
// refused auth_https_required.
func overTLS(r *http.Request) {
	if r.TLS == nil {
		r.TLS = &tls.ConnectionState{}
	}
}

// ownerKey is the owner's key of their own rows; every test store's first
// account is id 1.
func ownerKey() string { return accounts.UserKey(1) }
