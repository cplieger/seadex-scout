package main

import (
	"bufio"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/httpwire/httpwiretest"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// keyTableRow is one line of internal/wirespec/testdata/keytable.txt.
type keyTableRow struct {
	name, method, path, access string
	// field marks a row whose class admits a key while some requests are
	// person-only.
	field bool
}

func readGateKeyTable(t *testing.T) []keyTableRow {
	t.Helper()
	f, err := os.Open(filepath.Join("internal", "wirespec", "testdata", "keytable.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var rows []keyTableRow
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) == 0 || strings.HasPrefix(fs[0], "#") {
			continue
		}
		if len(fs) < 4 {
			t.Fatalf("malformed key table line %q", sc.Text())
		}
		rows = append(rows, keyTableRow{name: fs[0], method: fs[1], path: fs[2], access: fs[3], field: len(fs) == 5 && fs[4] == "field"})
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return rows
}

var pathParam = regexp.MustCompile(`\{([a-z_]+)\}`)

// target is the row's path with each parameter filled in.
func (r *keyTableRow) target() string {
	values := map[string]string{"arr": "sonarr", "component": "store", "part": "filters", "file": "poster.jpg"}
	return pathParam.ReplaceAllStringFunc(r.path, func(m string) string {
		if v, ok := values[m[1:len(m)-1]]; ok {
			return v
		}
		return "1"
	})
}

// gateCaller is one of the matrix's callers: what AccessMatrix presents,
// and the credential the daemon-level checks send.
type gateCaller struct {
	cred       httpwiretest.Credential
	credential credential
	// keyID is the id the gate's audit line names, 0 where access does not
	// learn it.
	keyID int64
}

func (c *gateCaller) presented() bool {
	return c.credential.session.Reveal() != "" || c.credential.key.Reveal() != ""
}

var classRank = map[string]int{"public": 0, "read": 1, "operate": 2, "admin": 3, "person": 4}

// staleSession is an owner session signed in an hour ago and active now,
// outside the 10-minute recent-auth window.
func (p *passHarness) staleSession(t harnessT, stepUp time.Time) credential {
	t.Helper()
	owner := p.owner(t)
	now := time.Now()
	token, hash := access.GenerateSessionToken()
	s := access.Session{
		CreatedAt: now.Add(-time.Hour), LastActivity: now, AuthTime: now.Add(-time.Hour), StepUpTime: stepUp,
		ID: access.HexSHA256(token.Reveal())[:32], TokenHash: hash, AuthMethod: access.MethodPassword, UserID: owner.ID, MultiFactor: true,
	}
	if err := p.c.accounts.CreateSession(t.Context(), &s); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return credential{session: token, hash: hash}
}

// mintKey mints an owner API key holding scopes through the service.
func (p *passHarness) mintKey(t harnessT, scopes ...string) (credential, int64) {
	t.Helper()
	as := p.principal(t, p.ownerSession(t, time.Now()))
	k, err := p.c.auth.Service().CreateAPIKey(t.Context(), account.As(as), as.User.ID, account.NewKey{Label: "key " + strings.Join(scopes, " ") + strconv.FormatInt(time.Now().UnixNano(), 36), Scopes: scopes})
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	return credential{key: k.Plaintext}, k.Key.ID
}

// storeKey writes an owner API key straight to the accounts store, for a
// key the service would not mint.
func (p *passHarness) storeKey(t harnessT, label string, scopes []string, expires time.Time) (credential, int64) {
	t.Helper()
	g, err := access.GenerateAPIKey("ssc_")
	if err != nil {
		t.Fatal(err)
	}
	k := access.Key{
		CreatedAt: time.Now().Add(-2 * time.Hour), ExpiresAt: expires, KeyHash: g.Hash, KeyPrefix: g.DisplayPrefix, KeySuffix: g.DisplaySuffix,
		Label: label, Scopes: scopes, UserID: p.owner(t).ID,
	}
	if err := p.c.accounts.CreateAPIKey(t.Context(), &k); err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	return credential{key: g.Plaintext}, k.ID
}

// gateCallers are the gate matrix's callers. A caller's Scopes are every
// scope its rank on the lattice passes.
func (p *passHarness) gateCallers(t *testing.T) []gateCaller {
	t.Helper()
	read, readID := p.mintKey(t, "read")
	operate, operateID := p.mintKey(t, "operate")
	admin, adminID := p.mintKey(t, "admin")
	unknown, unknownID := p.storeKey(t, "unknown scope", []string{"library:read"}, time.Time{})
	expired, expiredID := p.storeKey(t, "expired", []string{"admin"}, time.Now().Add(-time.Minute))
	revoked, revokedID := p.mintKey(t, "admin")
	as := p.principal(t, p.ownerSession(t, time.Now()))
	if err := p.c.auth.Service().RevokeAPIKey(t.Context(), as, revokedID); err != nil {
		t.Fatalf("RevokeAPIKey: %v", err)
	}
	caller := func(name string, kind httpwiretest.CredentialKind, c credential, keyID int64, scopes ...string) gateCaller {
		gc := gateCaller{credential: c, keyID: keyID}
		gc.cred = httpwiretest.Credential{Name: name, Kind: kind, Scopes: scopes, Apply: func(r *http.Request) *http.Request {
			if gc.presented() {
				c.apply(p, r)
			}
			return r
		}}
		return gc
	}
	all := []string{"admin", "operate", "read"}
	return []gateCaller{
		caller("none", httpwiretest.None, credential{}, 0),
		caller("session", httpwiretest.SessionRecent, p.ownerSession(t, time.Now()), 0, all...),
		caller("session without recent auth", httpwiretest.Session, p.staleSession(t, time.Time{}), 0, all...),
		caller("read key", httpwiretest.Key, read, readID, "read"),
		caller("operate key", httpwiretest.Key, operate, operateID, "operate", "read"),
		caller("admin key", httpwiretest.Key, admin, adminID, all...),
		caller("unknown-scope key", httpwiretest.Key, unknown, unknownID),
		caller("revoked key", httpwiretest.KeyInvalid, revoked, 0),
		caller("expired key", httpwiretest.KeyInvalid, expired, expiredID),
	}
}

// wantGateAnswer is the code the gate refuses c with on a row of class, ""
// where it admits c.
func wantGateAnswer(class string, c *httpwiretest.Credential) errcode.Code {
	rank := classRank[class]
	switch {
	case rank == 0:
		return ""
	case c.Kind == httpwiretest.None:
		return "auth_required"
	case c.Kind == httpwiretest.KeyInvalid:
		return "auth_key_invalid"
	case c.Kind == httpwiretest.Session && class == "person":
		return "auth_recent_auth_required"
	case c.Kind != httpwiretest.Key:
		return ""
	case class == "person":
		return "person_required"
	case scopeRank(c) < rank:
		return "auth_scope_required"
	}
	return ""
}

// scopeRank is the highest rank among c's scopes, 0 for none the lattice
// names.
func scopeRank(c *httpwiretest.Credential) int {
	r := 0
	for _, s := range c.Scopes {
		r = max(r, classRank[s])
	}
	return r
}

// gateCodes are the codes only the gate answers on an app row.
var gateCodes = map[string]bool{
	"auth_required": true, "auth_session_expired": true, "auth_key_invalid": true, "auth_scope_required": true,
	"person_required": true, "auth_recent_auth_required": true, "auth_unavailable": true, "auth_https_required": true,
	"auth_bad_request": true, "auth_session_required": true,
}

// gateEnvelope is the error envelope's members these tests read.
type gateEnvelope struct {
	Code         string `json:"code"`
	Reason       string `json:"reason"`
	RetryAfterMS int64  `json:"retry_after_ms"`
	Fields       []struct {
		Path string `json:"path"`
	} `json:"fields"`
}

func gateEnvelopeOf(w *httptest.ResponseRecorder) gateEnvelope {
	var env gateEnvelope
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	return env
}

// streamWindow is how long a matrix request to the event stream is held
// open before its context ends it.
const streamWindow = 300 * time.Millisecond

// gated is call with hdr's headers set over the shipped client's, and a
// request to the event stream held open for streamWindow.
func (p *passHarness) gated(t harnessT, c credential, method, target string, body []byte, hdr http.Header) *httptest.ResponseRecorder {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if strings.HasPrefix(target, "/api/v1/events") {
		ctx, cancel = context.WithTimeout(ctx, streamWindow)
		defer cancel()
	}
	r := p.request(t, c, method, target, body).WithContext(ctx)
	maps.Copy(r.Header, hdr)
	return p.serveDaemon(r)
}

// accountHint is the Account-Hint a read as the session c answers, read
// once per session as the shipped client reads it before its first write.
func (p *passHarness) accountHint(t harnessT, c credential) string {
	t.Helper()
	p.hintsMu.Lock()
	defer p.hintsMu.Unlock()
	if hint, ok := p.hints[c.session.Reveal()]; ok {
		return hint
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://192.0.2.10:9118/api/v1/bootstrap", http.NoBody)
	c.apply(p, r)
	hint := p.serveDaemon(r).Header().Get("Account-Hint")
	if hint != "" {
		if p.hints == nil {
			p.hints = map[string]string{}
		}
		p.hints[c.session.Reveal()] = hint
	}
	return hint
}

// gateAudits are recs' WARN auth request lines of the gate's kinds.
func gateAudits(recs []slog.Record) []map[string]string {
	var out []map[string]string
	for _, r := range recs {
		if r.Level != slog.LevelWarn || r.Message != "auth request" {
			continue
		}
		attrs := map[string]string{}
		r.Attrs(func(a slog.Attr) bool {
			attrs[a.Key] = a.Value.String()
			return true
		})
		if strings.HasPrefix(attrs["kind"], "gate.") {
			out = append(out, attrs)
		}
	}
	return out
}

func recordsText(recs []slog.Record) string {
	var b strings.Builder
	for _, r := range recs {
		b.WriteString(r.Message)
		r.Attrs(func(a slog.Attr) bool {
			b.WriteString(" " + a.Key + "=" + a.Value.String())
			return true
		})
		b.WriteByte('\n')
	}
	return b.String()
}

// TestGateKeyMatrix serves every row of the product table as each of the
// gate matrix's callers through httpwiretest.AccessMatrix, its answer the
// key table's class for the row. Then, through the daemon's listener, each
// caller's first row of each answer, public and not, checks what the matrix
// does not: the audit line and the access-log line per refusal, and no key
// in any line.
func TestGateKeyMatrix(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	callers := p.gateCallers(t)
	keyRows := readGateKeyTable(t)
	classes := make(map[string]string, len(keyRows))
	for _, row := range keyRows {
		classes[row.name] = row.access
	}
	creds := make([]httpwiretest.Credential, len(callers))
	for i := range callers {
		creds[i] = callers[i].cred
	}
	keyRate, err := httpserver.NewKeyedRateLimiter(httpserver.KeyedRate{})
	if err != nil {
		t.Fatal(err)
	}
	missing := map[string]bool{}
	expect := func(row *httpwire.Endpoint, c httpwiretest.Credential) errcode.Code {
		class, ok := classes[row.Name]
		if !ok && !missing[row.Name] {
			missing[row.Name] = true
			t.Errorf("row %q has no key table line, so the matrix has no answer for it", row.Name)
		}
		return wantGateAnswer(class, &c)
	}
	httpwiretest.AccessMatrix(t, wirespec.Product(), server.NewGuard(authTree(p.c.auth, nil), slog.Default()), creds, expect,
		httpwire.WithCursorOwner(httpwire.Principal.Credential), httpwire.WithKeyRate(keyRate),
		httpwire.WithSchema(wirespec.ProductDocument()), httpwire.WithLogger(slog.Default()))

	declared := map[string]bool{}
	for _, ep := range wirespec.Product().Endpoints {
		declared[ep.Name] = true
	}
	for i := range callers {
		c := &callers[i]
		type answer struct {
			code   errcode.Code
			public bool
		}
		seen := map[answer]bool{}
		for _, row := range keyRows {
			want := wantGateAnswer(row.access, &c.cred)
			a := answer{code: want, public: row.access == "public"}
			if !declared[row.name] || seen[a] {
				continue
			}
			seen[a] = true
			t.Run("daemon/"+row.name+"/"+c.cred.Name, func(t *testing.T) {
				before := rec.Len()
				w := p.gated(t, c.credential, row.method, row.target(), nil, nil)
				checkGateAnswer(t, &row, c, want, w, rec.Records()[before:])
			})
		}
	}
}

func checkGateAnswer(t *testing.T, row *keyTableRow, c *gateCaller, want errcode.Code, w *httptest.ResponseRecorder, recs []slog.Record) {
	t.Helper()
	env := gateEnvelopeOf(w)
	if k := c.credential.key.Reveal(); k != "" && strings.Contains(recordsText(recs), k) {
		t.Errorf("a log line carries the presented key")
	}
	audits := gateAudits(recs)
	if want == "" {
		if gateCodes[env.Code] || w.Code == http.StatusUnauthorized || (row.access == "public" && w.Code/100 != 2) {
			t.Errorf("%s %s = %d %s, want the row's handler to answer", row.method, row.target(), w.Code, w.Body)
		}
		if len(audits) != 0 {
			t.Errorf("an admitted request wrote gate audit lines %v", audits)
		}
		return
	}
	spec, _ := wirespec.Catalog.Lookup(want)
	if w.Code != spec.Status || env.Code != string(want) {
		t.Fatalf("%s %s = %d %s, want %d %s", row.method, row.target(), w.Code, w.Body, spec.Status, want)
	}
	checkAccessLine(t, "the refusal", recs, row.method, row.target(), w)
	if w.Code == http.StatusUnauthorized {
		if !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Bearer ") {
			t.Errorf("401 WWW-Authenticate = %q, want a Bearer challenge", w.Header().Get("WWW-Authenticate"))
		}
		if !strings.Contains(w.Header().Get("Link"), `rel="service-desc"`) {
			t.Errorf("401 Link = %q, want the service-desc link", w.Header().Get("Link"))
		}
	}
	if !c.presented() {
		if len(audits) != 0 {
			t.Errorf("a request with no credential wrote gate audit lines %v", audits)
		}
		return
	}
	kind := "gate.forbidden"
	if w.Code == http.StatusUnauthorized {
		kind = "gate.failure"
	}
	if len(audits) != 1 {
		t.Fatalf("%d gate audit lines %v, want one %s line", len(audits), audits, kind)
	}
	a := audits[0]
	if reason := strings.TrimPrefix(string(want), "auth_"); a["kind"] != kind || a["reason"] != reason {
		t.Errorf("audit line %v, want kind=%s reason=%s", a, kind, reason)
	}
	if c.keyID != 0 && a["key_id"] != strconv.FormatInt(c.keyID, 10) {
		t.Errorf("audit line %v, want key_id=%d", a, c.keyID)
	}
}

// TestGatePlainRequest: a credential sent over plain HTTP is refused 403
// auth_https_required before any verifier, with no audit line and no ERROR.
func TestGatePlainRequest(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	before := rec.Len()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://192.0.2.10:9118/api/v1/library", http.NoBody)
	r.RemoteAddr = "198.51.100.8:1234"
	owner.apply(p, r)
	w := p.serveDaemon(r)
	if env := gateEnvelopeOf(w); w.Code != http.StatusForbidden || env.Code != "auth_https_required" {
		t.Fatalf("a plain request = %d %s, want 403 auth_https_required", w.Code, w.Body)
	}
	recs := rec.Records()[before:]
	if a := gateAudits(recs); len(a) != 0 {
		t.Errorf("the refusal wrote gate audit lines %v", a)
	}
	for _, r := range recs {
		if r.Level >= slog.LevelError {
			t.Errorf("the refusal logged %s at %s", r.Message, r.Level)
		}
	}
}

// TestGateMixedCredentials: access refuses a session cookie with a Bearer
// line on one request, and the gate answers it 400 auth_bad_request; the
// device cookie does not count, and rows the gate does not hold serve it.
func TestGateMixedCredentials(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true})
	owner := p.ownerSession(t, time.Now())
	key, _ := p.mintKey(t, "read")
	cookie := p.c.auth.Authenticator().Cookie()
	pair := func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: cookie.CookieName(), Value: owner.session.Reveal()})
		r.Header.Set("Authorization", "Bearer "+key.key.Reveal())
	}
	t.Run("the pair on a read row", func(t *testing.T) {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://192.0.2.10:9118/api/v1/library", http.NoBody)
		pair(r)
		w := p.serveDaemon(r)
		env := gateEnvelopeOf(w)
		if w.Code != http.StatusBadRequest || env.Code != "auth_bad_request" || env.Reason != "mixed_credentials" {
			t.Fatalf("= %d %s, want 400 auth_bad_request mixed_credentials", w.Code, w.Body)
		}
		if ch := w.Header().Get("WWW-Authenticate"); !strings.HasPrefix(ch, "Bearer realm=") || !strings.Contains(ch, `error="invalid_request"`) {
			t.Errorf("WWW-Authenticate = %q, want a Bearer realm challenge with error=\"invalid_request\"", ch)
		}
	})
	t.Run("a key with the device cookie is served as the key", func(t *testing.T) {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://192.0.2.10:9118/api/v1/library", http.NoBody)
		device := cookie.Derive("device", http.SameSiteLaxMode)
		r.AddCookie(&http.Cookie{Name: device.CookieName(), Value: "device"})
		r.Header.Set("Authorization", "Bearer "+key.key.Reveal())
		if w := p.serveDaemon(r); w.Code != http.StatusOK {
			t.Errorf("= %d %s, want 200", w.Code, w.Body)
		}
	})
	for _, target := range []string{"/nyaa/api?t=caps", "/library"} {
		t.Run("the pair on "+target+" is served", func(t *testing.T) {
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://192.0.2.10:9118"+target, http.NoBody)
			pair(r)
			if w := p.serveDaemon(r); w.Code == http.StatusBadRequest || gateEnvelopeOf(w).Code == "auth_bad_request" {
				t.Errorf("= %d %s, want it served", w.Code, w.Body)
			}
		})
	}
	t.Run("the pair on /healthz is served", func(t *testing.T) {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://192.0.2.10:8119/healthz", http.NoBody)
		pair(r)
		w := httptest.NewRecorder()
		p.c.server.OpsHandler().ServeHTTP(w, r)
		if w.Code == http.StatusBadRequest {
			t.Errorf("= %d %s, want it served", w.Code, w.Body)
		}
	})
}

