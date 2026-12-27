package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesstest"
	"github.com/cplieger/access/account"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The public URLs the Security save cases move between: localhost over https
// on the app port, and a domain behind a proxy.
const (
	localURL  = "https://localhost:9118"
	domainURL = "https://seadex.example.com"
)

// securityPart is the default Security part behind publicURL with OIDC on.
func securityPart(publicURL string) *settings.Security {
	sec := settings.DefaultOf[settings.Security]()
	sec.PublicURL = publicURL
	sec.OIDC = settings.OIDC{Enabled: true, Issuer: "https://id.example.com", ClientID: "seadex-scout", Label: "IdP"}
	return &sec
}

// with is sec changed by edit.
func with(sec *settings.Security, edit func(*settings.Security)) *settings.Security {
	next := *sec
	edit(&next)
	return &next
}

// securityHarness is a composed daemon whose stored Security part is
// securityPart(publicURL), with its owner set up.
func securityHarness(t *testing.T, publicURL string, o harnessOptions) (*passHarness, *settings.Security) {
	t.Helper()
	p := newPassHarness(t, newUpstreamFakes(t), o)
	sec := securityPart(publicURL)
	p.saveSettings(t, sec)
	p.owner(t)
	return p, sec
}

// ownerPrincipal is a fresh full session of the owner's, signed in now.
func (p *passHarness) ownerPrincipal(t *testing.T) access.Principal {
	t.Helper()
	return p.principal(t, p.ownerSession(t, time.Now()))
}

// registerPasskey runs one registration ceremony for the owner at at,
// under the relying party published now.
func (p *passHarness) registerPasskey(t *testing.T, at string) access.PasskeyCredential {
	t.Helper()
	svc, as := p.c.auth.Service(), p.ownerPrincipal(t)
	o, err := access.ParseOrigin(at)
	if err != nil {
		t.Fatal(err)
	}
	pc, err := svc.PasskeyRegisterBegin(t.Context(), lanClient, as, o, p.proof(t))
	if err != nil {
		t.Fatalf("PasskeyRegisterBegin at %s: %v", at, err)
	}
	dev := accesstest.NewPasskeyDevice(t)
	dev.Origin = at
	reg, err := svc.PasskeyRegisterFinish(t.Context(), as, pc.ID, bytes.NewReader(dev.Register(pc.Options)))
	if err != nil {
		t.Fatalf("PasskeyRegisterFinish at %s: %v", at, err)
	}
	return reg.Passkey.Credential
}

// lanClient is a sign-in over HTTPS from a LAN address, which never counts
// as local.
var lanClient = account.Client{Host: "192.0.2.10:9118", Peer: netip.MustParseAddr("192.0.2.10"), Via: access.ViaDirect, Secure: true}

// passwordSignIn is the owner's password sign-in as the next operation
// runs it.
func (p *passHarness) passwordSignIn(t *testing.T) error {
	t.Helper()
	_, err := p.c.auth.Service().PasswordLogin(t.Context(), lanClient,
		account.Credentials{Username: "owner", Password: access.NewSecret(harnessOwnerPassword)})
	return err
}

// noPassword takes the owner's password away and, with issuer set, links
// the owner by OIDC to issuer: password sign-in is always on, so only an
// owner holding no password can lose their last working method.
func (p *passHarness) noPassword(t *testing.T, issuer string) {
	t.Helper()
	u := *p.owner(t)
	u.PasswordHash = access.Hash{}
	if issuer != "" {
		u.OIDC = access.OIDCIdentity{Issuer: issuer, Subject: "owner-sub"}
	}
	if err := p.c.accounts.UpdateUser(t.Context(), &u); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
}

// refusedField is the field a *accounts.LastMethodError names, "" for any
// other answer.
func refusedField(err error) string {
	if lm, ok := errors.AsType[*accounts.LastMethodError](err); ok {
		return lm.Field
	}
	return ""
}

