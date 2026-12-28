package main

import (
	"crypto/tls"
	"encoding/base32"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesstest"
	"github.com/cplieger/access/account"
	"github.com/cplieger/access/totp"
	"github.com/cplieger/go/errcode"
	"github.com/cplieger/seadex-scout/internal/accounts/authmount"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// enrol finishes the owner's pending setup ticket by binding a new
// authenticator app, spending the window's oldest step, and answers the
// signed-in owner.
func (p *passHarness) enrol(t harnessT, c account.Client, ticket access.Secret) account.SignedIn {
	t.Helper()
	svc := p.c.auth.Service()
	begin, err := svc.PendingTOTPBegin(t.Context(), c, ticket)
	if err != nil {
		t.Fatalf("PendingTOTPBegin: %v", err)
	}
	p.totpKey, p.totpStep = begin.Text, totp.Step(time.Now())-totp.Skew
	done, err := svc.PendingTOTPFinish(t.Context(), c, ticket, totpCode(t, begin.Text, p.totpStep))
	if err != nil {
		t.Fatalf("PendingTOTPFinish: %v", err)
	}
	return done.SignedIn
}

// nextCode is the owner's oldest unspent authenticator code still in the
// window. The enrolment spends the window's oldest step, so a test has two
// more codes per 30 s; it fails when the window holds none.
func (p *passHarness) nextCode(t harnessT) string {
	t.Helper()
	now := totp.Step(time.Now())
	p.totpStep = max(p.totpStep+1, now-totp.Skew)
	if p.totpStep > now+totp.Skew {
		t.Fatal("every authenticator code in the window is spent")
	}
	return totpCode(t, p.totpKey, p.totpStep)
}

// proof is a second-factor proof by nextCode, none while the owner bound no
// authenticator app.
func (p *passHarness) proof(t harnessT) account.SecondFactorProof {
	t.Helper()
	if p.totpKey.Reveal() == "" {
		return account.SecondFactorProof{}
	}
	return account.ProofCode(p.nextCode(t))
}

func totpCode(t harnessT, text access.Secret, step int64) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(text.Reveal())
	if err != nil {
		t.Fatalf("the enrolment key is not base32: %v", err)
	}
	return totp.Code(key, step)
}

// securityOff is the default Security part behind publicURL with the second
// factor off, naming the provider's multi-factor claim: access's
// CheckRules refuses turning the switch on with none while Config.OIDC is
// set, single sign-on off included.
func securityOff(publicURL string) *settings.Security {
	sec := settings.DefaultOf[settings.Security]()
	sec.PublicURL, sec.SecondFactorOff = publicURL, true
	sec.OIDC.MultiFactorClaim, sec.OIDC.MultiFactorValues = "amr", []string{"mfa"}
	return &sec
}

// requireSecondFactor sends the Security save turning the switch on over
// sec as the owner's session.
func (p *passHarness) requireSecondFactor(t *testing.T, sec *settings.Security) *httptest.ResponseRecorder {
	t.Helper()
	return p.requireSecondFactorAs(t, p.ownerSession(t, time.Now()), sec)
}

// requireSecondFactorAs is requireSecondFactor sent with c.
func (p *passHarness) requireSecondFactorAs(t *testing.T, c credential, sec *settings.Security) *httptest.ResponseRecorder {
	t.Helper()
	body := wire.SecuritySave{
		PublicURL: sec.PublicURL, RequireSecondFactor: true,
		SessionIdleMinutes: wire.SafeInt(sec.SessionIdleMinutes), SessionAbsoluteMinutes: wire.SafeInt(sec.SessionAbsoluteMinutes),
		OIDC: wire.OIDCSave{
			Issuer: sec.OIDC.Issuer, ClientID: sec.OIDC.ClientID, Label: sec.OIDC.Label, Enabled: sec.OIDC.Enabled,
			MultiFactorClaim: sec.OIDC.MultiFactorClaim, MultiFactorValues: sec.OIDC.MultiFactorValues,
		},
	}
	version := p.settingsMeta(t, settings.PartSecurity).Version
	return p.putVersioned(t, c, "/api/v1/settings/security", version,
		partBody(t, settings.PartSecurity, body))
}

