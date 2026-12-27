package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// feedRead is one Torznab RSS read of the Nyaa feed with key, in the shape
// of Sonarr's RSS sync, and answers what it got: "feed" for an RSS document,
// else the Torznab error code (100 is the bad-key answer, 910 API Disabled).
func (p *passHarness) feedRead(t harnessT, key string) string {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet,
		"http://192.0.2.10:9118/nyaa/api?t=tvsearch&cat=5000,5070&limit=100&apikey="+url.QueryEscape(key), nil)
	p.c.server.Handler().ServeHTTP(w, r)
	body := w.Body.String()
	if w.Code == http.StatusOK && strings.Contains(body, "<rss") {
		return "feed"
	}
	if m := torznabErrorCode.FindStringSubmatch(body); w.Code == http.StatusOK && m != nil {
		return m[1]
	}
	return fmt.Sprintf("%d %s", w.Code, body)
}

var torznabErrorCode = regexp.MustCompile(`<error code="(\d+)"`)

func feedKeyPath(id uint64) string { return fmt.Sprintf("/api/v1/feed/keys/%d", id) }

func nameBody(name string) []byte { return fmt.Appendf(nil, `{"name":%q}`, name) }

func feedKeyByID(l *wire.FeedKeys, id uint64) (wire.FeedKey, bool) {
	i := slices.IndexFunc(l.Keys, func(k wire.FeedKey) bool { return k.ID == wire.FeedKeyID(id) })
	if i < 0 {
		return wire.FeedKey{}, false
	}
	return l.Keys[i], true
}

