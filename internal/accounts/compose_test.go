package accounts_test

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesshttp"
	"github.com/cplieger/access/accesstest"
	"github.com/cplieger/access/account"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/settings"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
)

func defaultSecurity() settings.Security { return settings.DefaultOf[settings.Security]() }

// withOIDC is the default part with OIDC on behind publicURL.
func withOIDC(publicURL string) settings.Security {
	sec := defaultSecurity()
	sec.PublicURL = publicURL
	sec.OIDC = settings.OIDC{Enabled: true, Issuer: "https://id.example.com", ClientID: "seadex-scout", Label: "IdP"}
	return sec
}

func TestComposedRules(t *testing.T) {
	c := compose(t, defaultSecurity())
	r := accounts.RulesOf(c.auth)
	t.Run("the lattice is the key-scope vocabulary", func(t *testing.T) {
		if want := []string{"read", "operate", "admin"}; !slices.Equal(r.Scopes, want) {
			t.Errorf("Scopes = %v, want %v", r.Scopes, want)
		}
	})
	t.Run("the fixed rules", func(t *testing.T) {
		if r.KeyPrefix != "ssc_" || r.RecentAuth != 10*time.Minute || r.Breach != account.BreachOff || r.MaxSessionsPerUser != 50 {
			t.Errorf("KeyPrefix %q, RecentAuth %v, Breach %v, MaxSessionsPerUser %d; want ssc_, 10m, off, 50",
				r.KeyPrefix, r.RecentAuth, r.Breach, r.MaxSessionsPerUser)
		}
		if want := []string{"seadex-scout", "seadex"}; !slices.Equal(r.ForbiddenWords, want) {
			t.Errorf("ForbiddenWords = %v, want %v", r.ForbiddenWords, want)
		}
		if !reflect.DeepEqual(r.Provisioning, account.Provisioning{}) {
			t.Errorf("Provisioning = %+v, want the zero value (off)", r.Provisioning)
		}
		if r.RevokeKeysOnCredentialChange || r.DisablePasswordLogin || r.Registration != account.RegistrationOff {
			t.Errorf("RevokeKeysOnCredentialChange %v, DisablePasswordLogin %v, Registration %v; want false, false, closed on the defaults",
				r.RevokeKeysOnCredentialChange, r.DisablePasswordLogin, r.Registration)
		}
		if r.MethodUsable == nil || r.SessionCaps == nil {
			t.Errorf("MethodUsable set %v, SessionCaps set %v; want both set", r.MethodUsable != nil, r.SessionCaps != nil)
		}
		if r.SetupTokenRequired != nil {
			t.Error("SetupTokenRequired is set; want nil, which asks every setup for the token")
		}
		if err := r.Validate(); err != nil {
			t.Errorf("Validate on the defaults: %v", err)
		}
	})
	t.Run("password sign-in stays on for every stored part", func(t *testing.T) {
		timeouts := withOIDC("https://localhost:9118")
		timeouts.SessionIdleMinutes, timeouts.SessionAbsoluteMinutes = 90, 600
		for name, sec := range map[string]settings.Security{
			"the defaults":          defaultSecurity(),
			"OIDC on at localhost":  withOIDC("https://localhost:9118"),
			"OIDC on behind a host": withOIDC("https://seadex.example.com"),
			"set session timeouts":  timeouts,
		} {
			if accounts.RulesOf(compose(t, sec).auth).DisablePasswordLogin {
				t.Errorf("%s: DisablePasswordLogin = true", name)
			}
		}
	})
	t.Run("the session timeouts are the part's", func(t *testing.T) {
		sec := defaultSecurity()
		sec.SessionIdleMinutes, sec.SessionAbsoluteMinutes = 90, 600
		got := compose(t, sec).auth.Authenticator().Timeouts()
		if got.Idle != 90*time.Minute || got.Absolute != 10*time.Hour {
			t.Errorf("Timeouts = %+v, want 90m idle, 10h absolute", got)
		}
	})
	t.Run("no access route admits a key", func(t *testing.T) {
		classes := map[accesshttp.Class]int{}
		for _, rt := range c.auth.Routes() {
			classes[rt.Class]++
		}
		want := map[accesshttp.Class]int{
			accesshttp.ClassPublic: 29, accesshttp.ClassSession: 23, accesshttp.ClassRecentAuth: 21,
		}
		if !reflect.DeepEqual(classes, want) {
			t.Errorf("route classes = %v, want %v", classes, want)
		}
		svc := c.auth.Service()
		if svc.AdminScope() != "" || svc.ManageUsersScope() != "" || svc.CreateKeysScope() != "" {
			t.Errorf("scopes %q %q %q, want all empty", svc.AdminScope(), svc.ManageUsersScope(), svc.CreateKeysScope())
		}
	})
}

