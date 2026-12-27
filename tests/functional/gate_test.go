//go:build functional

package functional

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access/accesshttp"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/fakeup"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestGatedRoutesOverHTTP runs the product routes' admission cases against
// the built binary at its public URL: the owner's browser, and scripts
// holding API keys of each scope.
func TestGatedRoutesOverHTTP(t *testing.T) {
	u := startUpstream(t)
	site := startAuthSiteOver(t, u, mfaIdP(t), "SONARR_API_KEY="+sonarrKey, "SEADEX_SCOUT_PROWLARR_KEY="+prowlarrKey)
	owner := site.setUp(t)
	public := strings.TrimPrefix(site.public, "https://")
	owner.savePart(t, public, "connections", wire.ConnectionsSave{Sonarr: wire.ArrConnectionSave{URL: u.Sonarr.URL(), Enabled: true}})
	owner.savePart(t, public, "indexer", wire.IndexerSave{NyaaTorznabURL: u.Prowlarr.URL() + "/1/api", ExpectedCallers: []wire.ExpectedCaller{}})
	// The Torznab feed is set up at the start.
	site.d.stop(t)
	site.d = startDaemonAt(t, site.env, site.d.addr)
	site.d.waitPass(t, passes.KindQuick, 1)
	reader, readerID := owner.mintScoped(t, "reader", "read")
	operator, _ := owner.mintScoped(t, "operator", "operate")
	admin, _ := owner.mintScoped(t, "admin", "admin")
	script := site.browser(t)

	t.Run("a read needs a credential, and the owner's session reads", func(t *testing.T) {
		resp, body := script.send(t, http.MethodGet, "/api/v1/library", nil, nil)
		if code := refusalCode(t, body); resp.StatusCode != http.StatusUnauthorized || code != "auth_required" ||
			!strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Bearer") {
			t.Errorf("GET /api/v1/library with no credential = %d %s, WWW-Authenticate %q; want 401 auth_required with a Bearer challenge",
				resp.StatusCode, body, resp.Header.Get("WWW-Authenticate"))
		}
		if resp, body := owner.send(t, http.MethodGet, "/api/v1/library", nil, nil); resp.StatusCode != http.StatusOK {
			t.Errorf("GET /api/v1/library as the owner = %d %s, want 200", resp.StatusCode, body)
		}
	})

	t.Run("an operate key starts and cancels a pass, and a read key is refused", func(t *testing.T) {
		// Sonarr holds its answers, so the full check stays running until
		// it is cancelled.
		if err := u.Sonarr.Set(fakeup.SonarrState{APIKey: sonarrKey, DelayMS: int(waitTimeout / time.Millisecond)}); err != nil {
			t.Fatal(err)
		}
		defer u.serveLibrary(t)
		full := mustJSON(t, wire.PassStart{Kind: wire.StartReconcile})
		resp, body := script.send(t, http.MethodPost, "/api/v1/passes", full, bearer(operator))
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("POST /api/v1/passes with the operate key = %d %s, want 202", resp.StatusCode, body)
		}
		started := decodeAs[wire.PassStarted](t, "the started pass", body)
		resp, body = script.send(t, http.MethodPost, "/api/v1/passes", full, bearer(operator))
		if code := refusalCode(t, body); resp.StatusCode != http.StatusConflict || code != "job_running" {
			t.Errorf("a second full check while one runs = %d %s, want 409 job_running", resp.StatusCode, body)
		}
		resp, body = script.send(t, http.MethodPost, "/api/v1/passes", full, bearer(reader))
		if code := refusalCode(t, body); resp.StatusCode != http.StatusForbidden || code != "auth_scope_required" {
			t.Errorf("POST /api/v1/passes with the read key = %d %s, want 403 auth_scope_required", resp.StatusCode, body)
		}
		resp, body = script.send(t, http.MethodDelete, fmt.Sprintf("/api/v1/passes/%d", started.PassID), nil, bearer(operator))
		if resp.StatusCode != http.StatusAccepted || decodeAs[wire.PassCancelled](t, "the cancel", body).State != wire.CancelStopping {
			t.Fatalf("DELETE the running pass with the operate key = %d %s, want 202 stopping", resp.StatusCode, body)
		}
		site.d.waitPass(t, passes.KindFull, 1)
	})

	t.Run("an admin key manages feed keys: shown once, revoked from the next read", func(t *testing.T) {
		resp, body := script.send(t, http.MethodPost, "/api/v1/feed/keys", mustJSON(t, wire.FeedKeyName{Name: "Sonarr"}), bearer(operator))
		if code := refusalCode(t, body); resp.StatusCode != http.StatusForbidden || code != "auth_scope_required" {
			t.Errorf("POST /api/v1/feed/keys with the operate key = %d %s, want 403 auth_scope_required", resp.StatusCode, body)
		}
		create := func(name string) wire.FeedKeyCreated {
			t.Helper()
			resp, body := script.send(t, http.MethodPost, "/api/v1/feed/keys", mustJSON(t, wire.FeedKeyName{Name: name}), bearer(admin))
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("POST /api/v1/feed/keys for %s with the admin key = %d %s, want 201", name, resp.StatusCode, body)
			}
			return decodeAs[wire.FeedKeyCreated](t, "the created feed key", body)
		}
		created, other := create("Sonarr"), create("Radarr")
		if !strings.HasPrefix(created.Key, "ssf_") || created.Prefix != created.Key[:8] || created.Suffix != created.Key[len(created.Key)-4:] {
			t.Fatalf("created %+v, want an ssf_ key with its first 8 and last 4 characters", created)
		}
		resp, body = script.send(t, http.MethodGet, "/api/v1/feed/keys", nil, bearer(admin))
		if resp.StatusCode != http.StatusOK || strings.Contains(string(body), created.Key) || !strings.Contains(string(body), created.Prefix) {
			t.Errorf("GET /api/v1/feed/keys = %d %s, want the key's ends and never the key", resp.StatusCode, body)
		}
		if got := site.d.feedRead(t, created.Key); got != "feed" {
			t.Errorf("a feed read with the created key = %s, want the feed", got)
		}
		resp, body = script.send(t, http.MethodDelete, fmt.Sprintf("/api/v1/feed/keys/%d", created.ID), nil, bearer(admin))
		if resp.StatusCode != http.StatusOK || decodeAs[wire.FeedKey](t, "the revoked feed key", body).RevokedAt == nil {
			t.Fatalf("DELETE the feed key with the admin key = %d %s, want 200 with revoked_at", resp.StatusCode, body)
		}
		if got := site.d.feedRead(t, created.Key); got != "100" {
			t.Errorf("a feed read with the revoked key = %s, want the bad-key answer (100)", got)
		}
		if got := site.d.feedRead(t, other.Key); got != "feed" {
			t.Errorf("a feed read with the other key = %s, want the feed", got)
		}
	})

	t.Run("the event stream: a session's and a read key's, the key's ending at its revocation", func(t *testing.T) {
		session := owner.openEvents(t, nil)
		key := script.openEvents(t, bearer(reader))
		resp, body := owner.product(t, http.MethodPost, "/api/v1/passes", mustJSON(t, wire.PassStart{Kind: wire.StartReevaluate}))
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("POST /api/v1/passes as the owner = %d %s, want 202", resp.StatusCode, body)
		}
		for name, s := range map[string]*eventStream{"the session's stream": session, "the read key's stream": key} {
			if data, ok := s.next("changed", waitTimeout); !ok {
				t.Errorf("%s ended or sent no changed frame within %s", name, waitTimeout)
			} else if c := decodeAs[changedFrame](t, "a changed frame", []byte(data)); c.StoreEpoch == "" || len(c.Kinds) == 0 {
				t.Errorf("%s's changed frame %s, want the store epoch and its kinds", name, data)
			}
		}
		resp, body = owner.send(t, http.MethodDelete, fmt.Sprintf("/api/v1/auth/apikeys/%d", readerID), nil, nil)
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("revoking the read key = %d %s, want 204", resp.StatusCode, body)
		}
		if !key.endsWithin(10 * time.Second) {
			t.Error("the revoked key's stream stayed open")
		}
		if session.endsWithin(time.Second) {
			t.Error("the session's stream ended at the key's revocation")
		}
	})

	t.Run("after a public-URL-only save the new host is admitted and the old one refused", func(t *testing.T) {
		const first, second = "first.example.com", "second.example.com"
		if status, _ := owner.at(t, first, http.MethodGet, "/api/v1/library", nil, nil); status != http.StatusForbidden {
			t.Fatalf("GET /api/v1/library on %s before any save = %d, want 403 from the host check", first, status)
		}
		owner.savePublicURL(t, public, "https://"+first)
		if status, body := owner.at(t, first, http.MethodGet, "/api/v1/library", nil, nil); status != http.StatusOK {
			t.Errorf("GET /api/v1/library on %s as the owner after the save = %d %s, want 200", first, status, body)
		}
		owner.savePublicURL(t, first, "https://"+second)
		if status, body := owner.at(t, second, http.MethodGet, "/api/v1/library", nil, nil); status != http.StatusOK {
			t.Errorf("GET /api/v1/library on %s as the owner after the save = %d %s, want 200", second, status, body)
		}
		if status, _ := owner.at(t, first, http.MethodGet, "/api/v1/library", nil, nil); status != http.StatusForbidden {
			t.Errorf("GET /api/v1/library on the replaced %s = %d, want 403 from the host check", first, status)
		}
	})

	site.d.stop(t)
}