func TestSecuritySaveWorkingMethod(t *testing.T) {
	t.Run("OIDC off with only a password is saved", func(t *testing.T) {
		p, sec := securityHarness(t, localURL, harnessOptions{})
		p.saveSettings(t, with(sec, func(s *settings.Security) { s.OIDC.Enabled = false }))
		if err := p.passwordSignIn(t); err != nil {
			t.Errorf("password sign-in after the save: %v", err)
		}
	})
	t.Run("a public URL that moves the RP ID with only a passkey is refused", func(t *testing.T) {
		p, sec := securityHarness(t, localURL, harnessOptions{})
		p.registerPasskey(t, localURL)
		p.noPassword(t, "")
		before := p.settingsMeta(t, settings.PartSecurity).Version
		_, err := p.trySaveAs(t, with(sec, func(s *settings.Security) { s.PublicURL = domainURL }),
			saveBy{actor: p.ownerActor(t), confirmRPIDMove: true})
		if refusedField(err) != accounts.FieldPublicURL || !errors.Is(err, accounts.ErrLastMethod) {
			t.Fatalf("save = %v, want last_method naming public_url", err)
		}
		if v := p.settingsMeta(t, settings.PartSecurity).Version; v != before {
			t.Errorf("the refused save committed: version %d, was %d", v, before)
		}
		if id, _ := p.c.auth.Passkeys(); id != "localhost" {
			t.Errorf("RP ID after the refused save = %q, want localhost", id)
		}
	})
	t.Run("a passkey under the new RP ID counts nothing while the move is unpublished", func(t *testing.T) {
		p, sec := securityHarness(t, domainURL, harnessOptions{})
		p.registerPasskey(t, domainURL)
		local := with(sec, func(s *settings.Security) { s.PublicURL = localURL })
		if _, err := p.trySaveAs(t, local, saveBy{actor: p.ownerActor(t), confirmRPIDMove: true}); err != nil {
			t.Fatalf("moving to localhost: %v", err)
		}
		p.registerPasskey(t, localURL)
		p.noPassword(t, "")
		_, err := p.trySaveAs(t, with(local, func(s *settings.Security) { s.PublicURL = domainURL }),
			saveBy{actor: p.ownerActor(t), confirmRPIDMove: true})
		if refusedField(err) != accounts.FieldPublicURL {
			t.Errorf("save = %v, want last_method naming public_url", err)
		}
	})
	t.Run("a port change keeps the passkeys", func(t *testing.T) {
		p, sec := securityHarness(t, localURL, harnessOptions{})
		p.registerPasskey(t, localURL)
		p.noPassword(t, "")
		p.saveSettings(t, with(sec, func(s *settings.Security) { s.PublicURL = "https://localhost:9200" }))
	})
	t.Run("several shrinking fields name oidc first", func(t *testing.T) {
		p, sec := securityHarness(t, localURL, harnessOptions{})
		p.registerPasskey(t, localURL)
		p.noPassword(t, sec.OIDC.Issuer)
		both := with(sec, func(s *settings.Security) { s.OIDC.Enabled, s.PublicURL = false, domainURL })
		_, err := p.trySaveAs(t, both, saveBy{actor: p.ownerActor(t), confirmRPIDMove: true})
		if refusedField(err) != accounts.FieldOIDC {
			t.Errorf("save = %v, want last_method naming oidc", err)
		}
	})
	for name, edit := range map[string]func(*settings.Security){
		"OIDC off":            func(s *settings.Security) { s.OIDC.Enabled = false },
		"a changed issuer":    func(s *settings.Security) { s.OIDC.Issuer = "https://other-id.example.com" },
		"OIDC off and a move": func(s *settings.Security) { s.OIDC.Enabled, s.PublicURL = false, domainURL },
	} {
		t.Run(name+" with only an OIDC link is refused", func(t *testing.T) {
			p, sec := securityHarness(t, localURL, harnessOptions{})
			p.noPassword(t, sec.OIDC.Issuer)
			if _, err := p.trySaveSettings(t, with(sec, edit)); refusedField(err) != accounts.FieldOIDC {
				t.Errorf("save = %v, want last_method naming oidc", err)
			}
		})
	}
	t.Run("a label change with only an OIDC link is saved", func(t *testing.T) {
		p, sec := securityHarness(t, localURL, harnessOptions{})
		p.noPassword(t, sec.OIDC.Issuer)
		p.saveSettings(t, with(sec, func(s *settings.Security) { s.OIDC.Label = "Authelia" }))
	})
}

