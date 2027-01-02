package main

import (
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/httpserver/v3"
)

const signInCalls = "/api/signin/"

// signInSection is a section of the sign-in's settings as a read answers it.
type signInSection struct {
	Tag   string          `json:"tag"`
	Value json.RawMessage `json:"value"`
}

// readSignIn is section as b reads it.
func (b *browser) readSignIn(t *testing.T, section string) (s signInSection) {
	t.Helper()
	w := b.ask(t, http.MethodGet, signInCalls+section, "")
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil || w.Code != http.StatusOK {
		t.Fatalf("reading %s = %d %s", section, w.Code, w.Body)
	}
	return s
}

// saveSignIn saves value as section over what b reads of it.
func (b *browser) saveSignIn(t *testing.T, section, value string) *httptest.ResponseRecorder {
	t.Helper()
	tag := b.readSignIn(t, section).Tag
	return b.askWith(t, http.MethodPut, signInCalls+section, `{"value":`+value+`}`, http.Header{"If-Match": {`"` + tag + `"`}})
}

// answersTo waits until a page at host is answered as want, which the certificate for a new
// name comes before.
func (p *passHarness) answersTo(t *testing.T, host string, want bool) {
	t.Helper()
	for range 200 {
		r := httptest.NewRequest(http.MethodGet, "https://"+host+"/api/auth/state", http.NoBody)
		if w := p.serveDaemon(t, r); (w.Code == http.StatusOK) == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("a page at %s is answered: %t, want %t", host, !want, want)
}

// TestTheFirstSetupSavesTheAddress: the name in the browser of whoever sets the app up is its
// address from then on, and an app that was set up by a number has none.
func TestTheFirstSetupSavesTheAddress(t *testing.T) {
	t.Parallel()
	const name = "scout.example.org"
	for how, want := range map[string]string{"192.0.2.10:29300": "", name: "https://" + name} {
		t.Run(how, func(t *testing.T) {
			p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true, ways: &httpserver.PortSettings{Aliases: []string{"https://" + name}}})
			code, out, errs := adminRun(t, p.adminSocket(t), "setup-token")
			if code != 0 {
				t.Fatalf("setup-token: exit %d, %s", code, errs)
			}
			b := p.atHomeBrowser()
			b.host = how
			b.setUp(t, strings.TrimSpace(out))
			if got := string(b.readSignIn(t, "address").Value); got != `{"address":"`+want+`","aliases":[]}` {
				t.Errorf("the address = %s, want %q", got, want)
			}
		})
	}
}

// TestTheAppMovesToAnotherName: the owner adds a name and makes it the address on a page
// opened there. The app answers to it, its certificate has it, and both outlive a restart
// with nothing but what was saved.
func TestTheAppMovesToAnotherName(t *testing.T) {
	t.Parallel()
	const old, next = "scout.example.org", "pages.example.net"
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true, ways: &httpserver.PortSettings{Aliases: []string{"https://" + old}}})
	code, out, errs := adminRun(t, p.adminSocket(t), "setup-token")
	if code != 0 {
		t.Fatalf("setup-token: exit %d, %s", code, errs)
	}
	b := p.atHomeBrowser()
	b.host = old
	b.setUp(t, strings.TrimSpace(out))
	p.answersTo(t, next, false)
	if w := b.saveSignIn(t, "address", `{"address":"https://`+next+`","aliases":["https://`+old+`"]}`); w.Code == http.StatusOK || !strings.Contains(w.Body.String(), "address_opened_elsewhere") {
		t.Errorf("an address nobody has opened = %d %s, want it refused", w.Code, w.Body)
	}
	if w := b.saveSignIn(t, "address", `{"address":"https://`+old+`","aliases":["https://`+next+`"]}`); w.Code != http.StatusOK {
		t.Fatalf("a further name = %d %s, want it saved", w.Code, w.Body)
	}
	p.answersTo(t, next, true)
	moved := p.atHomeBrowser()
	moved.host, moved.cookies, moved.hint = next, b.cookies, b.hint
	if w := moved.saveSignIn(t, "address", `{"address":"https://`+next+`","aliases":["https://`+old+`"]}`); w.Code != http.StatusOK {
		t.Fatalf("moving there = %d %s, want it saved", w.Code, w.Body)
	}
	p.reopen(t, harnessOptions{noSeed: true})
	p.answersTo(t, next, true)
	p.answersTo(t, old, true)
	p.answersTo(t, "other.example.com", false)
	leaf, err := p.c.reach.ports.Load().Certs().TLSConfig().GetCertificate(&tls.ClientHelloInfo{ServerName: next})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{old, next, "seadex-scout.internal"} {
		if !slices.Contains(leaf.Leaf.DNSNames, name) {
			t.Errorf("the certificate names %v, want %s among them", leaf.Leaf.DNSNames, name)
		}
	}
}

