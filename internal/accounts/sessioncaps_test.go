package accounts_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesstest"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/seadex-scout/internal/accounts"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
	"github.com/cplieger/seadex-scout/internal/settings"
)

var opAgeSessions = store.Op{Name: "test.age_sessions", Kind: store.KindAction}

// ssoCallback answers authURL at idp and returns the callback request the
// IdP sends the browser back with, carrying the cookies start set and, when
// given, the session cookie of the flow's session.
func ssoCallback(t *testing.T, idp *accesstest.IdP, authURL string, start *httptest.ResponseRecorder, session access.Secret) (*http.Request, access.OIDCCallback) {
	t.Helper()
	cl := *idp.Client()
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cl.Get(authURL)
	if err != nil {
		t.Fatalf("GET %s: %v", authURL, err)
	}
	_ = resp.Body.Close()
	loc, err := resp.Location()
	if err != nil {
		t.Fatalf("the IdP answered %d with no redirect: %v", resp.StatusCode, err)
	}
	r := httptest.NewRequest(http.MethodGet, loc.String(), nil)
	for _, ck := range start.Result().Cookies() {
		r.AddCookie(ck)
	}
	if session.Reveal() != "" {
		r.AddCookie(&http.Cookie{Name: "__Host-ssc_session", Value: session.Reveal()})
	}
	q := loc.Query()
	return r, access.OIDCCallback{State: q.Get("state"), Code: q.Get("code"), Error: q.Get("error")}
}

// ssoSignIn links the owner p's identity at idp and signs in by single
// sign-on, returning that session's token.
func ssoSignIn(t *testing.T, c *composition, idp *accesstest.IdP, p access.Principal, session access.Secret) access.Secret {
	t.Helper()
	svc := c.auth.Service()
	w := httptest.NewRecorder()
	start := httptest.NewRequest(http.MethodPost, "https://seadex.example.com/api/v1/auth/oidc/start/link", nil)
	authURL, err := svc.OIDCStartLink(secure, p, w, start, "/settings/account")
	if err != nil {
		t.Fatalf("OIDCStartLink: %v", err)
	}
	r, cb := ssoCallback(t, idp, authURL, w, session)
	if out, _, err := svc.OIDCFinish(t.Context(), secure, p, httptest.NewRecorder(), r, cb); err != nil || out.Kind != account.OutcomeLinked {
		t.Fatalf("the link's callback = %+v, %v; want linked", out, err)
	}
	w = httptest.NewRecorder()
	start = httptest.NewRequest(http.MethodGet, "https://seadex.example.com/api/v1/auth/oidc/start/signin", nil)
	if authURL, err = svc.OIDCStart(secure, w, start, "/"); err != nil {
		t.Fatalf("OIDCStart: %v", err)
	}
	r, cb = ssoCallback(t, idp, authURL, w, access.Secret{})
	out, _, err := svc.OIDCFinish(t.Context(), secure, access.Principal{}, httptest.NewRecorder(), r, cb)
	if err != nil || out.Kind != account.OutcomeSignedIn {
		t.Fatalf("the sign-in's callback = %+v, %v; want signed in", out, err)
	}
	return out.SignedIn.Token
}

// TestSessionCaps signs in by single sign-on and by password under 30-day
// limits: past 24 hours the single sign-on session is refused and the
// password session of the same age still answers.
func TestSessionCaps(t *testing.T) {
	idp := accesstest.NewIdP(t, accesstest.IdPOptions{Claims: map[string]any{"amr": []string{"mfa"}}})
	sec := claimedIdP(idp)
	sec.SessionIdleMinutes, sec.SessionAbsoluteMinutes = 30*24*60, 30*24*60
	c := composeWith(t, sec, composeConfig{
		oidc: newIDPTransport(idp),
		deps: func(d *accounts.Deps) { d.OIDCClientSecret = masked.NewSecret(idp.ClientSecret()) },
	})
	eventually(t, "the provider", func() bool { return c.provider() != nil })
	svc := c.auth.Service()
	token, err := svc.IssueSetupToken(t.Context(), account.OutOfBand("test"), 0)
	if err != nil {
		t.Fatalf("IssueSetupToken: %v", err)
	}
	set, err := svc.SetupWithPassword(t.Context(), secure,
		account.SetupPassword{Token: token, Username: "owner", Password: access.NewSecret(ownerPassword)})
	if err != nil {
		t.Fatalf("SetupWithPassword: %v", err)
	}
	set = c.complete(t, set)
	sso := ssoSignIn(t, c, idp, c.principal(t, set.SignedIn.Token), set.SignedIn.Token)
	in, err := passwordLogin(c, t, ownerPassword)
	if err != nil {
		t.Fatalf("PasswordLogin: %v", err)
	}
	age := func(d time.Duration) {
		t.Helper()
		if err := c.st.Write(t.Context(), opAgeSessions, func(tx *store.Tx) error { return accounts.AgeSessions(tx, c.tables, d) }); err != nil {
			t.Fatal(err)
		}
	}

	age(23 * time.Hour)
	if !authenticates(c, sso) {
		t.Error("a single sign-on session 23 hours old is refused")
	}
	age(time.Hour + time.Second)
	if authenticates(c, sso) {
		t.Error("a single sign-on session past 24 hours still answers")
	}
	if !authenticates(c, in.SignedIn.Token) {
		t.Error("a password session past 24 hours is refused under 30-day limits")
	}
}

