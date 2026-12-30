package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/wire"
)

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
	if strings.HasPrefix(target, "/api/events") {
		ctx, cancel = context.WithTimeout(ctx, streamWindow)
		defer cancel()
	}
	r := p.request(t, c, method, target, body).WithContext(ctx)
	maps.Copy(r.Header, hdr)
	return p.serveDaemon(t, r)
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

// TestGateRefusals: each way to be turned away answers its code, on one
// access-log line that names the row and the code; a presented credential
// that is refused is one line more for whoever watches for that, and no line
// holds a key.
func TestGateRefusals(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	view, work := p.storeKey(t, "view", reading, time.Time{}), p.storeKey(t, "work", working, time.Time{})
	every := p.storeKey(t, "every", allOfThe, time.Time{})
	expired := p.storeKey(t, "expired", allOfThe, time.Now().Add(-time.Minute))
	revoked := p.storeKey(t, "revoked", allOfThe, time.Time{})
	if err := p.c.reach.people.RevokeAPIKey(t.Context(), p.principal(t, p.ownerSession(t, time.Now())), revoked.keyID); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		as                   credential
		method, target, path string
		status               int
		code, says           string
		audit, keyID         string
	}{
		"nobody":                      {credential{}, http.MethodGet, "/api/library", "/api/library", 401, "auth_required", "", "", ""},
		"a key that ended":            {expired, http.MethodGet, "/api/library", "/api/library", 401, "auth_key_invalid", "", "gate.failure", strconv.FormatInt(expired.keyID, 10)},
		"a key taken away":            {revoked, http.MethodGet, "/api/library", "/api/library", 401, "auth_key_invalid", "", "gate.failure", ""},
		"a key that may only look":    {view, http.MethodPost, "/api/entries/1/recheck", "/api/entries/{al_id}/recheck", 403, "auth_right_required", "triage", "gate.forbidden", strconv.FormatInt(view.keyID, 10)},
		"a key that may not set":      {work, http.MethodPost, "/api/store/verify", "/api/store/verify", 403, "auth_right_required", "settings", "gate.forbidden", strconv.FormatInt(work.keyID, 10)},
		"a key on a row for a person": {every, http.MethodGet, "/api/store/backup", "/api/store/backup", 403, "person_required", "", "gate.forbidden", strconv.FormatInt(every.keyID, 10)},
	} {
		t.Run(name, func(t *testing.T) {
			before := rec.Len()
			w := p.gated(t, c.as, c.method, c.target, nil, nil)
			recs := rec.Records()[before:]
			if env := envelopeOf(w); w.Code != c.status || string(env.Code) != c.code || !strings.Contains(env.Message, c.says) {
				t.Fatalf("%s %s = %d %s, want %d %s naming %q", c.method, c.target, w.Code, w.Body, c.status, c.code, c.says)
			}
			checkAccessLine(t, name, recs, c.method, c.path, w)
			if k := c.as.key.Reveal(); k != "" && strings.Contains(recordsText(recs), k) {
				t.Error("a log line carries the presented key")
			}
			if w.Code == http.StatusUnauthorized && !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Bearer ") {
				t.Errorf("401 WWW-Authenticate = %q, want a Bearer challenge", w.Header().Get("WWW-Authenticate"))
			}
			audits := gateAudits(recs)
			if c.audit == "" {
				if len(audits) != 0 {
					t.Errorf("a request with no credential wrote %v", audits)
				}
				return
			}
			if len(audits) != 1 || audits[0]["kind"] != c.audit || audits[0]["key_id"] != c.keyID {
				t.Errorf("lines %v, want one %s for key %q", audits, c.audit, c.keyID)
			}
		})
	}
}