// TestGateAccountExpect: a session's write names the account its view was
// read for; one naming none is refused before any effect.
func TestGateAccountExpect(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	if hint := p.accountHint(t, owner); hint == "" {
		t.Fatal("a session's read answered no Account-Hint")
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "https://192.0.2.10:9118/api/v1/log-level", strings.NewReader(`{"level":"debug"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	owner.apply(p, r)
	w := p.serveDaemon(r)
	if env := gateEnvelopeOf(w); w.Code != http.StatusConflict || env.Code != "account_mismatch" {
		t.Fatalf("a session write with no Account-Expect = %d %s, want 409 account_mismatch", w.Code, w.Body)
	}
	key, _ := p.mintKey(t, "admin")
	if w := p.gated(t, key, http.MethodPut, "/api/v1/log-level", []byte(`{"level":"debug"}`), nil); w.Code/100 != 2 {
		t.Errorf("a key's write with no Account-Expect = %d %s, want it served", w.Code, w.Body)
	}
}

// TestGateCrossOriginLogLine: a cross-origin write is refused 403 before
// any credential is read, and in no security log; it and every other
// refusal put their status and code, once, on the request's access-log line.
func TestGateCrossOriginLogLine(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	before := rec.Len()
	w := p.gated(t, owner, http.MethodPut, "/api/v1/log-level", []byte(`{"level":"debug"}`), http.Header{"Sec-Fetch-Site": {"cross-site"}})
	if env := gateEnvelopeOf(w); w.Code != http.StatusForbidden || env.Code != "cross_origin_refused" {
		t.Fatalf("a cross-site write = %d %s, want 403 cross_origin_refused", w.Code, w.Body)
	}
	if a := gateAudits(rec.Records()[before:]); len(a) != 0 {
		t.Errorf("the refusal wrote gate audit lines %v", a)
	}
	checkAccessLine(t, "a cross-site write", rec.Records()[before:], http.MethodPut, "/api/v1/log-level", w)

	before = rec.Len()
	w = p.gated(t, owner, http.MethodPut, "/api/v1/log-level", []byte(`{"level":`), nil)
	if env := gateEnvelopeOf(w); w.Code != http.StatusBadRequest || env.Code != "bad_body" {
		t.Fatalf("a malformed body = %d %s, want 400 bad_body", w.Code, w.Body)
	}
	checkAccessLine(t, "a malformed body", rec.Records()[before:], http.MethodPut, "/api/v1/log-level", w)

	before = rec.Len()
	w = p.gated(t, credential{}, http.MethodGet, "/api/v1/library", nil, nil)
	if env := gateEnvelopeOf(w); w.Code != http.StatusUnauthorized || env.Code != "auth_required" {
		t.Fatalf("a read with no credential = %d %s, want 401 auth_required", w.Code, w.Body)
	}
	checkAccessLine(t, "a read with no credential", rec.Records()[before:], http.MethodGet, "/api/v1/library", w)

	before = rec.Len()
	w = p.gated(t, owner, http.MethodGet, "//api/v1/library", nil, nil)
	if env := gateEnvelopeOf(w); w.Code != http.StatusBadRequest || env.Code != "non_canonical_path" {
		t.Fatalf("a non-canonical path = %d %s, want 400 non_canonical_path", w.Code, w.Body)
	}
	checkAccessLine(t, "a non-canonical path", rec.Records()[before:], http.MethodGet, "//api/v1/library", w)
}

// checkAccessLine checks recs hold one access-log line for method and path,
// carrying w's status and its envelope's code, with no attribute twice.
func checkAccessLine(t *testing.T, what string, recs []slog.Record, method, path string, w *httptest.ResponseRecorder) {
	t.Helper()
	var lines []map[string]string
	var repeated []string
	for _, r := range recs {
		if r.Message != "http" {
			continue
		}
		attrs := map[string]string{}
		var again []string
		r.Attrs(func(a slog.Attr) bool {
			if _, ok := attrs[a.Key]; ok {
				again = append(again, a.Key)
			}
			attrs[a.Key] = a.Value.String()
			return true
		})
		if attrs["method"] == method && attrs["path"] == path {
			lines = append(lines, attrs)
			repeated = append(repeated, again...)
		}
	}
	want := map[string]string{"status": strconv.Itoa(w.Code), "code": gateEnvelopeOf(w).Code}
	if len(lines) != 1 || lines[0]["status"] != want["status"] || lines[0]["code"] != want["code"] {
		t.Errorf("%s: access-log lines %v, want one carrying %v", what, lines, want)
	}
	if len(repeated) > 0 {
		t.Errorf("%s: the access-log line repeats %v", what, repeated)
	}
}

// TestGatePassiveStream: opening the event stream leaves the session's
// last activity as it was, where a read moves it.
func TestGatePassiveStream(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.owner(t)
	idle := time.Now().Add(-5 * time.Minute).Truncate(time.Millisecond)
	owner := p.ownerSession(t, idle)
	activity := func() time.Time {
		t.Helper()
		s, found, err := p.c.accounts.SessionByHash(t.Context(), owner.hash)
		if err != nil || !found {
			t.Fatalf("SessionByHash = found %t, %v", found, err)
		}
		return s.LastActivity
	}
	if w := p.gated(t, owner, http.MethodGet, "/api/v1/events", nil, nil); w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/events = %d %s, want 200", w.Code, w.Body)
	}
	if got := activity(); !got.Equal(idle) {
		t.Errorf("after the stream, last activity = %v, want %v", got, idle)
	}
	if w := p.gated(t, owner, http.MethodGet, "/api/v1/library", nil, nil); w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/library = %d %s, want 200", w.Code, w.Body)
	}
	if got := activity(); !got.After(idle) {
		t.Errorf("after a read, last activity = %v, want it moved past %v", got, idle)
	}
}

// TestGateFeedKeyOnAppRoute: a feed key reaches no app row, as a Bearer
// line or the Torznab query.
func TestGateFeedKeyOnAppRoute(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true})
	owner := p.ownerSession(t, time.Now())
	w := p.gated(t, owner, http.MethodPost, "/api/v1/feed/keys", []byte(`{"name":"Sonarr"}`), nil)
	var created struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || w.Code != http.StatusCreated || created.Key == "" {
		t.Fatalf("creating a feed key = %d %s, want 201 with the key", w.Code, w.Body)
	}
	bearer := p.gated(t, credential{key: access.NewSecret(created.Key)}, http.MethodGet, "/api/v1/library", nil, nil)
	if env := gateEnvelopeOf(bearer); bearer.Code != http.StatusUnauthorized || env.Code != "auth_key_invalid" {
		t.Errorf("the feed key as a Bearer line = %d %s, want 401 auth_key_invalid", bearer.Code, bearer.Body)
	}
	query := p.gated(t, credential{}, http.MethodGet, "/api/v1/library?apikey="+created.Key, nil, nil)
	if env := gateEnvelopeOf(query); query.Code != http.StatusUnauthorized || env.Code != "auth_required" {
		t.Errorf("the feed key as the Torznab query = %d %s, want 401 auth_required", query.Code, query.Body)
	}
}

// TestGateIdempotencyKeyRefused: no row is keyed, so a write naming an
// Idempotency-Key is refused before its handler and starts nothing.
func TestGateIdempotencyKeyRefused(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.runComposedExecutor(t)
	owner := p.ownerSession(t, time.Now())
	w := p.gated(t, owner, http.MethodPost, "/api/v1/passes", startBody(wire.StartTick), http.Header{"Idempotency-Key": {"aGFybmVzcy1jbGljay1rZXktMDAx"}})
	if env := gateEnvelopeOf(w); w.Code != http.StatusBadRequest || env.Code != "idempotency_key_unsupported" {
		t.Fatalf("a start naming an Idempotency-Key = %d %s, want 400 idempotency_key_unsupported", w.Code, w.Body)
	}
	if q := p.c.ex.Work(); q.Running != nil || len(q.Queued) != 0 {
		t.Errorf("the refused start left work %+v, want none", q)
	}
}

// documentPaths are the operations an OpenAPI document serves, each its
// full path: its first server's path and the path's key.
func documentPaths(t *testing.T, body []byte) []string {
	t.Helper()
	var d struct {
		Servers []struct {
			URL string `json:"url"`
		} `json:"servers"`
		Paths map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatalf("the document: %v", err)
	}
	base := ""
	if len(d.Servers) > 0 && strings.HasPrefix(d.Servers[0].URL, "/") {
		base = strings.TrimSuffix(d.Servers[0].URL, "/")
	}
	var out []string
	for k := range d.Paths {
		out = append(out, base+k)
	}
	return out
}

// TestListenersServeTheirOwnTable: the product listener serves its table
// and document under /api/v1, and the ops listener only its probes.
func TestListenersServeTheirOwnTable(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	ops := func(target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		p.c.server.OpsHandler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://192.0.2.10:8119"+target, http.NoBody))
		return w
	}
	product := p.gated(t, credential{}, http.MethodGet, "/api/v1/openapi.json", nil, nil)
	if product.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/openapi.json = %d %s", product.Code, product.Body)
	}
	for _, path := range documentPaths(t, product.Body.Bytes()) {
		if !strings.HasPrefix(path, "/api/v1/") {
			t.Errorf("the product document serves %s, outside /api/v1/", path)
		}
	}
	for _, target := range []string{"/healthz", "/metrics"} {
		if w := p.gated(t, credential{}, http.MethodGet, target, nil, nil); w.Code != http.StatusNotFound {
			t.Errorf("the product listener's GET %s = %d, want 404", target, w.Code)
		}
	}
	for _, target := range []string{"/openapi.json", "/api/v1/bootstrap", "/api/v1/openapi.json"} {
		if w := ops(target); w.Code != http.StatusNotFound {
			t.Errorf("the ops listener's GET %s = %d, want 404", target, w.Code)
		}
	}
}