// wantRefusal fails t unless w is status and code for reason, naming
// require_second_factor when onField, with the switch still off.
func (p *passHarness) wantRefusal(t *testing.T, w *httptest.ResponseRecorder, status int, code errcode.Code, reason string, onField bool) {
	t.Helper()
	env := envelopeOf(w)
	if w.Code != status || env.Code != code || env.Reason != reason {
		t.Errorf("save = %d %s, want %d %s reason %q", w.Code, w.Body, status, code, reason)
	}
	if onField && (len(env.Fields) != 1 || env.Fields[0].Path != "require_second_factor") {
		t.Errorf("fields = %+v, want require_second_factor", env.Fields)
	}
	if !onField && len(env.Fields) != 0 {
		t.Errorf("fields = %+v, want none: the whole save is refused", env.Fields)
	}
	if p.securityRead(t).RequireSecondFactor {
		t.Error("the refused save turned the switch on")
	}
}

func TestRequireSecondFactorSave(t *testing.T) {
	t.Run("an owner with no second factor is refused", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		sec := securityOff(localURL)
		p.saveSettings(t, sec)
		p.owner(t)
		p.wantRefusal(t, p.requireSecondFactor(t, sec), http.StatusForbidden,
			errcode.Code("auth_second_factor_required"), "enable_without_second_factor", true)
	})
	t.Run("an owner with only a passkey is refused owner_needs_break_glass", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		sec := securityOff(localURL)
		p.saveSettings(t, sec)
		p.owner(t)
		p.registerPasskey(t, localURL)
		p.wantRefusal(t, p.requireSecondFactor(t, sec), http.StatusConflict, errcode.Code("auth_last_method"), "owner_needs_break_glass", true)
	})
	t.Run("a session whose last proof is a code step-up is refused full_sign_in", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		p.owner(t)
		sec := securityOff(localURL)
		p.saveSettings(t, sec)
		now := time.Now()
		stepped := p.sessionOf(t, func(s *access.Session) { s.AuthTime, s.StepUpTime = now.Add(-time.Hour), now })
		p.wantRefusal(t, p.requireSecondFactorAs(t, stepped, sec), http.StatusForbidden,
			errcode.Code("auth_recent_auth_required"), "full_sign_in", false)
	})
	t.Run("an admin key is refused person_required", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		sec := securityOff(localURL)
		p.saveSettings(t, sec)
		key := p.ownerKey(t, wirespec.ScopeAdmin)
		p.wantRefusal(t, p.requireSecondFactorAs(t, key, sec), http.StatusForbidden, wire.CodePersonRequired, "security_part", false)
	})
}

func TestSecondFactorOffDegradesCredentials(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	credentials := func() (wire.Component, bool) {
		var h wire.Health
		p.readAPI(t, owner, "/api/v1/health", &h)
		for _, c := range h.Components {
			if c.Kind == wire.ComponentCredentials {
				return c, true
			}
		}
		return wire.Component{}, false
	}
	if c, ok := credentials(); ok && c.State != wire.HealthOK {
		t.Fatalf("credentials with the switch on = %s %s, want ok", c.State, c.Reason)
	}
	p.saveSettings(t, securityOff(""))
	if c, _ := credentials(); c.State != wire.HealthDegraded || c.Reason != "second_factor_off" {
		t.Errorf("credentials with the switch off = %s %s, want degraded second_factor_off", c.State, c.Reason)
	}
	if w := p.requireSecondFactor(t, securityOff("")); w.Code != http.StatusOK {
		t.Fatalf("turning the switch back on = %d %s", w.Code, w.Body)
	}
	if c, _ := credentials(); c.State != wire.HealthOK {
		t.Errorf("credentials with the switch back on = %s %s, want ok", c.State, c.Reason)
	}
}

func TestPasswordRemoveNotMounted(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	w := p.serveDaemon(httptest.NewRequest(http.MethodDelete, "https://192.0.2.10:9118/api/v1/auth/password", nil))
	if env := envelopeOf(w); w.Code != http.StatusNotFound || env.Code != wire.CodeNotFound {
		t.Errorf("DELETE /api/v1/auth/password = %d %s, want 404 not_found", w.Code, w.Body)
	}
}