func TestSecuritySaveRPIDMove(t *testing.T) {
	p, sec := securityHarness(t, localURL, harnessOptions{})
	p.registerPasskey(t, localURL)
	p.registerPasskey(t, localURL)
	moved := with(sec, func(s *settings.Security) { s.PublicURL = domainURL })
	t.Run("an unconfirmed move is refused naming the passkeys", func(t *testing.T) {
		_, err := p.trySaveSettings(t, moved)
		mv, ok := errors.AsType[*accounts.RPIDMoveError](err)
		if !ok || !errors.Is(err, accounts.ErrRPIDMoves) {
			t.Fatalf("save = %v, want rp_id_moves", err)
		}
		if mv.Passkeys != 2 || mv.From != "localhost" || mv.To != "seadex.example.com" || mv.Off != "" {
			t.Errorf("refusal = %+v, want 2 passkeys from localhost to seadex.example.com", mv)
		}
		if id, _ := p.c.auth.Passkeys(); id != "localhost" {
			t.Errorf("RP ID after the refusal = %q", id)
		}
	})
	t.Run("a move that turns passkeys off names the reason", func(t *testing.T) {
		_, err := p.trySaveSettings(t, with(sec, func(s *settings.Security) { s.PublicURL = "https://192.168.1.10" }))
		mv, ok := errors.AsType[*accounts.RPIDMoveError](err)
		if !ok || mv.To != "" || mv.Off != accounts.PasskeysHostNotDomain {
			t.Errorf("save = %v, want rp_id_moves with passkeys off as host_not_domain", err)
		}
	})
	t.Run("the confirmed move is saved and published", func(t *testing.T) {
		if _, err := p.trySaveAs(t, moved, saveBy{actor: p.ownerActor(t), confirmRPIDMove: true}); err != nil {
			t.Fatalf("confirmed save: %v", err)
		}
		if id, _ := p.c.auth.Passkeys(); id != "seadex.example.com" {
			t.Errorf("RP ID = %q, want seadex.example.com", id)
		}
	})
	t.Run("a move with no passkey under the current ID needs no confirm", func(t *testing.T) {
		p.saveSettings(t, with(moved, func(s *settings.Security) { s.PublicURL = "https://scout.example.com" }))
	})
}

// TestSecuritySaveAndPasswordRemoval pins that the owner, holding one
// passkey and no OIDC link, cannot remove the password, which access keeps
// as the break-glass path, so a save moving the RP ID leaves it a working
// method.
func TestSecuritySaveAndPasswordRemoval(t *testing.T) {
	secure := lanClient
	secure.Secure = true
	p, sec := securityHarness(t, localURL, harnessOptions{})
	p.registerPasskey(t, localURL)
	_, err := p.c.auth.Service().RemovePassword(t.Context(), secure, p.ownerPrincipal(t), access.NewSecret(harnessOwnerPassword))
	if !errors.Is(err, account.ErrOwnerNeedsBreakGlass) {
		t.Errorf("RemovePassword = %v, want account.ErrOwnerNeedsBreakGlass", err)
	}
	if _, err := p.trySaveAs(t, with(sec, func(s *settings.Security) { s.PublicURL = domainURL }), saveBy{actor: p.ownerActor(t), confirmRPIDMove: true}); err != nil {
		t.Errorf("save moving the RP ID: %v", err)
	}
}

// published is what the next operations of each kind see.
type published struct {
	rpID, off string
	timeouts  access.SessionTimeouts
	signIn    error
	oldHost   int
	newHost   int
}

func (p *passHarness) published(t *testing.T) published {
	t.Helper()
	id, off := p.c.auth.Passkeys()
	return published{
		rpID: id, off: off, timeouts: p.c.auth.Authenticator().Timeouts(), signIn: p.passwordSignIn(t),
		oldHost: p.hostAnswer(t, "localhost:9118"), newHost: p.hostAnswer(t, "seadex.example.com"),
	}
}