// TestSSOModeAlongside pins that the accounts store, never set, answers
// SSOAlongside: every user signs in by single sign-on or locally.
func TestSSOModeAlongside(t *testing.T) {
	c := compose(t, settings.DefaultOf[settings.Security]())
	c.setUp(t)
	mode, set, err := c.store.SSOMode(t.Context())
	if err != nil || set || mode != account.SSOAlongside {
		t.Errorf("SSOMode = %v, set %t, %v; want SSOAlongside, unset", mode, set, err)
	}
}

// ssoComposition composes over sec, an IdP part, with the owner set up and
// linked to idp's subject, once idp's provider is built.
func ssoComposition(t *testing.T, idp *accesstest.IdP, sec settings.Security) (*composition, access.Principal) {
	t.Helper()
	c := composeWith(t, sec, composeConfig{
		oidc: newIDPTransport(idp),
		deps: func(d *accounts.Deps) { d.OIDCClientSecret = masked.NewSecret(idp.ClientSecret()) },
	})
	eventually(t, "the provider", func() bool { return c.provider() != nil })
	owner := c.setUp(t)
	u := *owner.User
	u.OIDC = access.OIDCIdentity{Issuer: idp.Issuer(), Subject: accesstest.DefaultIdPSubject}
	if err := c.store.UpdateUser(t.Context(), &u); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	return c, owner
}

// ssoSignInFinish runs a single sign-on sign-in at idp to its callback and
// answers the callback's outcome.
func ssoSignInFinish(t *testing.T, c *composition, idp *accesstest.IdP) (account.OIDCOutcome, error) {
	t.Helper()
	w := httptest.NewRecorder()
	start := httptest.NewRequest(http.MethodGet, "https://seadex.example.com/api/v1/auth/oidc/start/signin", nil)
	authURL, err := c.auth.Service().OIDCStart(secure, w, start, "/")
	if err != nil {
		t.Fatalf("OIDCStart: %v", err)
	}
	r, cb := ssoCallback(t, idp, authURL, w, access.Secret{})
	out, _, err := c.auth.Service().OIDCFinish(t.Context(), secure, access.Principal{}, httptest.NewRecorder(), r, cb)
	return out, err
}

// claimedIdP is idp's part behind https://seadex.example.com, taking amr
// mfa as the provider's multi-factor evidence.
func claimedIdP(idp *accesstest.IdP) settings.Security {
	sec := withIdP(idp, "https://seadex.example.com")
	sec.OIDC.MultiFactorClaim, sec.OIDC.MultiFactorValues = "amr", []string{"mfa"}
	return sec
}

// TestOIDCMultiFactorEvidence: with the switch on, a single sign-on
// sign-in counts as two factors only on the claim and values the Security
// part names, and with no claim named single sign-on is held off.
func TestOIDCMultiFactorEvidence(t *testing.T) {
	t.Run("a token whose amr is pwd is refused", func(t *testing.T) {
		idp := accesstest.NewIdP(t, accesstest.IdPOptions{Claims: map[string]any{"amr": []string{"pwd"}}})
		c, _ := ssoComposition(t, idp, claimedIdP(idp))
		if _, err := ssoSignInFinish(t, c, idp); !errors.Is(err, account.ErrOIDCAssurance) {
			t.Errorf("the sign-in = %v, want account.ErrOIDCAssurance", err)
		}
	})
	t.Run("a token whose amr is mfa signs in with MultiFactor", func(t *testing.T) {
		idp := accesstest.NewIdP(t, accesstest.IdPOptions{Claims: map[string]any{"amr": []string{"mfa"}}})
		c, _ := ssoComposition(t, idp, claimedIdP(idp))
		out, err := ssoSignInFinish(t, c, idp)
		if err != nil || out.Kind != account.OutcomeSignedIn {
			t.Fatalf("the sign-in = %+v, %v; want signed in", out, err)
		}
		if !out.SignedIn.Session.MultiFactor || !authenticates(c, out.SignedIn.Token) {
			t.Errorf("the session's MultiFactor is %t and it authenticates %t, want both", out.SignedIn.Session.MultiFactor, authenticates(c, out.SignedIn.Token))
		}
	})
	t.Run("with no claim named the link start is held off", func(t *testing.T) {
		idp := accesstest.NewIdP(t, accesstest.IdPOptions{})
		c, owner := ssoComposition(t, idp, withIdP(idp, "https://seadex.example.com"))
		start := httptest.NewRequest(http.MethodPost, "https://seadex.example.com/api/v1/auth/oidc/start/link", nil)
		if _, err := c.auth.Service().OIDCStartLink(secure, owner, httptest.NewRecorder(), start, "/settings/account"); !errors.Is(err, account.ErrOIDCMultiFactorUnset) {
			t.Errorf("OIDCStartLink = %v, want account.ErrOIDCMultiFactorUnset", err)
		}
	})
}
