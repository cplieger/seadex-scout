package accounts_test

import (
	"encoding/base32"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/access/totp"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/accounts/authmount"
	"github.com/cplieger/seadex-scout/internal/settings"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
)

// totpCode is the code of the enrolment key text at step.
func totpCode(t *testing.T, text access.Secret, step int64) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(text.Reveal())
	if err != nil {
		t.Fatalf("the enrolment key is not base32: %v", err)
	}
	return totp.Code(key, step)
}

// switchedOff is the default Security part with the second factor off.
func switchedOff() settings.Security {
	sec := defaultSecurity()
	sec.SecondFactorOff = true
	return sec
}

// switchedOn is the default part naming the provider's multi-factor claim:
// access's CheckRules refuses turning the switch on with none while
// Config.OIDC is set, single sign-on off included.
func switchedOn() settings.Security {
	sec := defaultSecurity()
	sec.OIDC.MultiFactorClaim, sec.OIDC.MultiFactorValues = "amr", []string{"mfa"}
	return sec
}

func TestSetupBindsASecondFactor(t *testing.T) {
	c := compose(t, defaultSecurity())
	svc := c.auth.Service()
	token, err := svc.IssueSetupToken(t.Context(), account.OutOfBand("test"), 0)
	if err != nil {
		t.Fatal(err)
	}
	in, err := svc.SetupWithPassword(t.Context(), secure,
		account.SetupPassword{Token: token, Username: "owner", Password: access.NewSecret(ownerPassword)})
	if err != nil {
		t.Fatalf("SetupWithPassword: %v", err)
	}
	if in.Pending == nil || in.Pending.Next != account.NextEnrol {
		t.Fatalf("setup answered %+v, want a pending enrolment", in)
	}
	if n, err := c.store.UserCount(t.Context()); err != nil || n != 0 {
		t.Fatalf("users before the enrolment binds = %d, %v; want none", n, err)
	}
	enrol, err := svc.PendingTOTPBegin(t.Context(), secure, in.Pending.Ticket)
	if err != nil {
		t.Fatalf("PendingTOTPBegin: %v", err)
	}
	done, err := svc.PendingTOTPFinish(t.Context(), secure, in.Pending.Ticket, totpCode(t, enrol.Text, totp.Step(time.Now())))
	if err != nil {
		t.Fatalf("PendingTOTPFinish: %v", err)
	}
	if done.SignedIn.User == nil || done.SignedIn.RecoveryCode.Reveal() == "" {
		t.Errorf("the binding answered %+v, want the owner signed in with a recovery code", done.SignedIn)
	}
	if n, _ := c.store.UserCount(t.Context()); n != 1 {
		t.Errorf("users once the factor binds = %d, want 1", n)
	}
}

func TestSecondFactorSignIn(t *testing.T) {
	t.Run("a password sign-in answers the code step", func(t *testing.T) {
		c := compose(t, defaultSecurity())
		c.setUp(t)
		in, err := c.auth.Service().PasswordLogin(t.Context(), secure,
			account.Credentials{Username: "owner", Password: access.NewSecret(ownerPassword)})
		if err != nil {
			t.Fatalf("PasswordLogin: %v", err)
		}
		if in.Pending == nil || in.Pending.Next != account.NextSecondFactor {
			t.Fatalf("sign-in answered %+v, want the second-factor step", in)
		}
		done, err := c.auth.Service().SignInWithCode(t.Context(), secure, in.Pending.Ticket, c.nextCode(t))
		if err != nil || done.SignedIn.User == nil {
			t.Errorf("SignInWithCode = %+v, %v; want signed in", done, err)
		}
	})
	t.Run("the only authenticator app is not removable while the switch is on", func(t *testing.T) {
		c := compose(t, defaultSecurity())
		owner := c.setUp(t)
		err := c.auth.Service().RemoveTOTP(t.Context(), secure, owner, c.proof(t))
		if !errors.Is(err, account.ErrLastSecondFactor) {
			t.Errorf("RemoveTOTP = %v, want account.ErrLastSecondFactor", err)
		}
	})
	t.Run("with the switch off a password signs in alone", func(t *testing.T) {
		c := compose(t, switchedOff())
		if r := accounts.RulesOf(c.auth); r.RequireSecondFactor || r.DisableTOTP {
			t.Errorf("published RequireSecondFactor %t DisableTOTP %t, want false and false", r.RequireSecondFactor, r.DisableTOTP)
		}
		if owner := c.setUp(t); owner.User == nil {
			t.Error("setup with the switch off signed no owner in")
		}
	})
}