// hostAnswer is the status of an API read over TLS with no credential
// naming host, through the whole chain: 403 from the host check, 401 from
// the gate past it.
func (p *passHarness) hostAnswer(t *testing.T, host string) int {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+host+"/api/v1/library", http.NoBody)
	p.c.server.Handler().ServeHTTP(w, r)
	return w.Code
}

func samePublished(a, b published) bool {
	return a.rpID == b.rpID && a.off == b.off && a.timeouts == b.timeouts && errors.Is(a.signIn, b.signIn) &&
		a.oldHost == b.oldHost && a.newHost == b.newHost
}

// TestSecuritySaveRefusedSwapsNothing pins that a save refused before its
// commit, or whose commit fails, leaves every published value as it was; a
// failed commit also stops the store's writes.
func TestSecuritySaveRefusedSwapsNothing(t *testing.T) {
	var failSaves atomic.Bool
	fault := harnessOptions{commitFault: func(ctx context.Context) error {
		if op, _ := store.OpOf(ctx); op == settings.OpSave.Name && failSaves.Load() {
			return errors.New("test: the save's commit fails")
		}
		return nil
	}}
	moved := func(s *settings.Security) {
		s.PublicURL, s.SessionIdleMinutes, s.SessionAbsoluteMinutes = domainURL, 90, 600
	}
	for name, tc := range map[string]struct {
		edit func(*settings.Security)
		fail bool
	}{
		"a parser refusal": {edit: func(s *settings.Security) { moved(s); s.PublicURL = "http://seadex.example.com" }},
		"last_method":      {edit: func(s *settings.Security) { moved(s); s.OIDC.Enabled = false }},
		"rp_id_moves":      {edit: moved},
		"a failed commit":  {edit: moved, fail: true},
	} {
		t.Run(name, func(t *testing.T) {
			p, sec := securityHarness(t, localURL, fault)
			switch name {
			case "rp_id_moves":
				p.registerPasskey(t, localURL)
			case "last_method":
				p.noPassword(t, sec.OIDC.Issuer)
			}
			before := p.published(t)
			if before.oldHost == http.StatusForbidden || before.newHost != http.StatusForbidden {
				t.Fatalf("before the save: localhost %d, new host %d", before.oldHost, before.newHost)
			}
			failSaves.Store(tc.fail)
			_, err := p.trySaveSettings(t, with(sec, tc.edit))
			failSaves.Store(false)
			if err == nil {
				t.Fatal("the save committed")
			}
			after := p.published(t)
			if tc.fail {
				// The failed commit stopped the store, so the sign-in's session
				// write is refused; the in-memory values must still be the old ones.
				if !errors.Is(after.signIn, store.ErrStopping) {
					t.Errorf("a sign-in after the failed commit = %v, want store.ErrStopping", after.signIn)
				}
				after.signIn = before.signIn
			}
			if !samePublished(before, after) {
				t.Errorf("published after the refused save = %+v, was %+v", after, before)
			}
		})
	}
}