func bearer(key string) http.Header { return http.Header{"Authorization": {"Bearer " + key}} }

// refusalCode is the code of the error envelope body holds, "" for any other
// body.
func refusalCode(t *testing.T, body []byte) string {
	t.Helper()
	var env httpwire.Envelope
	if json.Unmarshal(body, &env) != nil {
		return ""
	}
	return string(env.Code)
}

// changedFrame is the part of a changed frame these cases read.
type changedFrame struct {
	StoreEpoch string   `json:"store_epoch"`
	Kinds      []string `json:"kinds"`
}

// mintScoped creates a key holding scope through b's session and returns
// its plaintext and id.
func (b *browser) mintScoped(t *testing.T, label, scope string) (string, int64) {
	t.Helper()
	resp, body := b.send(t, http.MethodPost, "/api/v1/auth/apikeys",
		mustJSON(t, accesshttp.NewKeyRequest{Label: label, Scopes: []string{scope}}), nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v1/auth/apikeys for a %s key = %d %s", scope, resp.StatusCode, body)
	}
	created := decodeAs[accesshttp.KeyCreatedResponse](t, "key created", body)
	return created.Key, created.Details.ID
}

// product sends a product route's request as the web UI does: a write from
// the session names the account its view was read for.
func (b *browser) product(t *testing.T, method, path string, body []byte) (answer, []byte) {
	t.Helper()
	resp, _ := b.send(t, http.MethodGet, "/api/v1/bootstrap", nil, nil)
	return b.send(t, method, path, body, http.Header{"Account-Expect": {resp.Header.Get("Account-Hint")}})
}

