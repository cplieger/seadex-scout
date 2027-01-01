package server

import (
	"context"
	"crypto/tls"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accessdb"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/signin"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/triage"
)

// The rights the tests' keys have: what reads, what works on the findings
// too, and every one.
var (
	reading  = []string{access.RightView}
	working  = []string{access.RightView, signin.RightTriage}
	allOfThe = []string{access.RightView, signin.RightTriage, access.RightSettings, access.RightConnections, access.RightAPIKeys}
)

// credentials is the app's own sign-in over a store, with one owner in it.
type credentials struct {
	// hint is askHint, once, and only for a test that writes: an API takes long to build.
	hint   func() string
	people *signin.Service
	rows   *accessdb.Store
	owner  access.User
}

const ownerName = "anna@example.com"

func newCredentials(t testing.TB, st *store.Store) *credentials {
	t.Helper()
	db, err := st.People()
	if err != nil {
		t.Fatal(err)
	}
	people, err := signin.Open(t.Context(), &signin.Options{DB: db, Settings: signin.NewSettings(), Keys: sealed.NewEphemeral(), Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = people.Close(context.Background()) })
	c := &credentials{people: people, rows: accessdb.New(db)}
	// They came after all that the fixtures seed, so nothing reads as new.
	c.owner = access.User{CreatedAt: readsT0.Add(24 * time.Hour), UpdatedAt: readsT0, Username: ownerName, Owner: true, Enabled: true}
	c.save(t, func(tx account.Tx) error { return tx.CreateUser(t.Context(), &c.owner) })
	c.hint = sync.OnceValue(func() string { return c.askHint(t) })
	return c
}

func (c *credentials) save(t testing.TB, fn func(tx account.Tx) error) {
	t.Helper()
	if err := c.rows.Update(t.Context(), fn); err != nil {
		t.Fatal(err)
	}
}

// caller adds one credential to a request.
type caller func(*http.Request)

// newSession stores a session of the owner's signed in at signedIn and
// stepped up at steppedUp, and answers its caller and id. The caller's
// write also sends what the web UI sends with one, unless the request names
// its own: Sec-Fetch-Site same-origin, and in Account-Expect the Account-Hint
// of an answer before.
func (c *credentials) newSession(t testing.TB, signedIn, steppedUp time.Time) (caller, string) {
	t.Helper()
	signed, id := c.cookie(t, signedIn, steppedUp)
	return func(r *http.Request) {
		signed(r)
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "" && r.Header.Get("Origin") == "" {
			r.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		if _, set := r.Header["Account-Expect"]; !set {
			r.Header.Set("Account-Expect", c.hint())
		}
	}, id
}

// cookie stores a session of the owner's and answers what sends its cookie, and its id.
func (c *credentials) cookie(t testing.TB, signedIn, steppedUp time.Time) (caller, string) {
	t.Helper()
	token, hash := access.GenerateSessionToken()
	s := access.Session{
		CreatedAt: signedIn, LastActivity: time.Now(), AuthTime: signedIn, StepUpTime: steppedUp,
		ID: access.HexSHA256(token.Reveal())[:32], TokenHash: hash, AuthMethod: access.MethodPassword, UserID: c.owner.ID, MultiFactor: true,
	}
	c.save(t, func(tx account.Tx) error { return tx.CreateSession(t.Context(), &s) })
	cookie := c.people.Authenticator().Cookie()
	name := cookie.CookieName()
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: name, Value: token.Reveal()}) }, s.ID
}