// TestFeedKeyRoutes is the Go half of the feed keys flow, below the gate
// with the owner's session: a created key is shown once and then only by
// its ends, reads the feed beside a second key, keeps a unique name through
// a rename, and is refused at its next request once revoked.
func TestFeedKeyRoutes(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true})
	owner := p.ownerSession(t, time.Now())
	create := func(t *testing.T, name string) *httptest.ResponseRecorder {
		t.Helper()
		return p.call(t, owner, http.MethodPost, "/api/v1/feed/keys", nameBody(name))
	}
	list := func(t *testing.T) (wire.FeedKeys, string) {
		t.Helper()
		w := p.call(t, owner, http.MethodGet, "/api/v1/feed/keys", nil)
		return decodeAnswer[wire.FeedKeys](t, "GET /api/v1/feed/keys", w, http.StatusOK), w.Body.String()
	}
	wantCode := func(t *testing.T, what string, w *httptest.ResponseRecorder, status int, code errcode.Code) {
		t.Helper()
		if env := decodeAnswer[httpwire.Envelope](t, what, w, status); env.Code != code {
			t.Errorf("%s answered code %q, want %q", what, env.Code, code)
		}
	}

	if got := p.feedRead(t, "ssf_unknown"); got != "910" {
		t.Fatalf("a feed read before any key exists = %s, want API Disabled (910)", got)
	}
	sonarr := decodeAnswer[wire.FeedKeyCreated](t, "create Sonarr", create(t, "Sonarr"), http.StatusCreated)
	radarr := decodeAnswer[wire.FeedKeyCreated](t, "create Radarr", create(t, "Radarr"), http.StatusCreated)

	t.Run("the created key is shown once, then only by its ends", func(t *testing.T) {
		if !strings.HasPrefix(sonarr.Key, "ssf_") || len(sonarr.Key) != len("ssf_")+64 {
			t.Fatalf("created key %q, want ssf_ and 64 hex characters", sonarr.Key)
		}
		if sonarr.Name != "Sonarr" || sonarr.ID == 0 || sonarr.RevokedAt != nil ||
			sonarr.Prefix != sonarr.Key[:8] || sonarr.Suffix != sonarr.Key[len(sonarr.Key)-4:] {
			t.Errorf("created %+v, want Sonarr with the key's first 8 and last 4 characters", sonarr.FeedKey)
		}
		l, body := list(t)
		if strings.Contains(body, sonarr.Key) || strings.Contains(body, radarr.Key) {
			t.Error("GET /api/v1/feed/keys carries a key")
		}
		got, ok := feedKeyByID(&l, uint64(sonarr.ID))
		if !ok || got.Name != "Sonarr" || got.Prefix != sonarr.Prefix || got.Suffix != sonarr.Suffix {
			t.Errorf("listed %+v (found %v), want Sonarr's name and ends", got, ok)
		}
	})

	t.Run("each key reads the feed and the list shows its last use", func(t *testing.T) {
		for _, k := range []wire.FeedKeyCreated{sonarr, radarr} {
			if got := p.feedRead(t, k.Key); got != "feed" {
				t.Errorf("a feed read with %s's key = %s, want the feed", k.Name, got)
			}
		}
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := p.c.indexer.sink.Run(ctx, func() {}); err != nil {
				t.Errorf("sink run: %v", err)
			}
		}()
		defer func() { stop(); <-done }()
		for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(200 * time.Millisecond) {
			l, _ := list(t)
			s, _ := feedKeyByID(&l, uint64(sonarr.ID))
			r, _ := feedKeyByID(&l, uint64(radarr.ID))
			if s.LastUsed != nil && r.LastUsed != nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("keys %+v have no last use within 15 s of their reads", l.Keys)
			}
		}
	})

	t.Run("a name in use by another usable key is refused", func(t *testing.T) {
		wantCode(t, "create sonarr", create(t, "sonarr"), http.StatusConflict, wire.CodeFeedKeyNameTaken)
		wantCode(t, "rename Radarr to SONARR", p.call(t, owner, http.MethodPatch, feedKeyPath(uint64(radarr.ID)), nameBody(" SONARR ")),
			http.StatusConflict, wire.CodeFeedKeyNameTaken)
	})

	t.Run("a blank or over-long name is refused", func(t *testing.T) {
		wantCode(t, "create with a blank name", create(t, "  "), http.StatusBadRequest, wire.CodeFeedKeyInvalid)
		wantCode(t, "create with a 65-byte name", create(t, strings.Repeat("n", 65)), http.StatusBadRequest, wire.CodeFeedKeyInvalid)
	})

	t.Run("a rename keeps the key reading", func(t *testing.T) {
		got := decodeAnswer[wire.FeedKey](t, "rename Radarr", p.call(t, owner, http.MethodPatch, feedKeyPath(uint64(radarr.ID)), nameBody("Prowlarr")), http.StatusOK)
		if got.ID != radarr.ID || got.Name != "Prowlarr" || got.Prefix != radarr.Prefix {
			t.Errorf("renamed %+v, want key %d named Prowlarr", got, radarr.ID)
		}
		decodeAnswer[wire.FeedKey](t, "rename to its own name", p.call(t, owner, http.MethodPatch, feedKeyPath(uint64(radarr.ID)), nameBody("Prowlarr")), http.StatusOK)
		if code := p.feedRead(t, radarr.Key); code != "feed" {
			t.Errorf("a feed read with the renamed key = %s, want the feed", code)
		}
	})

	t.Run("an unknown key answers not_found", func(t *testing.T) {
		wantCode(t, "rename key 999", p.call(t, owner, http.MethodPatch, feedKeyPath(999), nameBody("x")), http.StatusNotFound, wire.CodeNotFound)
		wantCode(t, "revoke key 999", p.call(t, owner, http.MethodDelete, feedKeyPath(999), nil), http.StatusNotFound, wire.CodeNotFound)
	})

	t.Run("a revoked key's next request is refused", func(t *testing.T) {
		got := decodeAnswer[wire.FeedKey](t, "revoke Sonarr", p.call(t, owner, http.MethodDelete, feedKeyPath(uint64(sonarr.ID)), nil), http.StatusOK)
		if got.ID != sonarr.ID || got.RevokedAt == nil {
			t.Fatalf("revoked %+v, want key %d with its revocation time", got, sonarr.ID)
		}
		if code := p.feedRead(t, sonarr.Key); code != "100" {
			t.Errorf("a feed read with the revoked key = %s, want the bad-key answer (100)", code)
		}
		if code := p.feedRead(t, radarr.Key); code != "feed" {
			t.Errorf("a feed read with the other key = %s, want the feed", code)
		}
		again := decodeAnswer[wire.FeedKey](t, "revoke Sonarr again", p.call(t, owner, http.MethodDelete, feedKeyPath(uint64(sonarr.ID)), nil), http.StatusOK)
		if again.RevokedAt == nil || !again.RevokedAt.Equal(*got.RevokedAt) {
			t.Errorf("a second revoke answered revoked_at %v, want the first %v", again.RevokedAt, got.RevokedAt)
		}
		reused := decodeAnswer[wire.FeedKeyCreated](t, "create Sonarr after the revoke", create(t, "Sonarr"), http.StatusCreated)
		if reused.ID == sonarr.ID || p.feedRead(t, reused.Key) != "feed" {
			t.Errorf("a new key named after the revoked one = %+v, want a new id that reads the feed", reused.FeedKey)
		}
	})

	t.Run("a UI API key is refused by the feed", func(t *testing.T) {
		k := p.ownerKey(t, "read")
		if code := p.feedRead(t, k.key.Reveal()); code != "100" {
			t.Errorf("a feed read with an owner API key = %s, want the bad-key answer (100)", code)
		}
	})
}

// TestNoFeedSelfCheckRoute checks that no route runs a feed self-check: the
// arrs' own indexer Test reads the feed as it is served.
func TestNoFeedSelfCheckRoute(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true})
	w := p.call(t, p.ownerSession(t, time.Now()), http.MethodPost, "/api/v1/feed/self-check", nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("POST /api/v1/feed/self-check as the owner = %d, want 404", w.Code)
	}
}