// at sends method path with header added to the daemon as https://host,
// carrying b's session as the web UI does on a page served from host, and
// answers the status and body.
func (b *browser) at(t *testing.T, host, method, path string, body []byte, extra http.Header) (int, []byte) {
	t.Helper()
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	transport := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, b.site.d.addr)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: tlsProxy{host: host, next: transport}, Timeout: 30 * time.Second}
	do := func(method, path string, body []byte, header http.Header) (int, http.Header, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, "https://"+host+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		maps.Copy(req.Header, header)
		req.AddCookie(&http.Cookie{Name: "__Host-ssc_session", Value: b.sessionCookie(t)})
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s https://%s%s: %v", method, host, path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		got, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("%s https://%s%s: %v", method, host, path, err)
		}
		return resp.StatusCode, resp.Header, got
	}
	header := extra.Clone()
	if header == nil {
		header = http.Header{}
	}
	if method != http.MethodGet {
		_, read, _ := do(http.MethodGet, "/api/v1/bootstrap", nil, nil)
		header.Set("Account-Expect", read.Get("Account-Hint"))
		header.Set("Origin", "https://"+host)
		header.Set("Content-Type", "application/json")
	}
	status, _, got := do(method, path, body, header)
	return status, got
}

// savePublicURL saves the Security part read on host with only its public
// URL changed to public.
func (b *browser) savePublicURL(t *testing.T, host, public string) {
	t.Helper()
	status, body := b.at(t, host, http.MethodGet, "/api/v1/settings/security", nil, nil)
	read := decodeAs[wire.Settings](t, "the Security part", body)
	if status != http.StatusOK || read.Security == nil {
		t.Fatalf("GET /api/v1/settings/security on %s = %d %s", host, status, body)
	}
	sec := read.Security
	b.savePart(t, host, "security", wire.SecuritySave{
		PublicURL: public, SessionIdleMinutes: sec.SessionIdleMinutes, SessionAbsoluteMinutes: sec.SessionAbsoluteMinutes,
		RequireSecondFactor: sec.RequireSecondFactor,
		OIDC: wire.OIDCSave{
			Issuer: sec.OIDC.Issuer, ClientID: sec.OIDC.ClientID, Label: sec.OIDC.Label, Enabled: sec.OIDC.Enabled,
			MultiFactorClaim: sec.OIDC.MultiFactorClaim, MultiFactorValues: sec.OIDC.MultiFactorValues,
		},
	})
}