// TestSecuritySaveEachField pins that each saved field is what the next
// operation reads, and that an operation holding the values from before
// keeps them.
func TestSecuritySaveEachField(t *testing.T) {
	t.Run("the session timeouts", func(t *testing.T) {
		p, sec := securityHarness(t, localURL, harnessOptions{})
		p.saveSettings(t, with(sec, func(s *settings.Security) { s.SessionIdleMinutes = 240 }))
		p.applyRaise(t)
		// Authenticating moves LastActivity, so each session is asked once.
		before, after := p.ownerSession(t, time.Now().Add(-2*time.Hour)), p.ownerSession(t, time.Now().Add(-2*time.Hour))
		if _, err := p.c.auth.Authenticator().Authenticate(idleRequest(t, p, before)); err != nil {
			t.Fatalf("a session idle 2 hours under a 4-hour idle timeout: %v", err)
		}
		p.saveSettings(t, with(sec, func(s *settings.Security) { s.SessionIdleMinutes, s.SessionAbsoluteMinutes = 60, 600 }))
		if got := p.c.auth.Authenticator().Timeouts(); got.Idle != time.Hour || got.Absolute != 10*time.Hour {
			t.Errorf("Timeouts = %+v, want 1h idle and 10h absolute", got)
		}
		if _, err := p.c.auth.Authenticator().Authenticate(idleRequest(t, p, after)); err == nil {
			t.Error("a session idle 2 hours still authenticates under a 1-hour idle timeout")
		}
	})
	t.Run("the public URL", func(t *testing.T) {
		p, sec := securityHarness(t, localURL, harnessOptions{})
		p.saveSettings(t, with(sec, func(s *settings.Security) { s.PublicURL = domainURL }))
		if id, off := p.c.auth.Passkeys(); id != "seadex.example.com" || off != "" {
			t.Errorf("Passkeys() = %q, %q; want seadex.example.com", id, off)
		}
		p.registerPasskey(t, domainURL)
		o, _ := access.ParseOrigin(localURL)
		if _, err := p.c.auth.Service().PasskeyRegisterBegin(t.Context(), lanClient, p.ownerPrincipal(t), o, account.SecondFactorProof{}); err == nil {
			t.Error("a ceremony at the replaced origin began")
		}
		if code := p.hostAnswer(t, "seadex.example.com"); code != http.StatusUnauthorized {
			t.Errorf("a UI request on the new host = %d, want the gate's 401 past the host check", code)
		}
		if code := p.hostAnswer(t, "old.example.com"); code != http.StatusForbidden {
			t.Errorf("a UI request on an unlisted host = %d, want 403", code)
		}
	})
}

func idleRequest(t *testing.T, p *passHarness, c credential) *http.Request {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://192.0.2.10:9118/api/v1/library", http.NoBody)
	c.apply(p, r)
	return r
}

// TestPublicURLSaveKeepsTheSetupToken pins that no admitted host lets a
// setup through without the token: before any account exists, a token-free
// setup from loopback naming the public URL's host is refused before the
// save and after it.
func TestPublicURLSaveKeepsTheSetupToken(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	loopback := netip.MustParseAddr("127.0.0.1")
	client := account.Client{Host: "seadex.example.com", Peer: loopback, Via: access.ViaDirect, Secure: true}
	setUp := func() error {
		_, err := p.c.auth.Service().SetupWithPassword(t.Context(), client,
			account.SetupPassword{Username: "owner", Password: access.NewSecret(harnessOwnerPassword)})
		return err
	}
	if err := setUp(); !errors.Is(err, account.ErrSetupTokenRequired) {
		t.Fatalf("setup before the save = %v, want a token required", err)
	}
	p.saveSettings(t, securityPart(domainURL))
	if err := setUp(); !errors.Is(err, account.ErrSetupTokenRequired) {
		t.Errorf("setup after the save = %v, want a token required", err)
	}
}

// TestPasswordFormStaysWithOIDC pins that the sign-in page's password form,
// which follows GET /api/v1/auth/state's password_login, stays on when the
// owner signs in by an OIDC link too.
func TestPasswordFormStaysWithOIDC(t *testing.T) {
	p, sec := securityHarness(t, localURL, harnessOptions{})
	u := *p.owner(t)
	u.OIDC = access.OIDCIdentity{Issuer: sec.OIDC.Issuer, Subject: "owner-sub"}
	if err := p.c.accounts.UpdateUser(t.Context(), &u); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	p.registerPasskey(t, localURL)
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://localhost:9118/api/v1/auth/state", http.NoBody)
	r.RemoteAddr = "192.0.2.10:50000"
	p.c.server.Handler().ServeHTTP(w, r)
	var st struct {
		PasswordLogin *bool `json:"password_login"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil || st.PasswordLogin == nil {
		t.Fatalf("GET /api/v1/auth/state = %d %s", w.Code, w.Body)
	}
	if !*st.PasswordLogin {
		t.Error("password_login = false with OIDC on and a linked identity")
	}
	if err := p.passwordSignIn(t); err != nil {
		t.Errorf("password sign-in: %v", err)
	}
}