// askHint is the Account-Hint the API answers a session of the owner's with.
func (c *credentials) askHint(t testing.TB) string {
	t.Helper()
	as, _ := c.cookie(t, time.Now(), time.Time{})
	cfg := &Config{People: c.people, Keys: sealed.NewEphemeral()}
	withSettings(t, cfg)
	api, _, err := newAPI(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	overTLS(r)
	as(r)
	w := httptest.NewRecorder()
	api.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Header().Get("Account-Hint") == "" {
		t.Fatalf("GET /api/auth/me = %d with Account-Hint %q", w.Code, w.Header().Get("Account-Hint"))
	}
	return w.Header().Get("Account-Hint")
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

// bearer stores a key of the owner's with rights, expiring at expires when
// set, and answers its caller and id.
func (c *credentials) bearer(t testing.TB, expires time.Time, rights ...string) (caller, int64) {
	t.Helper()
	return c.labelledKey(t, "key "+strings.Join(rights, " "), expires, rights...)
}

func (c *credentials) labelledKey(t testing.TB, label string, expires time.Time, rights ...string) (caller, int64) {
	t.Helper()
	g, err := access.GenerateAPIKey("seadex_scout_")
	if err != nil {
		t.Fatal(err)
	}
	k := access.Key{
		CreatedAt: time.Now().Add(-time.Hour), ExpiresAt: expires, KeyHash: g.Hash, KeyPrefix: g.DisplayPrefix, KeySuffix: g.DisplaySuffix,
		Label: label, Rights: rights, UserID: c.owner.ID,
	}
	c.save(t, func(tx account.Tx) error { return tx.CreateAPIKey(t.Context(), &k) })
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+g.Plaintext.Reveal()) }, k.ID
}

// ownerVisit is the owner for a mark a fixture stores.
func (c *credentials) ownerVisit() triage.Visitor {
	return triage.Visitor{ID: account.PersonID(c.owner.ID)}
}

// pastGate is r as a gate over api's table hands it on, for a test that asks
// the API with no gate before it.
func pastGate(t testing.TB, api *httpwire.API, r *http.Request) *http.Request {
	t.Helper()
	return r.WithContext(httpserver.WithTestAuthorityCovering(r.Context(), r.Host, api.Table().CredentialNames()))
}

// overTLS marks r as having arrived over TLS.
func overTLS(r *http.Request) {
	if r.TLS == nil {
		r.TLS = &tls.ConnectionState{}
	}
}

// withPorts gives cfg what both gates need, over a folder of the test's own.
func withPorts(t testing.TB, cfg *Config) {
	t.Helper()
	silent := slog.New(slog.DiscardHandler)
	if cfg.Trusted == nil {
		cfg.Trusted, _ = httpserver.NewTrustedProxies(context.Background(), nil, silent)
		// Its watch of the routes waits on a socket, which no synctest bubble bears.
		if err := cfg.Trusted.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if cfg.Certs == nil {
		aliases := make([]string, len(cfg.Hosts))
		for i, h := range cfg.Hosts {
			aliases[i] = "https://" + h
		}
		authorities, refused := httpserver.NewAuthorities(nil, aliases)
		if len(refused.Aliases) > 0 {
			t.Fatalf("refused names %v", refused.Aliases)
		}
		dir := t.TempDir()
		certs, err := httpserver.OpenCerts(context.Background(), httpserver.CertConfig{
			Dir: dir + "/tls", TrustBundleFile: dir + "/public/bundle.pem", FixedName: "seadex-scout.internal", Logger: silent,
		}, authorities)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Certs = certs
		t.Cleanup(func() { _ = certs.Close() })
	}
	if cfg.Keys == nil {
		cfg.Keys = sealed.NewEphemeral()
	}
}

// secure is what s's HTTPS port answers, and plainPort what its plain one
// does.
func secure(t testing.TB, s *Server) http.Handler {
	t.Helper()
	h, _, err := s.Handlers(29300)
	if err != nil {
		t.Fatal(err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		overTLS(r)
		h.ServeHTTP(w, r)
	})
}

func plainPort(t testing.TB, s *Server) http.Handler {
	t.Helper()
	_, h, err := s.Handlers(29300)
	if err != nil {
		t.Fatal(err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RemoteAddr == "192.0.2.1:1234" { // httptest's own, which is no address of a home network
			r.RemoteAddr = "192.168.1.20:40000"
		}
		h.ServeHTTP(w, r)
	})
}