// savePart saves part as b's session on host, at the version a read of it
// answers, failing the test unless the save commits.
func (b *browser) savePart(t *testing.T, host, part string, save any) {
	t.Helper()
	path := "/api/v1/settings/" + part
	status, body := b.at(t, host, http.MethodGet, path, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("GET %s on %s = %d %s", path, host, status, body)
	}
	tag := decodeAs[wire.Settings](t, "the "+part+" part", body).Tag
	status, body = b.at(t, host, http.MethodPut, path, mustJSON(t, map[string]any{part: save}),
		http.Header{"If-Match": {strconv.Quote(tag)}})
	if status != http.StatusOK {
		t.Fatalf("PUT %s on %s = %d %s, want 200", path, host, status, body)
	}
}

// eventStream is one GET /api/v1/events held open.
type eventStream struct {
	// frames carries each frame as it arrives and closes at the stream's
	// end.
	frames <-chan sseFrame
}

type sseFrame struct{ event, data string }

// openEvents opens the event stream as b with header added.
func (b *browser) openEvents(t *testing.T, header http.Header) *eventStream {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.site.public+"/api/v1/events", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	maps.Copy(req.Header, header)
	client := *b.client
	client.Timeout = 0
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("GET /api/v1/events: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		_ = resp.Body.Close()
	})
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET /api/v1/events = %d %q %s, want 200 text/event-stream", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	frames := make(chan sseFrame, 64)
	go func() {
		defer close(frames)
		var f sseFrame
		for sc := bufio.NewScanner(resp.Body); sc.Scan(); {
			line := sc.Text()
			switch {
			case line == "":
				if f.event != "" || f.data != "" {
					frames <- f
				}
				f = sseFrame{}
			case strings.HasPrefix(line, "event:"):
				f.event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			case strings.HasPrefix(line, "data:"):
				f.data += strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			}
		}
	}()
	return &eventStream{frames: frames}
}

// next is the data of the next frame named event within d, false when the
// stream ends or none arrives.
func (s *eventStream) next(event string, d time.Duration) (string, bool) {
	deadline := time.After(d)
	for {
		select {
		case f, ok := <-s.frames:
			if !ok {
				return "", false
			}
			if f.event == event {
				return f.data, true
			}
		case <-deadline:
			return "", false
		}
	}
}

// endsWithin reports whether the stream ends within d.
func (s *eventStream) endsWithin(d time.Duration) bool {
	deadline := time.After(d)
	for {
		select {
		case _, ok := <-s.frames:
			if !ok {
				return true
			}
		case <-deadline:
			return false
		}
	}
}

// feedRead is the Nyaa Torznab feed's answer to a search with key: "feed"
// for a feed, the Torznab error code for an error, else the status and body.
func (d *daemon) feedRead(t *testing.T, key string) string {
	t.Helper()
	code, body := d.get(t, "/nyaa/api?"+url.Values{"t": {"tvsearch"}, "cat": {"5000,5070"}, "apikey": {key}}.Encode())
	if code == http.StatusOK && strings.Contains(string(body), "<rss") {
		return "feed"
	}
	if m := torznabErrorCode.FindSubmatch(body); code == http.StatusOK && m != nil {
		return string(m[1])
	}
	return fmt.Sprintf("%d %s", code, body)
}

var torznabErrorCode = regexp.MustCompile(`<error code="(\d+)"`)