// signInFromOutside signs the owner in over TLS from 203.0.113.5 and
// answers the credentials detail once it names an outside sign-in, or after
// 5 s.
func (p *passHarness) signInFromOutside(t *testing.T) wire.HealthDetail {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "https://192.0.2.10:9118/api/v1/auth/login/password",
		strings.NewReader(`{"username":"owner","password":"`+harnessOwnerPassword+`"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.RemoteAddr, r.TLS = "203.0.113.5:1234", &tls.ConnectionState{}
	if w := p.serveDaemon(r); w.Code != http.StatusOK {
		t.Fatalf("sign-in from 203.0.113.5 = %d %s", w.Code, w.Body)
	}
	deadline := time.Now().Add(5 * time.Second)
	d := p.credentialsDetail(t)
	for d.Component.Reason != "second_factor_off_public" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		d = p.credentialsDetail(t)
	}
	return d
}

func (p *passHarness) credentialsDetail(t *testing.T) wire.HealthDetail {
	t.Helper()
	var d wire.HealthDetail
	p.readAPI(t, p.ownerSession(t, time.Now()), "/api/v1/health/credentials", &d)
	return d
}

// TestOutsideSignInWhileOff signs the owner in over TLS from a public
// address with the switch off: the credentials component is
// second_factor_off_public and names the account.
func TestOutsideSignInWhileOff(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.saveSettings(t, securityOff(""))
	p.owner(t)
	d := p.signInFromOutside(t)
	if d.Component.State != wire.HealthDegraded || d.Credentials == nil || d.Credentials.OutsideSignIn != "owner" {
		t.Fatalf("credentials = %s %s %+v, want degraded second_factor_off_public naming owner", d.Component.State, d.Component.Reason, d.Credentials)
	}
}

// TestSwitchOnStoredElsewhereClearsOutsideSignIn: the switch turned on by a
// write other than the Security save, as a restore of the user namespace
// is, clears the named account at the next credentials observation.
func TestSwitchOnStoredElsewhereClearsOutsideSignIn(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.saveSettings(t, securityOff(""))
	p.owner(t)
	if d := p.signInFromOutside(t); d.Credentials == nil || d.Credentials.OutsideSignIn != "owner" {
		t.Fatalf("credentials after the outside sign-in = %s %+v, want owner named", d.Component.Reason, d.Credentials)
	}
	on := settings.DefaultOf[settings.Security]()
	version := p.settingsMeta(t, settings.PartSecurity).Version
	now := p.clock.now()
	err := p.c.db.db.Write(t.Context(), settings.OpSave, func(tx *store.Tx) error {
		if _, err := p.deps.schema.settings.Apply(tx, &on, version, now); err != nil {
			return err
		}
		_, err := p.deps.schema.health.ObserveFeedRefusals(tx, false, now)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if d := p.credentialsDetail(t); d.Component.State != wire.HealthOK || (d.Credentials != nil && d.Credentials.OutsideSignIn != "") {
		t.Errorf("credentials with the switch on = %s %s %+v, want ok naming no account", d.Component.State, d.Component.Reason, d.Credentials)
	}
}

// sessionOf writes an owner's browser session as ownerSession does, created,
// signed in and last active now, after edit changes it.
func (p *passHarness) sessionOf(t harnessT, edit func(*access.Session)) credential {
	t.Helper()
	owner := p.owner(t)
	token, hash := access.GenerateSessionToken()
	now := time.Now()
	s := access.Session{
		CreatedAt: now, LastActivity: now, AuthTime: now, ID: access.HexSHA256(token.Reveal())[:32],
		TokenHash: hash, AuthMethod: access.MethodPassword, UserID: owner.ID, MultiFactor: true,
	}
	edit(&s)
	if err := p.c.accounts.CreateSession(t.Context(), &s); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return credential{session: token, hash: hash}
}

// passkeysAs is GET /api/v1/auth/passkeys as c through the daemon's listener.
func (p *passHarness) passkeysAs(t *testing.T, c credential) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://192.0.2.10:9118"+authmount.Prefix+"/passkeys", http.NoBody)
	c.apply(p, r)
	return p.serveDaemon(r)
}

// wantSessionExpired fails t unless c's request answers 401
// auth_session_expired.
func (p *passHarness) wantSessionExpired(t *testing.T, c credential, what string) {
	t.Helper()
	if w := p.passkeysAs(t, c); w.Code != http.StatusUnauthorized || envelopeOf(w).Code != wire.CodeAuthSessionExpired {
		t.Errorf("%s = %d %s, want 401 auth_session_expired", what, w.Code, w.Body)
	}
}

// wantServed fails t unless c's request answers 200.
func (p *passHarness) wantServed(t *testing.T, c credential, what string) {
	t.Helper()
	if w := p.passkeysAs(t, c); w.Code != http.StatusOK {
		t.Errorf("%s = %d %s, want 200", what, w.Code, w.Body)
	}
}

func TestSessionMultiFactorUnderTheSwitch(t *testing.T) {
	t.Run("with the switch on a session that proved one factor ends and one that proved two is served", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		weak := p.sessionOf(t, func(s *access.Session) { s.MultiFactor = false })
		p.wantSessionExpired(t, weak, "a one-factor session")
		p.wantServed(t, p.sessionOf(t, func(*access.Session) {}), "a two-factor session")
	})
	t.Run("a one-factor session answers until the save turning the switch on", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		p.owner(t)
		sec := securityOff(localURL)
		p.saveSettings(t, sec)
		weak, full := p.sessionOf(t, func(s *access.Session) { s.MultiFactor = false }), p.sessionOf(t, func(*access.Session) {})
		p.wantServed(t, weak, "a one-factor session with the switch off")
		if w := p.requireSecondFactorAs(t, full, sec); w.Code != http.StatusOK {
			t.Fatalf("turning the switch on = %d %s", w.Code, w.Body)
		}
		p.wantSessionExpired(t, weak, "the one-factor session with the switch on")
		p.wantServed(t, full, "the two-factor session that saved")
	})
}

// securityBody is sec as a Security save's body with the single sign-on
// multi-factor claim and values set, as a client sends them.
func securityBody(t *testing.T, sec *settings.Security, claim string, values []string) string {
	t.Helper()
	oidc := map[string]any{
		"issuer": sec.OIDC.Issuer, "client_id": sec.OIDC.ClientID, "label": sec.OIDC.Label, "enabled": sec.OIDC.Enabled,
		"multi_factor_claim": claim, "multi_factor_values": values,
	}
	return partBody(t, settings.PartSecurity, map[string]any{
		"public_url": sec.PublicURL, "oidc": oidc, "require_second_factor": !sec.SecondFactorOff,
		"session_idle_minutes": sec.SessionIdleMinutes, "session_absolute_minutes": sec.SessionAbsoluteMinutes,
	})
}

func TestOIDCMultiFactorSetting(t *testing.T) {
	t.Run("a claim other than amr or acr is settings_invalid on oidc.multi_factor_claim", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		owner := p.ownerSession(t, time.Now())
		sec := settings.DefaultOf[settings.Security]()
		version := p.settingsMeta(t, settings.PartSecurity).Version
		w := p.putVersioned(t, owner, "/api/v1/settings/security", version, securityBody(t, &sec, "groups", []string{"mfa"}))
		env := envelopeOf(w)
		if w.Code != http.StatusUnprocessableEntity || env.Code != wire.CodeSettingsInvalid ||
			len(env.Fields) != 1 || env.Fields[0].Path != "oidc.multi_factor_claim" || env.Fields[0].Code != errcode.FieldMalformed {
			t.Errorf("save = %d %s, want 422 settings_invalid on oidc.multi_factor_claim malformed", w.Code, w.Body)
		}
	})
	t.Run("values with no claim are settings_invalid required on oidc.multi_factor_claim", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		owner := p.ownerSession(t, time.Now())
		sec := settings.DefaultOf[settings.Security]()
		sec.SecondFactorOff = true
		version := p.settingsMeta(t, settings.PartSecurity).Version
		w := p.putVersioned(t, owner, "/api/v1/settings/security", version, securityBody(t, &sec, "", []string{"mfa"}))
		env := envelopeOf(w)
		if w.Code != http.StatusUnprocessableEntity || env.Code != wire.CodeSettingsInvalid || len(env.Fields) != 1 ||
			env.Fields[0].Path != "oidc.multi_factor_claim" || env.Fields[0].Code != errcode.FieldRequired {
			t.Errorf("save = %d %s, want 422 settings_invalid on oidc.multi_factor_claim required", w.Code, w.Body)
		}
	})
	t.Run("a claim with no values is settings_invalid required on oidc.multi_factor_values", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		owner := p.ownerSession(t, time.Now())
		sec := settings.DefaultOf[settings.Security]()
		version := p.settingsMeta(t, settings.PartSecurity).Version
		w := p.putVersioned(t, owner, "/api/v1/settings/security", version, securityBody(t, &sec, "amr", nil))
		env := envelopeOf(w)
		if w.Code != http.StatusUnprocessableEntity || env.Code != wire.CodeSettingsInvalid ||
			len(env.Fields) != 1 || env.Fields[0].Path != "oidc.multi_factor_values" || env.Fields[0].Code != "required" {
			t.Errorf("save = %d %s, want 422 settings_invalid on oidc.multi_factor_values required", w.Code, w.Body)
		}
	})
	t.Run("the Security read says single sign-on is held while the claim is empty", func(t *testing.T) {
		idp := accesstest.NewIdP(t, accesstest.IdPOptions{})
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{oidc: idp.Client().Transport})
		p.saveSettings(t, with(idpPart(idp, localURL), func(s *settings.Security) { s.OIDC.MultiFactorClaim, s.OIDC.MultiFactorValues = "", nil }))
		w := p.call(t, p.ownerSession(t, time.Now()), http.MethodGet, "/api/v1/settings/security", nil)
		var got struct {
			Security map[string]json.RawMessage `json:"security"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/settings/security = %d %s", w.Code, w.Body)
		}
		if held := string(got.Security["oidc_held"]); held != `"oidc_multi_factor_unset"` {
			t.Errorf("oidc_held = %s, want \"oidc_multi_factor_unset\"", held)
		}
	})
}