// TestGatePlainRequest: a credential sent over plain HTTP is refused 403
// auth_https_required before any verifier, with no audit line and no ERROR.
func TestGatePlainRequest(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	before := rec.Len()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, plainURL+"/api/library", http.NoBody)
	r.RemoteAddr = "198.51.100.8:1234"
	owner.apply(p, r)
	w := p.serveDaemon(t, r)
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
// line on one request, and the gate answers it 400 auth_mixed_credentials; the
// device cookie does not count, and rows the gate does not hold serve it.
func TestGateMixedCredentials(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true})
	owner := p.ownerSession(t, time.Now())
	key := p.ownerKey(t, reading...)
	cookie := p.c.reach.people.Authenticator().Cookie()
	pair := func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: cookie.CookieName(), Value: owner.session.Reveal()})
		r.Header.Set("Authorization", "Bearer "+key.key.Reveal())
	}
	t.Run("the pair on a read row", func(t *testing.T) {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://192.0.2.10:9119/api/library", http.NoBody)
		pair(r)
		w := p.serveDaemon(t, r)
		env := gateEnvelopeOf(w)
		if w.Code != http.StatusBadRequest || env.Code != "auth_mixed_credentials" {
			t.Fatalf("= %d %s, want 400 auth_mixed_credentials", w.Code, w.Body)
		}
		if ch := w.Header().Get("WWW-Authenticate"); !strings.HasPrefix(ch, "Bearer realm=") || !strings.Contains(ch, `error="invalid_request"`) {
			t.Errorf("WWW-Authenticate = %q, want a Bearer realm challenge with error=\"invalid_request\"", ch)
		}
	})
	t.Run("a key with the device cookie is served as the key", func(t *testing.T) {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://192.0.2.10:9119/api/library", http.NoBody)
		device := cookie.Derive("device", http.SameSiteLaxMode)
		r.AddCookie(&http.Cookie{Name: device.CookieName(), Value: "device"})
		r.Header.Set("Authorization", "Bearer "+key.key.Reveal())
		if w := p.serveDaemon(t, r); w.Code != http.StatusOK {
			t.Errorf("= %d %s, want 200", w.Code, w.Body)
		}
	})
	for _, target := range []string{"/nyaa/api?t=caps", "/library"} {
		t.Run("the pair on "+target+" is served", func(t *testing.T) {
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://192.0.2.10:9119"+target, http.NoBody)
			pair(r)
			if w := p.serveDaemon(t, r); w.Code == http.StatusBadRequest || gateEnvelopeOf(w).Code == "auth_mixed_credentials" {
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
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	if hint := p.accountHint(t, owner); hint == "" {
		t.Fatal("a session's read answered no Account-Hint")
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://192.0.2.10:9119/api/settings/log/check", strings.NewReader(`{"value":{"level":"debug"}}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	owner.apply(p, r)
	w := p.serveDaemon(t, r)
	if env := gateEnvelopeOf(w); w.Code != http.StatusConflict || env.Code != "account_mismatch" {
		t.Fatalf("a session write with no Account-Expect = %d %s, want 409 account_mismatch", w.Code, w.Body)
	}
	key := p.ownerKey(t, allOfThe...)
	if w := p.gated(t, key, http.MethodPost, "/api/settings/log/check", []byte(`{"value":{"level":"debug"}}`), nil); w.Code/100 != 2 {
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
	w := p.gated(t, owner, http.MethodPost, "/api/settings/log/check", []byte(`{"value":{"level":"debug"}}`), http.Header{"Sec-Fetch-Site": {"cross-site"}})
	if env := gateEnvelopeOf(w); w.Code != http.StatusForbidden || env.Code != "cross_origin_refused" {
		t.Fatalf("a cross-site write = %d %s, want 403 cross_origin_refused", w.Code, w.Body)
	}
	if a := gateAudits(rec.Records()[before:]); len(a) != 0 {
		t.Errorf("the refusal wrote gate audit lines %v", a)
	}
	checkAccessLine(t, "a cross-site write", rec.Records()[before:], http.MethodPost, "(no route)", w)

	before = rec.Len()
	w = p.gated(t, owner, http.MethodPost, "/api/settings/log/check", []byte(`{"value":`), nil)
	if env := gateEnvelopeOf(w); w.Code != http.StatusBadRequest || env.Code != "bad_body" {
		t.Fatalf("a malformed body = %d %s, want 400 bad_body", w.Code, w.Body)
	}
	checkAccessLine(t, "a malformed body", rec.Records()[before:], http.MethodPost, "/api/settings/log/check", w)

	before = rec.Len()
	w = p.gated(t, credential{}, http.MethodGet, "/api/library", nil, nil)
	if env := gateEnvelopeOf(w); w.Code != http.StatusUnauthorized || env.Code != "auth_required" {
		t.Fatalf("a read with no credential = %d %s, want 401 auth_required", w.Code, w.Body)
	}
	checkAccessLine(t, "a read with no credential", rec.Records()[before:], http.MethodGet, "/api/library", w)

	before = rec.Len()
	w = p.gated(t, owner, http.MethodGet, "//api/library", nil, nil)
	if env := gateEnvelopeOf(w); w.Code != http.StatusBadRequest || env.Code != "non_canonical_path" {
		t.Fatalf("a non-canonical path = %d %s, want 400 non_canonical_path", w.Code, w.Body)
	}
	checkAccessLine(t, "a non-canonical path", rec.Records()[before:], http.MethodGet, "(no route)", w)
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
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.owner(t)
	idle := time.Now().Add(-5 * time.Minute).Truncate(time.Millisecond)
	owner := p.ownerSession(t, idle)
	activity := func() time.Time {
		t.Helper()
		s, found := p.sessionOf(t, owner)
		if !found {
			t.Fatal("the session is gone")
		}
		return s.LastActivity
	}
	p.openStream(t, owner)
	if got := activity(); !got.Equal(idle) {
		t.Errorf("after the stream, last activity = %v, want %v", got, idle)
	}
	if w := p.gated(t, owner, http.MethodGet, "/api/library", nil, nil); w.Code != http.StatusOK {
		t.Fatalf("GET /api/library = %d %s, want 200", w.Code, w.Body)
	}
	if got := activity(); !got.After(idle) {
		t.Errorf("after a read, last activity = %v, want it moved past %v", got, idle)
	}
}

// TestGateFeedKeyOnAppRoute: a feed key reaches no app row, as a Bearer
// line or the Torznab query.
func TestGateFeedKeyOnAppRoute(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true})
	owner := p.ownerSession(t, time.Now())
	w := p.gated(t, owner, http.MethodPost, "/api/feed/keys", []byte(`{"name":"Sonarr"}`), nil)
	var created struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || w.Code != http.StatusCreated || created.Key == "" {
		t.Fatalf("creating a feed key = %d %s, want 201 with the key", w.Code, w.Body)
	}
	bearer := p.gated(t, credential{key: access.NewSecret(created.Key)}, http.MethodGet, "/api/library", nil, nil)
	if env := gateEnvelopeOf(bearer); bearer.Code != http.StatusUnauthorized || env.Code != "auth_key_invalid" {
		t.Errorf("the feed key as a Bearer line = %d %s, want 401 auth_key_invalid", bearer.Code, bearer.Body)
	}
	query := p.gated(t, credential{}, http.MethodGet, "/api/library?apikey="+created.Key, nil, nil)
	if env := gateEnvelopeOf(query); query.Code != http.StatusUnauthorized || env.Code != "auth_required" {
		t.Errorf("the feed key as the Torznab query = %d %s, want 401 auth_required", query.Code, query.Body)
	}
}

// TestGateIdempotencyKeyRefused: no row is keyed, so a write naming an
// Idempotency-Key is refused before its handler and starts nothing.
func TestGateIdempotencyKeyRefused(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.runComposedExecutor(t)
	owner := p.ownerSession(t, time.Now())
	w := p.gated(t, owner, http.MethodPost, "/api/passes", startBody(wire.StartTick), http.Header{"Idempotency-Key": {"aGFybmVzcy1jbGljay1rZXktMDAx"}})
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
// and document under /api, and the ops listener only its probes.
func TestListenersServeTheirOwnTable(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	ops := func(target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		p.c.server.OpsHandler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://192.0.2.10:8119"+target, http.NoBody))
		return w
	}
	product := p.gated(t, credential{}, http.MethodGet, "/api/openapi.json", nil, nil)
	if product.Code != http.StatusOK {
		t.Fatalf("GET /api/openapi.json = %d %s", product.Code, product.Body)
	}
	for _, path := range documentPaths(t, product.Body.Bytes()) {
		if !strings.HasPrefix(path, "/api/") && !strings.HasPrefix(path, "/.well-known/") {
			t.Errorf("the product document serves %s, outside /api/", path)
		}
	}
	for _, target := range []string{"/healthz", "/metrics"} {
		if w := p.gated(t, credential{}, http.MethodGet, target, nil, nil); w.Code != http.StatusNotFound {
			t.Errorf("the product listener's GET %s = %d, want 404", target, w.Code)
		}
	}
	for _, target := range []string{"/openapi.json", "/api/bootstrap", "/api/openapi.json"} {
		if w := ops(target); w.Code != http.StatusNotFound {
			t.Errorf("the ops listener's GET %s = %d, want 404", target, w.Code)
		}
	}
}