func TestComposedPolicy(t *testing.T) {
	c := compose(t, defaultSecurity())
	owner := c.setUp(t)
	svc := c.auth.Service()
	ctx := t.Context()
	admin := access.RoleAdmin
	refused := []struct {
		run    func() error
		name   string
		reason string
	}{
		{name: "a second user by the owner", reason: account.ReasonSingleOwner, run: func() error {
			_, err := svc.CreateUser(ctx, account.As(owner), account.NewUser{Username: "second", Role: access.RoleUser})
			return err
		}},
		{name: "a second user out of band", reason: account.ReasonSingleOwner, run: func() error {
			_, err := svc.CreateUser(ctx, account.OutOfBand("admin-socket"), account.NewUser{Username: "second", Role: access.RoleUser})
			return err
		}},
		{name: "an invite", reason: account.ReasonSingleOwner, run: func() error {
			_, err := svc.CreateInvite(ctx, owner, account.NewUser{Username: "invited", Role: access.RoleUser}, 0)
			return err
		}},
		{name: "a role change", reason: account.ReasonSingleOwner, run: func() error {
			_, err := svc.UpdateUser(ctx, owner, owner.User.ID, account.UserChange{Role: &admin})
			return err
		}},
		{name: "a principal-issued temporary password", reason: account.ReasonOutOfBandOnly, run: func() error {
			// access refuses a principal's own ID as self_recovery before any
			// policy call, so the target is another ID.
			_, err := svc.SetTemporaryPassword(ctx, account.As(owner), owner.User.ID+1, account.TemporaryPasswordOptions{})
			return err
		}},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run()
			pe, ok := errors.AsType[*account.PolicyError](err)
			if !errors.Is(err, account.ErrPolicyRefused) || !ok || pe.Reason != tc.reason {
				t.Errorf("err = %v, want ErrPolicyRefused with reason %s", err, tc.reason)
			}
		})
	}
	t.Run("the owner's own key", func(t *testing.T) {
		if _, err := svc.CreateAPIKey(ctx, account.As(owner), owner.User.ID, account.NewKey{Label: "gatus", Scopes: []string{"read"}}); err != nil {
			t.Errorf("CreateAPIKey: %v", err)
		}
	})
}

