package main

import (
	"bytes"
	"cmp"
	"encoding/base32"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accessdb"
	"github.com/cplieger/access/account"
	"github.com/cplieger/access/totp"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/server/porttest"
	"github.com/cplieger/seadex-scout/internal/signin"
)

// harnessOwner is the owner's user name.
const harnessOwner = "anna@example.com"

// The rights of the tests' keys: what reads, what works on the findings too,
// and every one.
var (
	reading  = []string{access.RightView}
	working  = []string{access.RightView, signin.RightTriage}
	allOfThe = []string{access.RightView, signin.RightTriage, access.RightSettings, access.RightConnections, access.RightAPIKeys}
)

// The addresses the tests' requests name: the HTTPS port, the plain one, and
// a machine of the home network that asks them.
const (
	secureURL = "https://192.0.2.10:29300"
	plainURL  = "http://192.0.2.10:29302"
	homePeer  = "192.168.1.20:40000"
)

// peopleRows are the rows of the open people's file.
func (p *passHarness) peopleRows(t harnessT) *accessdb.Store {
	t.Helper()
	db, err := p.c.db.db.People()
	if err != nil {
		t.Fatalf("the people's file: %v", err)
	}
	return accessdb.New(db)
}

func (p *passHarness) savePeople(t harnessT, fn func(tx account.Tx) error) {
	t.Helper()
	if err := p.peopleRows(t).Update(t.Context(), fn); err != nil {
		t.Fatalf("writing the people's file: %v", err)
	}
}

// owner is the owner's account, stored on the first call as one who came
// after everything the fixtures seed.
func (p *passHarness) owner(t harnessT) *access.User {
	t.Helper()
	if p.ownerUser == nil {
		u := access.User{CreatedAt: p.clock.now(), UpdatedAt: p.clock.now(), Username: harnessOwner, Owner: true, Enabled: true}
		p.savePeople(t, func(tx account.Tx) error { return tx.CreateUser(t.Context(), &u) })
		p.ownerUser = &u
	}
	return p.ownerUser
}

// credential is what a request carries to be a principal: a session
// cookie's value or an API key.
type credential struct {
	session access.Secret
	key     access.Secret
	// hash is the session's token hash, zero for a key.
	hash access.Hash
	// id is the stored session's or key's.
	id    string
	keyID int64
}

func (c *credential) presented() bool { return c.session.Reveal() != "" || c.key.Reveal() != "" }

// apply puts c on r as the shipped client sends it.
func (c credential) apply(p *passHarness, r *http.Request) {
	if c.key.Reveal() != "" {
		r.Header.Set("Authorization", "Bearer "+c.key.Reveal())
		return
	}
	cookie := p.c.reach.people.Authenticator().Cookie()
	r.AddCookie(&http.Cookie{Name: cookie.CookieName(), Value: c.session.Reveal()})
}

// ownerSession stores a session of the owner's of two factors, signed in and
// last active at at.
func (p *passHarness) ownerSession(t harnessT, at time.Time) credential {
	t.Helper()
	owner := p.owner(t)
	token, hash := access.GenerateSessionToken()
	s := access.Session{
		CreatedAt: at, LastActivity: at, AuthTime: at, ID: access.HexSHA256(token.Reveal())[:32],
		TokenHash: hash, AuthMethod: access.MethodPassword, UserID: owner.ID, MultiFactor: true,
	}
	p.savePeople(t, func(tx account.Tx) error { return tx.CreateSession(t.Context(), &s) })
	return credential{session: token, hash: hash, id: s.ID}
}

// ownerKey stores an API key of the owner's with rights.
func (p *passHarness) ownerKey(t harnessT, rights ...string) credential {
	t.Helper()
	return p.storeKey(t, "script", rights, time.Time{})
}

// storeKey is ownerKey under a label, ending at expires when that is set.
func (p *passHarness) storeKey(t harnessT, label string, rights []string, expires time.Time) credential {
	t.Helper()
	g, err := access.GenerateAPIKey("seadex_scout_")
	if err != nil {
		t.Fatalf("GenerateAPIKey: %v", err)
	}
	k := access.Key{
		CreatedAt: time.Now().Add(-2 * time.Hour), ExpiresAt: expires, KeyHash: g.Hash, KeyPrefix: g.DisplayPrefix, KeySuffix: g.DisplaySuffix,
		Label: label, Rights: rights, UserID: p.owner(t).ID,
	}
	p.savePeople(t, func(tx account.Tx) error { return tx.CreateAPIKey(t.Context(), &k) })
	return credential{key: g.Plaintext, keyID: k.ID}
}

