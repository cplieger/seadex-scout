package main

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/access"
	"github.com/cplieger/go/core/slogx/capture"
)

// TestNothingIsWrongWithTheWaysInAtFirst: a start with no proxy and no name logs no ERROR, and is
// told as no trouble.
func TestNothingIsWrongWithTheWaysInAtFirst(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	if n := rec.CountLevel(slog.LevelError, ""); n != 0 {
		t.Errorf("%d ERROR lines, want none: %v", n, rec.Messages())
	}
	if got := p.c.reach.conditions(t.Context()); len(got) != 0 {
		t.Errorf("the conditions of the ways in = %+v, want none", got)
	}
}

// wrongPassword tries a wrong password as the visitor whom the proxy at peer names, and says how
// that was answered.
func (p *passHarness) wrongPassword(t *testing.T, peer, visitor string) int {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, secureURL+"/api/auth/login/password", strings.NewReader(passwordBody(harnessOwner, "not the password", "")))
	r.RemoteAddr = peer
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("X-Forwarded-For", visitor)
	r.Header.Set("X-Forwarded-Proto", "https")
	return p.serveDaemon(t, r).Code
}

// TestAProxyIsEntered: behind a proxy that nobody has entered everybody counts as one visitor, so
// the wrong passwords of a stranger hold up the owner. Once the owner has entered it each visitor
// counts alone, at once and after a restart.
func TestAProxyIsEntered(t *testing.T) {
	t.Parallel()
	const proxy, stranger = "192.168.1.2:1234", "203.0.113.7"
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	owner := p.atHomeBrowser()
	owner.setUp(t, "")
	holdUp := func(who string) {
		t.Helper()
		for range 20 {
			if p.wrongPassword(t, proxy, who) == http.StatusTooManyRequests {
				return
			}
		}
		t.Fatalf("twenty wrong passwords of %s are not held up", who)
	}
	holdUp(stranger)
	if got := p.wrongPassword(t, proxy, "203.0.113.8"); got != http.StatusTooManyRequests {
		t.Errorf("behind a proxy that nobody has entered another visitor gets %d, want 429", got)
	}
	if w := owner.saveSignIn(t, "reach", `{"trusted_proxies":["192.168.1.2"],"monitoring_names":[],"certificate_path":"","key_path":""}`); w.Code != http.StatusOK {
		t.Fatalf("entering the proxy = %d %s", w.Code, w.Body)
	}
	for i, when := range []string{"at once", "after a restart"} {
		if i > 0 {
			p.reopen(t, harnessOptions{noSeed: true})
		}
		holdUp(fmt.Sprintf("198.51.100.%d", i+1))
		if got := p.wrongPassword(t, proxy, fmt.Sprintf("198.51.100.%d", i+101)); got != http.StatusUnauthorized {
			t.Errorf("%s another visitor behind the proxy gets %d, want 401", when, got)
		}
	}
}

// TestWhoSetsTheWaysIn: the owner who has signed in a moment ago, and no key. Whoever may read the
// settings reads them.
func TestWhoSetsTheWaysIn(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.owner(t)
	key := p.ownerKey(t, access.RightSettings)
	w := p.call(t, key, http.MethodGet, signInCalls+"reach", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"trusted_proxies":[]`) {
		t.Errorf("a key with settings reads them = %d %s, want 200", w.Code, w.Body)
	}
	if w := p.call(t, key, http.MethodPut, signInCalls+"reach", []byte(`{"value":{"trusted_proxies":["192.168.1.2"],"monitoring_names":[],"certificate_path":"","key_path":""}}`)); w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized {
		t.Errorf("a key with settings saves them = %d %s, want it refused", w.Code, w.Body)
	}
}

// TestTheFeedByANameSaysWhereToAddIt: Sonarr reads only an answer of the feed's own form.
func TestTheFeedByANameSaysWhereToAddIt(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	owner := p.atHomeBrowser()
	owner.setUp(t, "")
	feed := func() string {
		w := httptest.NewRecorder()
		p.serve(t, w, httptest.NewRequest(http.MethodGet, "http://seadex-scout:29302/nyaa/api?t=caps&apikey=k", http.NoBody))
		return w.Body.String()
	}
	if got := feed(); !strings.Contains(got, "Settings, Security") {
		t.Errorf("by a name that nobody has added the feed says %s, want where to add it", got)
	}
	if w := owner.saveSignIn(t, "address", `{"address":"","aliases":["https://seadex-scout"]}`); w.Code != http.StatusOK {
		t.Fatalf("adding the name = %d %s", w.Code, w.Body)
	}
	if got := feed(); strings.Contains(got, "Settings, Security") {
		t.Errorf("by the name that was added the feed says %s", got)
	}
}