// turnOn runs the Security save turning the switch on as the owner
// principal, before and inside its transaction, committing nothing.
func turnOn(t *testing.T, c *composition, owner access.Principal) error {
	t.Helper()
	prior, next := switchedOff(), switchedOn()
	next.PublicURL = prior.PublicURL
	cand, err := c.auth.PrepareSecurity(t.Context(), &next, &prior, owner)
	if err != nil {
		return err
	}
	errRollback := errors.New("test: roll back")
	err = c.st.Write(t.Context(), settings.OpSave, func(tx *store.Tx) error {
		if err := c.applyPart(tx, &next); err != nil {
			return err
		}
		if err := c.auth.CheckSecurity(t.Context(), tx, owner.User.ID, &prior, cand, false); err != nil {
			return err
		}
		return errRollback
	})
	if errors.Is(err, errRollback) {
		return nil
	}
	return err
}

func TestTurningTheSwitchOn(t *testing.T) {
	t.Run("an owner holding no second factor is refused", func(t *testing.T) {
		c := compose(t, switchedOff())
		owner := c.setUp(t)
		if err := turnOn(t, c, owner); !errors.Is(err, account.ErrEnableWithoutSecondFactor) {
			t.Errorf("turning it on = %v, want account.ErrEnableWithoutSecondFactor", err)
		}
	})
	t.Run("a passkey with no authenticator app or recovery code is refused by access's break-glass rule", func(t *testing.T) {
		sec := switchedOff()
		sec.PublicURL = "https://localhost:9118"
		c := compose(t, sec)
		owner := c.setUp(t)
		registerPasskey(t, c, owner, "https://localhost:9118")
		err := turnOn(t, c, owner)
		if re, ok := errors.AsType[*account.RulesError](err); !ok || re.Field != "RequireSecondFactor" {
			t.Fatalf("turning it on = %v, want a *account.RulesError on RequireSecondFactor", err)
		}
	})
	t.Run("an authenticator app passes", func(t *testing.T) {
		c := compose(t, switchedOff())
		owner := c.setUp(t)
		svc := c.auth.Service()
		enrol, err := svc.BeginTOTP(t.Context(), owner)
		if err != nil {
			t.Fatalf("BeginTOTP: %v", err)
		}
		if _, err := svc.FinishTOTP(t.Context(), secure, owner, account.TOTPFinish{Ticket: enrol.Ticket, Code: totpCode(t, enrol.Text, totp.Step(time.Now()))}); err != nil {
			t.Fatalf("FinishTOTP: %v", err)
		}
		if err := turnOn(t, c, owner); err != nil {
			t.Errorf("turning it on with an authenticator app = %v, want nil", err)
		}
	})
}

func TestSecondFactorRoutesMounted(t *testing.T) {
	for _, name := range []string{
		"authLoginCode", "authLoginRecoveryCode", "authLoginSecondPasskeyBegin", "authLoginSecondPasskeyFinish",
		"authPendingTOTPBegin", "authPendingTOTPFinish", "authPendingPasskeyBegin", "authPendingPasskeyFinish",
		"authStepUpCode", "authTOTPBegin", "authTOTPFinish", "authTOTPRemove", "authRecoveryCodeRegenerate",
	} {
		if authmount.Of(name) != authmount.Mounted {
			t.Errorf("%s is not mounted", name)
		}
	}
	for _, name := range []string{"authPasswordRemove", "authOIDCStartRecover"} {
		if authmount.Of(name) != authmount.NotMounted {
			t.Errorf("%s is mounted", name)
		}
	}
}