// sessionOf reads the stored session of c.
func (p *passHarness) sessionOf(t harnessT, c credential) (s access.Session, found bool) {
	t.Helper()
	err := p.peopleRows(t).View(t.Context(), func(r account.Tx) error {
		got, ok, err := r.SessionByHash(t.Context(), c.hash)
		if ok {
			s, found = *got, true
		}
		return err
	})
	if err != nil {
		t.Fatalf("SessionByHash: %v", err)
	}
	return s, found
}

// ports are the daemon's two ports as they serve.
func (p *passHarness) ports(t harnessT) (https, plain http.Handler) {
	t.Helper()
	srv, err := p.c.server()
	if err != nil {
		t.Fatalf("the server: %v", err)
	}
	p.portsMu.Lock()
	defer p.portsMu.Unlock()
	if p.portsOf != srv {
		if p.https, p.plain, err = porttest.Handlers(p.c.reach.ports.Load(), srv.Site(), slog.Default()); err != nil {
			t.Fatalf("the ports: %v", err)
		}
		p.portsOf = srv
	}
	return p.https, p.plain
}

// serve answers r on the port its URL names. A request over plain HTTP that
// says no other peer comes from the home network, as an arr's does.
func (p *passHarness) serve(t harnessT, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	https, plain := p.ports(t)
	if r.TLS != nil {
		https.ServeHTTP(w, r)
		return
	}
	if r.RemoteAddr == "192.0.2.1:1234" { // httptest's own
		r.RemoteAddr = homePeer
	}
	plain.ServeHTTP(w, r)
}

func (p *passHarness) serveDaemon(t harnessT, r *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	p.serve(t, w, r)
	return w
}

// call sends method target with body as c to the HTTPS port, as the shipped
// client sends it.
func (p *passHarness) call(t harnessT, c credential, method, target string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	return p.serveDaemon(t, p.request(t, c, method, target, body))
}

// request is call's request, for a caller that serves it on another
// goroutine or adds a header of its own: an unsafe request is same-origin,
// names the wire version and, from a session, the account its view was
// read for.
func (p *passHarness) request(t harnessT, c credential, method, target string, body []byte) *http.Request {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, secureURL+target, bytes.NewReader(body))
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet && method != http.MethodHead {
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Wire-Version", harnessWireVersion)
		if c.session.Reveal() != "" {
			if hint := p.accountHint(t, c); hint != "" {
				r.Header.Set("Account-Expect", hint)
			}
		}
	}
	if c.presented() {
		c.apply(p, r)
	}
	return r
}

// harnessWireVersion is the Wire-Version the shipped client sends.
var harnessWireVersion = httpwire.APIVersion{Major: 1}.String()

// accountHint is the Account-Hint a read as the session c answers, read
// once per session as the shipped client reads it before its first write.
func (p *passHarness) accountHint(t harnessT, c credential) string {
	t.Helper()
	p.hintsMu.Lock()
	defer p.hintsMu.Unlock()
	if hint, ok := p.hints[c.session.Reveal()]; ok {
		return hint
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, secureURL+"/api/auth/me", http.NoBody)
	c.apply(p, r)
	hint := p.serveDaemon(t, r).Header().Get("Account-Hint")
	if hint != "" {
		if p.hints == nil {
			p.hints = map[string]string{}
		}
		p.hints[c.session.Reveal()] = hint
	}
	return hint
}

func envelopeOf(w *httptest.ResponseRecorder) httpwire.Envelope {
	var env httpwire.Envelope
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	return env
}

// totpCode is the code an authenticator app with the key text shows, skew
// steps from now.
func totpCode(t testing.TB, text string, skew int64) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(text)
	if err != nil {
		t.Fatalf("the authenticator key is not base32: %v", err)
	}
	return totp.Code(key, totp.Step(time.Now())+skew)
}

// principal is what the guard makes of a request that carries c.
func (p *passHarness) principal(t harnessT, c credential) access.Principal {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, secureURL+"/api/bootstrap", http.NoBody)
	c.apply(p, r)
	who, err := p.c.reach.people.Authenticator().Authenticate(r)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	return who
}

// browser is one person's browser: what it keeps of the answers it got, the
// name it calls the app by and the machine it runs on.
type browser struct {
	p          *passHarness
	cookies    map[string]string
	host, peer string
	// proto is what a proxy before the app says of the browser's own connection.
	proto string
	hint  string
	// name is who setUp makes, the harness's owner when empty.
	name string
	// recovery is the recovery code that enrol was given.
	recovery string
}

func (b *browser) person() string { return cmp.Or(b.name, harnessOwner) }