// TestOIDCHeldIsAccessHold: with single sign-on on, the Security read's
// oidc_held names the hold exactly when access's sign-in start answers
// account.ErrOIDCMultiFactorUnset for the same stored part.
func TestOIDCHeldIsAccessHold(t *testing.T) {
	for _, c := range []struct {
		name   string
		claim  string
		values []string
		off    bool
	}{
		{name: "switch on, claim set", claim: "amr", values: []string{"mfa"}},
		{name: "switch on, claim empty"},
		{name: "switch off, claim set", off: true, claim: "amr", values: []string{"mfa"}},
		{name: "switch off, claim empty", off: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			idp := accesstest.NewIdP(t, accesstest.IdPOptions{})
			p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{oidc: idp.Client().Transport})
			p.saveSettings(t, with(idpPart(idp, localURL), func(s *settings.Security) {
				s.SecondFactorOff, s.OIDC.MultiFactorClaim, s.OIDC.MultiFactorValues = c.off, c.claim, c.values
			}))
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, localURL+"/api/v1/auth/oidc/start/signin", nil)
			_, err := p.c.auth.Service().OIDCStart(lanClient, httptest.NewRecorder(), r, "/")
			accessHolds := errors.Is(err, account.ErrOIDCMultiFactorUnset)
			if held := p.securityRead(t).OIDCHeld; (held != "") != accessHolds {
				t.Errorf("oidc_held = %q, OIDCStart = %v: the read and access disagree on the hold", held, err)
			}
		})
	}
}

func TestMethodReenableNotMounted(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	w := p.serveDaemon(httptest.NewRequest(http.MethodPost, "https://192.0.2.10:9118/api/v1/auth/me/methods/password/reenable", nil))
	if env := envelopeOf(w); w.Code != http.StatusNotFound || env.Code != wire.CodeNotFound {
		t.Errorf("POST /api/v1/auth/me/methods/password/reenable = %d %s, want 404 not_found", w.Code, w.Body)
	}
}