func TestComposedRelyingParty(t *testing.T) {
	cases := []struct {
		name    string
		url     string
		id      string
		off     string
		accepts []string
		refuses []string
	}{
		{
			name: "https on the default port", url: "https://seadex.example.com", id: "seadex.example.com",
			accepts: []string{"https://seadex.example.com"}, refuses: []string{"https://seadex.example.com:8443", "http://seadex.example.com"},
		},
		{name: "https with the default port spelled", url: "https://seadex.example.com:443", id: "seadex.example.com", accepts: []string{"https://seadex.example.com"}},
		{
			name: "https on another port", url: "https://seadex.example.com:8443", id: "seadex.example.com",
			accepts: []string{"https://seadex.example.com:8443"}, refuses: []string{"https://seadex.example.com"},
		},
		{
			name: "localhost over https on the app port", url: "https://localhost:9118", id: "localhost",
			accepts: []string{"https://localhost:9118"}, refuses: []string{"http://localhost:9118", "https://localhost"},
		},
		{name: "localhost over http", url: "http://localhost", off: accounts.PasskeysInsecureOrigin},
		{name: "localhost over http on the app port", url: "http://localhost:9118", off: accounts.PasskeysInsecureOrigin},
		{name: "http on a domain", url: "http://seadex.example.com", off: accounts.PasskeysInsecureOrigin},
		{name: "no public URL", url: "", off: accounts.PasskeysNoPublicURL},
		{name: "an IP literal", url: "https://192.168.1.10", off: accounts.PasskeysHostNotDomain},
		{name: "a single label", url: "https://nas", off: accounts.PasskeysHostNotDomain},
		// WHATWG URL parsing admits '_' in a host, which no relying party ID
		// may hold (access webauthn.ValidateRPID).
		{name: "an underscore in the host", url: "https://my_nas.example.com", off: accounts.PasskeysHostNotDomain},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sec := defaultSecurity()
			sec.PublicURL = tc.url
			c := compose(t, sec)
			id, off := c.auth.Passkeys()
			if id != tc.id || off != tc.off {
				t.Fatalf("Passkeys() = %q, %q; want %q, %q", id, off, tc.id, tc.off)
			}
			rp := accounts.RelyingPartyOf(c.auth)
			if (rp == nil) != (tc.id == "") {
				t.Fatalf("relying party %v with ID %q", rp, tc.id)
			}
			for _, o := range tc.accepts {
				if err := rp.CheckOrigin(origin(t, o)); err != nil {
					t.Errorf("%s refused: %v", o, err)
				}
			}
			for _, o := range tc.refuses {
				if err := rp.CheckOrigin(origin(t, o)); err == nil {
					t.Errorf("%s accepted", o)
				}
			}
		})
	}
	t.Run("a stored URL that is no origin starts with passkeys off", func(t *testing.T) {
		sec := defaultSecurity()
		sec.PublicURL = "https://seadex.example.com/scout"
		c := composeWith(t, sec, composeConfig{unsaved: true})
		if id, off := c.auth.Passkeys(); id != "" || off != accounts.PasskeysNoPublicURL {
			t.Errorf("Passkeys() = %q, %q; want off", id, off)
		}
		if !strings.Contains(c.logs.String(), "level=ERROR") {
			t.Errorf("no ERROR for the stored URL:\n%s", c.logs)
		}
	})
}

func TestPlainStateLinksTheHTTPSOrigin(t *testing.T) {
	cases := []struct{ name, url, want string }{
		{name: "https on the default port", url: "https://seadex.example.com", want: "https://seadex.example.com"},
		{name: "https with the default port spelled", url: "https://Seadex.Example.com:443", want: "https://seadex.example.com"},
		{name: "https on another port", url: "https://seadex.example.com:8443", want: "https://seadex.example.com:8443"},
		{name: "https on an IP literal", url: "https://192.168.1.10", want: "https://192.168.1.10"},
		{name: "plain http", url: "http://localhost:9118", want: ""},
		{name: "no public URL", url: "", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sec := defaultSecurity()
			sec.PublicURL = tc.url
			c := compose(t, sec)
			st, err := c.auth.Service().State(t.Context(), account.Client{})
			if err != nil {
				t.Fatalf("State: %v", err)
			}
			if st.HTTPSOrigin != tc.want {
				t.Errorf("plain State HTTPSOrigin = %q, want %q", st.HTTPSOrigin, tc.want)
			}
			st, err = c.auth.Service().State(t.Context(), account.Client{Secure: true})
			if err != nil {
				t.Fatalf("State: %v", err)
			}
			if st.HTTPSOrigin != "" {
				t.Errorf("secure State HTTPSOrigin = %q, want none", st.HTTPSOrigin)
			}
		})
	}
	t.Run("a save publishes the new origin", func(t *testing.T) {
		c := compose(t, defaultSecurity())
		next := defaultSecurity()
		next.PublicURL = "https://scout.example.com:8443"
		c.publish(t, next)
		st, err := c.auth.Service().State(t.Context(), account.Client{})
		if err != nil {
			t.Fatalf("State: %v", err)
		}
		if st.HTTPSOrigin != "https://scout.example.com:8443" {
			t.Errorf("HTTPSOrigin = %q after the save", st.HTTPSOrigin)
		}
	})
}