// outsideSignIns records the composition's outside sign-in reports.
type outsideSignIns struct {
	got []string
	mu  sync.Mutex
}

func (o *outsideSignIns) report(username string) {
	o.mu.Lock()
	o.got = append(o.got, username)
	o.mu.Unlock()
}

func TestOutsideSignInReported(t *testing.T) {
	rec := &outsideSignIns{}
	c := composeWith(t, switchedOff(), composeConfig{
		deps: func(d *accounts.Deps) { d.OutsideSignIn = rec.report },
	})
	_, audit := accounts.HooksOf(c.auth)
	r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/password", nil)
	for _, ip := range []string{"192.168.1.5", "::1", "203.0.113.5", "100.64.1.5", "::ffff:10.0.0.2"} {
		audit(r, access.AuditEvent{Kind: "login.success", Success: true, Username: "u-" + ip, IP: ip, Method: access.MethodPassword})
	}
	audit(r, access.AuditEvent{Kind: "login.failure", Username: "refused", IP: "203.0.113.9", Method: access.MethodPassword})
	audit(r, access.AuditEvent{Kind: "stepup.success", Success: true, Username: "stepped", IP: "203.0.113.9", Method: access.MethodPassword})
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if want := []string{"u-203.0.113.5", "u-100.64.1.5"}; !slices.Equal(rec.got, want) {
		t.Errorf("outside sign-ins = %v, want %v", rec.got, want)
	}
}

// weakSession writes a password session of owner's, signed in now, whose
// sign-in proved no second factor, and answers its token and ID.
func weakSession(t *testing.T, c *composition, owner access.Principal) (token access.Secret, id string) {
	t.Helper()
	token, hash := access.GenerateSessionToken()
	now := time.Now()
	s := access.Session{
		CreatedAt: now, LastActivity: now, AuthTime: now, ID: access.HexSHA256(token.Reveal())[:32],
		TokenHash: hash, AuthMethod: access.MethodPassword, UserID: owner.User.ID,
	}
	if err := c.store.CreateSession(t.Context(), &s); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return token, s.ID
}

// TestWeakSessionsEndUnderTheSwitch: a password-only session answers while
// the switch is off and stops once it is on; access's sweep ends it,
// journals the revocation as the second-factor rule's, and the drain closes
// its streams.
func TestWeakSessionsEndUnderTheSwitch(t *testing.T) {
	rec := &closes{}
	c := composeWith(t, defaultSecurity(), composeConfig{
		opts: accounts.TestOptions{CleanupInterval: 20 * time.Millisecond}, closers: []accounts.Closer{rec},
	})
	owner := c.setUp(t)
	c.publish(t, switchedOff())
	token, id := weakSession(t, c, owner)
	if !authenticates(c, token) {
		t.Fatal("a password-only session is refused with the switch off")
	}
	c.publish(t, switchedOn())
	if authenticates(c, token) {
		t.Error("a password-only session authenticates with the switch on")
	}
	eventually(t, "the sweep closing the password-only session", func() bool {
		sessions, _ := rec.closed()
		return slices.Contains(sessions, id)
	})
	entries, err := c.store.ListLog(t.Context(), account.LogRange{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(entries, func(e account.LogEntry) bool {
		return e.Event.Kind == account.EventUserSessionsRevoked && e.Detail == "second_factor_rule" && slices.Contains(e.Event.SessionIDs, id)
	}) {
		t.Errorf("the security log holds no user_sessions_revoked second_factor_rule entry for %s", id)
	}
}