// TestSetAddressCommand: a new app that only its proxy reaches gets its name on the server, and
// the start says where to set it up.
func TestSetAddressCommand(t *testing.T) {
	const name = "scout.example.org"
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	socket := p.adminSocket(t)
	if code, out, _ := adminRun(t, socket, "set-address", "http://"+name); code == 0 || out != "" {
		t.Errorf("an address without HTTPS: exit %d, %q; want it refused", code, out)
	}
	if code, _, errs := adminRun(t, socket, "set-address", "https://"+name); code != 0 {
		t.Fatalf("set-address: exit %d, %s", code, errs)
	}
	p.answersTo(t, name, true)
	said := func() string {
		t.Helper()
		rec := capture.Default(t)
		p.c.reach.sayHowToSetUp(t.Context())
		at, _ := rec.AttrValue("access.setup.open", "address")
		return at
	}
	if got := said(); got != "https://"+name {
		t.Errorf("the start names %q, want the address", got)
	}
	p.scrape(t).want(t, "with an address", "seadex_scout_info", map[string]string{"public_url": "https://" + name}, 1)
	if code, _, errs := adminRun(t, socket, "set-address", "none"); code != 0 {
		t.Fatalf("set-address none: exit %d, %s", code, errs)
	}
	_, port, err := net.SplitHostPort(p.c.reach.ports.Load().Addrs().HTTPS)
	if got := said(); err != nil || got != "https://<IP address of this server>:"+port {
		t.Errorf("the start names %q, want the IP address and the port", got)
	}
}

// TestTheSecondFactorIsTheOwnersToTurnOff: everybody needs one until the owner says otherwise in
// person. No API key can, and whoever has an authenticator app is asked for it all the same.
func TestTheSecondFactorIsTheOwnersToTurnOff(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	b := p.atHomeBrowser()
	b.setUp(t, "")
	const on, off = `{"second_factor":true,"owner_passwords_only":false}`, `{"second_factor":false,"owner_passwords_only":false}`
	first := b.readSignIn(t, "factors")
	if string(first.Value) != on {
		t.Fatalf("at first = %s, want %s", first.Value, on)
	}
	key := p.ownerKey(t, allOfThe...)
	if w := p.gated(t, key, http.MethodPut, signInCalls+"factors", []byte(`{"value":`+off+`}`), http.Header{"If-Match": {`"` + first.Tag + `"`}}); w.Code != http.StatusForbidden || envelopeOf(w).Code != "person_required" {
		t.Errorf("an API key turns it off = %d %s, want 403 person_required", w.Code, w.Body)
	}
	if w := b.saveSignIn(t, "factors", off); w.Code != http.StatusOK {
		t.Fatalf("the owner turns it off = %d %s, want 200", w.Code, w.Body)
	}
	s := stepOf(t, p.atHomeBrowser().ask(t, http.MethodPost, "/api/auth/login/password", passwordBody(harnessOwner, madeUpPassword, "")))
	if s.SignedIn != nil || s.Pending == nil || s.Pending.Next != "second_factor" {
		t.Errorf("the password of an owner with an authenticator app = %+v, want the code asked for", s)
	}
}

// TestTheTimesOfAStay: a shorter stay holds from its save on.
func TestTheTimesOfAStay(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	b := p.atHomeBrowser()
	b.setUp(t, "")
	idle := p.ownerSession(t, time.Now().Add(-10*time.Minute))
	if s := b.readSignIn(t, "stay"); string(s.Value) != `{"trusted_days":7,"other_minutes":30}` {
		t.Errorf("at first = %s, want 7 days and 30 minutes", s.Value)
	}
	if w := b.saveSignIn(t, "stay", `{"trusted_days":7,"other_minutes":5}`); w.Code != http.StatusOK {
		t.Fatalf("the save = %d %s, want 200", w.Code, w.Body)
	}
	if w := p.call(t, idle, http.MethodGet, "/api/library", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("a session of ten minutes without use = %d %s, want 401", w.Code, w.Body)
	}
}