// atHomeBrowser is a browser in the home network that opened the address in
// numbers.
func (p *passHarness) atHomeBrowser() *browser {
	return &browser{p: p, cookies: map[string]string{}, host: "192.0.2.10:29300", peer: homePeer}
}

func (b *browser) ask(t testing.TB, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	return b.askWith(t, method, target, body, nil)
}

// askWith is ask with hdr's headers beside the browser's own.
func (b *browser) askWith(t testing.TB, method, target, body string, hdr http.Header) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, "https://"+b.host+target, strings.NewReader(body))
	r.RemoteAddr = b.peer
	maps.Copy(r.Header, hdr)
	if b.proto != "" {
		r.Header.Set("X-Forwarded-Proto", b.proto)
		r.Header.Set("X-Forwarded-For", "192.168.1.30")
	}
	for name, value := range b.cookies {
		r.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	if method != http.MethodGet {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://"+b.host)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	if b.hint != "" {
		r.Header.Set("Account-Expect", b.hint)
	}
	w := b.p.serveDaemon(t, r)
	if hint, sent := w.Header()["Account-Hint"]; sent {
		b.hint = hint[0]
	}
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 || c.Value == "" {
			delete(b.cookies, c.Name)
			continue
		}
		b.cookies[c.Name] = c.Value
	}
	return w
}

// step is what the sign-in's calls answer: the next step's ticket, or that
// the person is signed in.
type step struct {
	Pending *struct {
		Ticket string `json:"ticket"`
		Next   string `json:"next"`
	} `json:"pending"`
	SignedIn *struct {
		RecoveryCode string `json:"recovery_code"`
	} `json:"signed_in"`
}

func stepOf(t testing.TB, w *httptest.ResponseRecorder) (s step) {
	t.Helper()
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil || w.Code != http.StatusOK {
		t.Fatalf("the step = %d %s, %v", w.Code, w.Body, err)
	}
	return s
}

// madeUpPassword is the password the tests' people choose.
const madeUpPassword = "made-up long passphrase 1"

func passwordBody(user, password, code string) string {
	b, _ := json.Marshal(map[string]string{"username": user, "password": password, "token": code})
	if code == "" {
		b, _ = json.Marshal(map[string]string{"username": user, "password": password})
	}
	return string(b)
}

// setUp makes the first person through the API as b, code being the setup
// code when one is asked for, and answers their authenticator key. It spends
// the oldest code that counts, which leaves two.
func (b *browser) setUp(t testing.TB, code string) (authenticator string) {
	t.Helper()
	s := stepOf(t, b.ask(t, http.MethodPost, "/api/auth/setup/password", passwordBody(b.person(), madeUpPassword, code)))
	if s.Pending == nil || s.Pending.Next != "enrol" {
		t.Fatalf("after the password: %+v, want the second factor to be set up", s)
	}
	return b.enrol(t, s.Pending.Ticket)
}

func (b *browser) enrol(t testing.TB, ticket string) (authenticator string) {
	t.Helper()
	authenticator, w := b.addFactor(t, ticket)
	s := stepOf(t, w)
	if s.SignedIn == nil || s.SignedIn.RecoveryCode == "" {
		t.Fatalf("after the second factor: %+v, want to be signed in with a recovery code", s)
	}
	b.recovery = s.SignedIn.RecoveryCode
	user, found := access.User{}, false
	err := b.p.peopleRows(t).View(t.Context(), func(r account.Tx) (err error) {
		var u *access.User
		u, found, err = r.UserByUsername(t.Context(), b.person())
		if found {
			user = *u
		}
		return err
	})
	if err != nil || !found {
		t.Fatalf("the person set up: found %t, %v", found, err)
	}
	b.p.ownerUser = &user
	return authenticator
}

// addFactor binds an authenticator app under ticket and answers its key and
// what the app answered.
func (b *browser) addFactor(t testing.TB, ticket string) (authenticator string, w *httptest.ResponseRecorder) {
	t.Helper()
	w = b.ask(t, http.MethodPost, "/api/auth/pending/totp/begin", `{"ticket":"`+ticket+`"}`)
	var begun struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &begun); err != nil || w.Code != http.StatusOK {
		t.Fatalf("beginning the second factor = %d %s", w.Code, w.Body)
	}
	u, err := url.Parse(begun.URI)
	if err != nil {
		t.Fatal(err)
	}
	authenticator = u.Query().Get("secret")
	return authenticator, b.ask(t, http.MethodPost, "/api/auth/pending/totp/finish", `{"ticket":"`+ticket+`","code":"`+totpCode(t, authenticator, -1)+`"}`)
}