func TestOIDCConfigLogsToTheComposition(t *testing.T) {
	c := compose(t, withOIDC("https://seadex.example.com"))
	log := accounts.OIDCConfigOf(c.auth).Logger
	if log == nil {
		t.Fatal("oidc.Config.Logger is nil, so the key set's WARNs go to slog.Default")
	}
	log.Warn("probe from the key set")
	if !strings.Contains(c.logs.String(), "probe from the key set") {
		t.Errorf("the OIDC logger does not write to the composition's logs:\n%s", c.logs)
	}
}

func origin(t *testing.T, s string) access.Origin {
	t.Helper()
	o, err := access.ParseOrigin(s)
	if err != nil {
		t.Fatalf("ParseOrigin(%q): %v", s, err)
	}
	return o
}

func TestPasskeyOnTheLocalPort(t *testing.T) {
	sec := defaultSecurity()
	sec.PublicURL = "https://localhost:9118"
	c := compose(t, sec)
	owner := c.setUp(t)
	reg := registerPasskey(t, c, owner, "https://localhost:9118")
	if reg.Passkey.Credential.RPID != "localhost" {
		t.Errorf("registered under %q, want localhost", reg.Passkey.Credential.RPID)
	}
}

// TestPlainPublicURLOffersNoPasskeys pins that an http public URL, localhost
// included, derives passkeys off, and that a plain request sets up no owner
// and starts no single sign-on: every credential crosses HTTPS.
func TestPlainPublicURLOffersNoPasskeys(t *testing.T) {
	sec := defaultSecurity()
	sec.PublicURL = "http://localhost:9118"
	c := compose(t, sec)
	svc := c.auth.Service()
	plain := account.Client{Host: "localhost"}
	token, err := svc.IssueSetupToken(t.Context(), account.OutOfBand("test"), 0)
	if err != nil {
		t.Fatalf("IssueSetupToken: %v", err)
	}
	if _, err := svc.SetupWithPassword(t.Context(), plain,
		account.SetupPassword{Token: token, Username: "owner", Password: access.NewSecret(ownerPassword)}); !errors.Is(err, access.ErrHTTPSRequired) {
		t.Errorf("SetupWithPassword over plain HTTP = %v, want access.ErrHTTPSRequired", err)
	}
	r := httptest.NewRequest(http.MethodPost, "http://localhost:9118/api/v1/auth/oidc/start", nil)
	if _, err := svc.OIDCStart(plain, httptest.NewRecorder(), r, "/"); !errors.Is(err, access.ErrHTTPSRequired) {
		t.Errorf("OIDCStart over plain HTTP = %v, want access.ErrHTTPSRequired", err)
	}
	if id, off := c.auth.Passkeys(); id != "" || off != accounts.PasskeysInsecureOrigin {
		t.Errorf("Passkeys() = %q, %q; want off, %q", id, off, accounts.PasskeysInsecureOrigin)
	}
}

// registerPasskey runs one registration ceremony at at for p.
func registerPasskey(t *testing.T, c *composition, p access.Principal, at string) account.Registered {
	t.Helper()
	svc := c.auth.Service()
	pc, err := svc.PasskeyRegisterBegin(t.Context(), account.Client{Secure: true}, p, origin(t, at), c.proof(t))
	if err != nil {
		t.Fatalf("PasskeyRegisterBegin: %v", err)
	}
	dev := accesstest.NewPasskeyDevice(t)
	dev.Origin = at
	reg, err := svc.PasskeyRegisterFinish(t.Context(), p, pc.ID, bytes.NewReader(dev.Register(pc.Options)))
	if err != nil {
		t.Fatalf("PasskeyRegisterFinish: %v", err)
	}
	return reg
}

