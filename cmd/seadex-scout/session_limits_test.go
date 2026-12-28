package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/seadex-scout/internal/accounts/authmount"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// agedSession writes a full browser session of the owner's created age ago
// and last active idle ago, holding caps as the limits in force at its
// sign-in (zero for none).
func (p *passHarness) agedSession(t *testing.T, age, idle time.Duration, caps access.SessionTimeouts) credential {
	t.Helper()
	owner := p.owner(t)
	token, hash := access.GenerateSessionToken()
	now := time.Now()
	s := access.Session{
		CreatedAt: now.Add(-age), LastActivity: now.Add(-idle), AuthTime: now.Add(-age),
		ID: access.HexSHA256(token.Reveal())[:32], TokenHash: hash, AuthMethod: access.MethodPassword, UserID: owner.ID,
		MultiFactor: true, IdleCap: caps.Idle, AbsoluteCap: caps.Absolute,
	}
	if err := p.c.accounts.CreateSession(t.Context(), &s); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return credential{session: token, hash: hash}
}

func (p *passHarness) sessionStored(t *testing.T, c credential) bool {
	t.Helper()
	_, found, err := p.c.accounts.SessionByHash(t.Context(), c.hash)
	if err != nil {
		t.Fatalf("SessionByHash: %v", err)
	}
	return found
}

// applyRaise authenticates a fresh session, the first verification after a
// raise, which applies it once access's sweep under the old limits commits.
func (p *passHarness) applyRaise(t *testing.T) {
	t.Helper()
	if _, err := p.c.auth.Authenticator().Authenticate(idleRequest(t, p, p.ownerSession(t, time.Now()))); err != nil {
		t.Fatalf("a fresh session: %v", err)
	}
}

// limits is the default Security part with the session limits idle and
// absolute, in minutes, and the second factor off when off is set.
func limits(idle, absolute int, off bool) *settings.Security {
	sec := settings.DefaultOf[settings.Security]()
	sec.SessionIdleMinutes, sec.SessionAbsoluteMinutes, sec.SecondFactorOff = idle, absolute, off
	return &sec
}

func TestSessionLimits(t *testing.T) {
	t.Run("a session idle for 61 minutes under the default part answers auth_session_expired", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		live, idle := p.agedSession(t, 59*time.Minute, 59*time.Minute, access.SessionTimeouts{}), p.agedSession(t, 61*time.Minute, 61*time.Minute, access.SessionTimeouts{})
		if _, err := p.c.auth.Authenticator().Authenticate(idleRequest(t, p, live)); err != nil {
			t.Errorf("a session idle for 59 minutes: %v", err)
		}
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://192.0.2.10:9118"+authmount.Prefix+"/passkeys", http.NoBody)
		idle.apply(p, r)
		w := p.serveDaemon(r)
		if env := envelopeOf(w); w.Code != http.StatusUnauthorized || env.Code != wire.CodeAuthSessionExpired {
			t.Errorf("= %d %s, want 401 auth_session_expired", w.Code, w.Body)
		}
	})
	t.Run("a session signed in before raising idle from 1 hour to 4 hours still ends at 1 hour", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		p.saveSettings(t, limits(60, 1440, false))
		before := len(p.securityEntries(t))
		p.saveSettings(t, limits(240, 1440, false))
		p.applyRaise(t)
		old := p.agedSession(t, 2*time.Hour, 2*time.Hour, access.SessionTimeouts{Idle: time.Hour, Absolute: 24 * time.Hour})
		raised := p.agedSession(t, 2*time.Hour, 2*time.Hour, access.SessionTimeouts{Idle: 4 * time.Hour, Absolute: 24 * time.Hour})
		if _, err := p.c.auth.Authenticator().Authenticate(idleRequest(t, p, old)); err == nil {
			t.Error("a session signed in under the 1-hour idle limit authenticates 2 hours idle after the raise")
		}
		if _, err := p.c.auth.Authenticator().Authenticate(idleRequest(t, p, raised)); err != nil {
			t.Errorf("a session signed in under the raised limit, 2 hours idle: %v", err)
		}
		sameAppended(t, p.securityEntries(t)[before:],
			appended{"seadexscout.session_limits_changed", "idle 60 -> 240 minutes, absolute 1440 -> 1440 minutes"},
		)
	})
	t.Run("a session signed in before raising absolute from 24 hours to 48 hours still ends at 24 hours", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		p.saveSettings(t, limits(60, 1440, false))
		p.saveSettings(t, limits(60, 2880, false))
		p.applyRaise(t)
		old := p.agedSession(t, 25*time.Hour, time.Minute, access.SessionTimeouts{Idle: time.Hour, Absolute: 24 * time.Hour})
		if _, err := p.c.auth.Authenticator().Authenticate(idleRequest(t, p, old)); err == nil {
			t.Error("a session signed in under the 24-hour absolute limit authenticates at 25 hours after the raise")
		}
	})
	t.Run("a save that raises neither limit ends no session", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		p.saveSettings(t, limits(60, 1440, false))
		expired := p.agedSession(t, 2*time.Hour, 2*time.Hour, access.SessionTimeouts{})
		before := len(p.securityEntries(t))
		p.saveSettings(t, limits(45, 1440, false))
		if !p.sessionStored(t, expired) {
			t.Error("a save lowering the idle limit ended a session")
		}
		sameAppended(t, p.securityEntries(t)[before:],
			appended{"seadexscout.session_limits_changed", "idle 60 -> 45 minutes, absolute 1440 -> 1440 minutes"},
		)
	})
	t.Run("turning the second factor off at 4 hours idle stores 1 hour and logs both", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		p.saveSettings(t, limits(240, 1440, false))
		p.owner(t)
		before := len(p.securityEntries(t))
		saved := p.saveSettings(t, limits(240, 1440, true))
		if got := saved.Part.(*settings.Security); got.SessionIdleMinutes != 60 || !got.SecondFactorOff {
			t.Errorf("saved = %d idle minutes, second factor off %v; want 60 and off", got.SessionIdleMinutes, got.SecondFactorOff)
		}
		if got := p.c.auth.Authenticator().Timeouts(); got.Idle != time.Hour {
			t.Errorf("the next verification's idle timeout = %v, want 1h", got.Idle)
		}
		sameAppended(t, p.securityEntries(t)[before:],
			appended{"seadexscout.second_factor_changed", "required -> off"},
			appended{"seadexscout.session_limits_changed", "idle 240 -> 60 minutes, absolute 1440 -> 1440 minutes"},
		)
	})
	t.Run("a save of 2 hours idle with the second factor off is refused", func(t *testing.T) {
		p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
		p.saveSettings(t, limits(60, 1440, true))
		_, err := p.trySaveSettings(t, limits(120, 1440, true))
		inv, ok := errors.AsType[*settings.InvalidError](err)
		if !ok || len(inv.Fields) != 1 || inv.Fields[0].Path != "session_idle_minutes" || inv.Fields[0].Code != settings.CodeOutOfRange {
			t.Fatalf("save = %v, want session_idle_minutes out_of_range", err)
		}
	})
}