func TestMethodUsable(t *testing.T) {
	sec := withOIDC("https://localhost:9118")
	c := compose(t, sec)
	owner := c.setUp(t)
	registerPasskey(t, c, owner, "https://localhost:9118")
	published := account.MethodState{Rules: accounts.RulesOf(c.auth), RPID: "localhost"}
	// countedUnder is what UsableMethods counts for the owner under st in
	// one write that first stores part as the Security part.
	countedUnder := func(t *testing.T, part *settings.Security, st account.MethodState) access.MethodAvailability {
		t.Helper()
		var got access.MethodAvailability
		err := c.st.Write(t.Context(), settings.OpSave, func(tx *store.Tx) error {
			if err := c.applyPart(tx, part); err != nil {
				return err
			}
			var err error
			got, err = c.auth.Service().UsableMethods(t.Context(), c.store.TxFor(tx), owner.User.ID, st)
			if err != nil {
				return err
			}
			return errRollback
		})
		if !errors.Is(err, errRollback) {
			t.Fatalf("write: %v", err)
		}
		return got
	}
	counted := func(t *testing.T, part *settings.Security) access.MethodAvailability {
		t.Helper()
		return countedUnder(t, part, published)
	}
	t.Run("the stored part counts both", func(t *testing.T) {
		got := counted(t, &sec)
		if !got.HasPassword || got.PasskeyCount != 1 {
			t.Errorf("= %+v, want the password and one passkey", got)
		}
	})
	t.Run("a public URL that moves the RP ID in the transaction", func(t *testing.T) {
		moved := sec
		moved.PublicURL = "https://seadex.example.com"
		if got := counted(t, &moved); !got.HasPassword || got.PasskeyCount != 0 {
			t.Errorf("= %+v, want the password and no passkey", got)
		}
	})
	t.Run("a port change keeps the RP ID", func(t *testing.T) {
		port := sec
		port.PublicURL = "https://localhost:9200"
		if got := counted(t, &port); got.PasskeyCount != 1 {
			t.Errorf("= %+v, want the passkey", got)
		}
	})
	t.Run("the store reads the committed part", func(t *testing.T) {
		moved := sec
		moved.PublicURL = "https://seadex.example.com"
		c.savePart(t, &moved)
		got, err := c.auth.Service().UsableMethods(t.Context(), c.store, owner.User.ID, published)
		if err != nil || !got.HasPassword || got.PasskeyCount != 0 {
			t.Errorf("= %+v, %v; want the password and no passkey", got, err)
		}
		c.savePart(t, &sec)
	})
	t.Run("OIDC is usable while the part keeps the published issuer", func(t *testing.T) {
		usable := accounts.MethodUsableOf(c.auth)
		oidcUnder := func(t *testing.T, part *settings.Security) bool {
			t.Helper()
			var got bool
			err := c.st.Write(t.Context(), settings.OpSave, func(tx *store.Tx) error {
				if err := c.applyPart(tx, part); err != nil {
					return err
				}
				got = usable(t.Context(), c.store.TxFor(tx), owner.User, access.MethodOIDC)
				return errRollback
			})
			if !errors.Is(err, errRollback) {
				t.Fatalf("write: %v", err)
			}
			return got
		}
		if !oidcUnder(t, &sec) {
			t.Error("the stored part does not let OIDC sign in")
		}
		off := sec
		off.OIDC.Enabled = false
		if oidcUnder(t, &off) {
			t.Error("OIDC off in the transaction lets OIDC sign in")
		}
		moved := sec
		moved.OIDC.Issuer = "https://other-id.example.com"
		if oidcUnder(t, &moved) {
			t.Error("an issuer other than the published one lets OIDC sign in")
		}
	})
	t.Run("the owner's OIDC link is never counted", func(t *testing.T) {
		u := *owner.User
		u.OIDC = access.OIDCIdentity{Issuer: sec.OIDC.Issuer, Subject: "owner-sub"}
		if err := c.store.UpdateUser(t.Context(), &u); err != nil {
			t.Fatalf("UpdateUser: %v", err)
		}
		withIssuer := published
		withIssuer.OIDCIssuer = sec.OIDC.Issuer
		if got := countedUnder(t, &sec, withIssuer); got.OIDCLinked || got.OIDCEnabled || !got.HasPassword {
			t.Errorf("= %+v, want the password and no link: the owner keeps local access", got)
		}
	})
	t.Run("another store's transaction counts nothing", func(t *testing.T) {
		usable := accounts.MethodUsableOf(c.auth)
		if usable(t.Context(), accesstest.NewMemStore(), owner.User, access.MethodPassword) {
			t.Error("a foreign transaction counted the password")
		}
		if !strings.Contains(c.logs.String(), "level=ERROR") {
			t.Errorf("no ERROR for the wiring fault:\n%s", c.logs)
		}
	})
}

var errRollback = errors.New("test: roll back")
