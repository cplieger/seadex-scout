package accounts

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesshttp"
	"github.com/cplieger/access/account"
	"github.com/cplieger/access/oidc"
	"github.com/cplieger/access/ratelimit"
	"github.com/cplieger/access/webauthn"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/seadex-scout/internal/accounts/authmount"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// Deps are what the composition is built from at start.
type Deps struct {
	Store    *Store
	Settings *settings.Tables
	Errors   access.ErrorWriter
	// ClientFrom reads the resolution the UI chain's client-address
	// middleware stored on a request's context.
	ClientFrom func(context.Context) (httpserver.ClientResolution, bool)
	Logger     *slog.Logger
	// OIDCClient carries every OIDC discovery, JWKS and token call.
	OIDCClient *http.Client
	// SignInPath is the page an OIDC callback sends a browser to on a
	// refusal.
	SignInPath string
	Trusted    []netip.Prefix
	// Scopes is the key-scope lattice, lowest first.
	Scopes []string
	// Closers are told of every ended session and revoked key.
	Closers []Closer
	// OutsideSignIn, when set, is told from the Audit hook of each account
	// signed in from an address neither private nor loopback.
	OutsideSignIn func(username string)
	Secrets       Secrets
	// SetupTokenPath is the file the setup token is written to while no
	// account exists. Compose refuses an empty one.
	SetupTokenPath string
	// OIDCClientSecret is the OIDC client's stored secret when the daemon
	// starts, zero for a public client; each PublishSecurity names the one
	// after its save.
	OIDCClientSecret masked.Secret
	// Security is the part as stored when the daemon starts.
	Security settings.Security
}

// Auth is the account composition: access's authenticator, account service
// and routes over the app's store, under the published Security values.
type Auth struct {
	svc      *account.Service
	store    *Store
	limiter  *ratelimit.Limiter
	handler  *accesshttp.Handler
	clients  *clients
	settings *settings.Tables
	log      *slog.Logger
	setup    *setupToken
	builder  *oidcBuilder
	outside  func(username string)
	security atomic.Pointer[published]
	oidc     atomic.Pointer[oidcState]
	scopes   []string
	closers  []Closer
	seen     sync.WaitGroup
	seenMu   sync.Mutex
	stopped  atomic.Bool
}

// published is what one Security part gives every operation: a save swaps
// the whole value, so no operation sees half of two parts.
type published struct {
	rp       relyingParty
	rules    account.Rules
	timeouts access.SessionTimeouts
}

// oidcState is the OIDC spec in force and the provider built for it, nil
// until a build succeeds. refused is the text of the spec's configuration
// refusal, "" unless oidc.NewProvider refused it.
type oidcState struct {
	provider *oidc.Provider
	refused  string
	// secret is the client secret spec names by its tag.
	secret masked.Secret
	spec   oidcSpec
}

// oidcSpec is what a provider is built from; zero while OIDC is off. The
// public URL is in it because the provider's redirect URL is under it, and
// the client secret by its in-process tag, so a save of the secret alone
// builds a new provider.
type oidcSpec struct {
	issuer, clientID, label, publicURL string
	secret                             [32]byte
}

// stateOf is the OIDC state sec and secret name, with no provider yet.
func stateOf(sec *settings.Security, secret masked.Secret) *oidcState {
	if !sec.OIDC.Enabled {
		return &oidcState{}
	}
	return &oidcState{secret: secret, spec: oidcSpec{
		issuer: sec.OIDC.Issuer, clientID: sec.OIDC.ClientID, label: sec.OIDC.Label, publicURL: sec.PublicURL, secret: secret.Key(),
	}}
}

// The account rules seadex-scout fixes.
const (
	keyPrefix          = "ssc_"
	recentAuth         = 10 * time.Minute
	maxSessionsPerUser = 50
	activityThrottle   = 60 * time.Second
	totpIssuer         = "seadex-scout"
	// hashBudget bounds the process to four 19 MiB Argon2id derivations at
	// once; the passwords are the one Argon2id caller.
	hashBudget = 76 << 20
)

// forbiddenWords join the username in the password context check.
var forbiddenWords = []string{"seadex-scout", "seadex"}

// composeOptions are the clocks tests replace.
type composeOptions struct {
	setupTicks      <-chan time.Time
	oidcRetry       func() <-chan time.Time
	cleanupInterval time.Duration
}

// Compose builds the composition and issues a setup token while no account
// exists. A stored public URL that gives no relying party is logged at ERROR
// and runs with passkeys off, since only a save that parsed it can have
// stored it. The caller calls Shutdown.
func Compose(ctx context.Context, d *Deps) (*Auth, error) {
	return compose(ctx, d, composeOptions{})
}

func compose(ctx context.Context, d *Deps, o composeOptions) (*Auth, error) {
	if d.SetupTokenPath == "" {
		return nil, errors.New("accounts: Deps.SetupTokenPath is empty")
	}
	log := d.Logger
	if log == nil {
		log = slog.Default()
	}
	a := &Auth{
		settings: d.Settings, store: d.Store, log: log, scopes: d.Scopes, closers: slices.Clone(d.Closers), outside: d.OutsideSignIn,
		setup: &setupToken{log: log, path: d.SetupTokenPath, ticks: o.setupTicks},
	}
	a.clients = newClients(d.Trusted, d.ClientFrom)
	pub, err := a.publish(&d.Security)
	if err != nil {
		log.Error("the stored public URL gives no relying party; passkeys are off until a Security save", "error", err)
		noURL := d.Security
		noURL.PublicURL = ""
		if pub, err = a.publish(&noURL); err != nil {
			return nil, err
		}
	}
	a.security.Store(pub)
	a.oidc.Store(stateOf(&d.Security, d.OIDCClientSecret))

	defaults := settings.DefaultOf[settings.Security]()
	authn, err := access.New(d.Store, access.Config{
		Logger:           log,
		Cookie:           access.CookieConfig{Name: "ssc_session"},
		TimeoutSource:    func() access.SessionTimeouts { return a.security.Load().timeouts },
		ClientAddr:       a.clients.clientAddr,
		IdleTimeout:      minutes(defaults.SessionIdleMinutes),
		AbsTimeout:       minutes(defaults.SessionAbsoluteMinutes),
		ActivityThrottle: activityThrottle,
	})
	if err != nil {
		return nil, err
	}
	hasher, err := newHasher()
	if err != nil {
		return nil, err
	}
	devices, err := access.NewSealer(d.Secrets.DeviceKey)
	if err != nil {
		return nil, fmt.Errorf("device sealer: %w", err)
	}
	totpSealer, err := access.NewSealer(d.Secrets.TOTPKey)
	if err != nil {
		return nil, fmt.Errorf("TOTP sealer: %w", err)
	}
	limits := ratelimit.DefaultConfig()
	limits.Devices, limits.Logger = devices, log
	if a.limiter, err = ratelimit.New(context.WithoutCancel(ctx), limits); err != nil {
		return nil, err
	}
	a.svc, err = account.New(ctx, account.Config{
		Store:           d.Store,
		Policy:          account.SingleOwnerPolicy{},
		Authenticator:   authn,
		Hasher:          hasher,
		Limiter:         a.limiter,
		Passkeys:        webauthn.Method(func() *webauthn.RelyingParty { return a.security.Load().rp.rp }),
		OIDC:            oidc.Method(func() *oidc.Provider { return a.oidc.Load().provider }),
		TOTP:            account.TOTPConfig{Sealer: totpSealer, Issuer: totpIssuer},
		Rules:           func() account.Rules { return a.security.Load().rules },
		OnEvent:         a.onEvent,
		Logger:          log,
		FailureKey:      d.Secrets.FailureKey,
		CleanupInterval: o.cleanupInterval,
	})
	if err != nil {
		return nil, errors.Join(err, a.limiter.Shutdown(ctx))
	}
	a.handler, err = accesshttp.New(accesshttp.Config{
		Account: a.svc, Errors: d.Errors, Logger: log, Audit: a.onAudit,
		Prefix: authmount.Prefix, OIDCPrefix: authmount.OIDCPrefix, SignInPath: d.SignInPath,
	})
	if err != nil {
		return nil, errors.Join(err, a.Shutdown(ctx))
	}
	a.builder = newOIDCBuilder(&a.oidc, log, d.OIDCClient, o.oidcRetry)
	a.builder.start(ctx)
	a.setup.svc = a.svc
	a.setup.start(ctx)
	return a, nil
}

func newHasher() (*access.Hasher, error) {
	budget, err := access.NewHashBudget(hashBudget)
	if err != nil {
		return nil, err
	}
	return access.NewHasher(access.HasherConfig{Budget: budget})
}

// Routes are access's routes, each with its descriptor, for the app's mux.
func (a *Auth) Routes() []accesshttp.Route { return a.handler.Routes() }

// Authenticator is the one authenticator every gated request goes through.
func (a *Auth) Authenticator() *access.Authenticator { return a.svc.Authenticator() }

// RecentAuth is how long a sign-in or step-up counts as recent, for the
// account routes and the guard's person-only checks alike.
func (a *Auth) RecentAuth() time.Duration { return recentAuth }

// Service is the account service the composition runs.
func (a *Auth) Service() *account.Service { return a.svc }

// Passkeys is the published relying party's ID, and the reason passkeys are
// off when it is empty.
func (a *Auth) Passkeys() (rpID, offReason string) {
	rp := a.security.Load().rp
	return rp.id(), rp.off
}

// OIDCError is the text of the published OIDC configuration's refusal, ""
// while none.
func (a *Auth) OIDCError() string { return a.oidc.Load().refused }

// Shutdown stops, waiting for each, the setup-token reissue, the account
// service's sweep, the limiter's pruning and the OIDC builder, then stops the
// hooks and waits for a running seen-mark write; the hooks stop last so a
// running sweep's events still close their sessions' streams. Call it once
// nothing can call the service, and before the store closes.
func (a *Auth) Shutdown(ctx context.Context) error {
	err := errors.Join(a.setup.shutdown(ctx), a.svc.Shutdown(ctx), a.limiter.Shutdown(ctx), a.builder.shutdown(ctx))
	return errors.Join(err, a.stopHooks(ctx))
}

// publish derives everything sec gives: the relying party, the rules and the
// session timeouts. An error is a public URL that is no origin.
func (a *Auth) publish(sec *settings.Security) (*published, error) {
	rp, err := newRelyingParty(sec.PublicURL)
	if err != nil {
		return nil, err
	}
	return &published{
		rp: rp,
		// SetupTokenRequired stays nil, which asks every setup for the
		// token: no client address, loopback or LAN, sets up without it.
		rules: account.Rules{
			MethodUsable:        a.methodUsable,
			SessionCaps:         sessionCaps,
			KeyPrefix:           keyPrefix,
			ForbiddenWords:      forbiddenWords,
			Scopes:              a.scopes,
			RecentAuth:          recentAuth,
			Breach:              account.BreachOff,
			MaxSessionsPerUser:  maxSessionsPerUser,
			HTTPSOrigin:         settings.HTTPSOrigin(sec.PublicURL),
			RequireSecondFactor: !sec.SecondFactorOff,
			OIDCMultiFactor:     account.OIDCAdmission{Claim: sec.OIDC.MultiFactorClaim, AllowedValues: sec.OIDC.MultiFactorValues},
		},
		timeouts: sessionTimeouts(sec),
	}, nil
}

func sessionTimeouts(sec *settings.Security) access.SessionTimeouts {
	return access.SessionTimeouts{Idle: minutes(sec.SessionIdleMinutes), Absolute: minutes(sec.SessionAbsoluteMinutes)}
}

// ssoSessionCap bounds a single sign-on session, because v3 learns nothing
// of the identity provider's own session ending.
const ssoSessionCap = 24 * time.Hour

// sessionCaps is Rules.SessionCaps: ssoSessionCap for a session single
// sign-on creates, no cap for any other method.
func sessionCaps(_ context.Context, _ account.Client, m access.Method) (idle, absolute time.Duration) { //nolint:gocritic // hugeParam: Rules.SessionCaps's signature
	if m == access.MethodOIDC {
		return 0, ssoSessionCap
	}
	return 0, 0
}

// methodUsable is Rules.MethodUsable: whether the Security part tx reads
// lets m sign in under the published relying party and provider. A tx of
// any other type is a wiring fault, answered false so the guard refuses.
func (a *Auth) methodUsable(ctx context.Context, tx account.Tx, _ *access.User, m access.Method) bool {
	var sec settings.Security
	var err error
	switch v := tx.(type) {
	case *txView:
		sec, err = a.settings.Security(v.r)
	case *Store:
		err = v.read(ctx, func(v *txView) error {
			var rerr error
			sec, rerr = a.settings.Security(v.r)
			return rerr
		})
	default:
		a.log.Error("MethodUsable was passed a transaction of another store", "type", fmt.Sprintf("%T", tx))
		return false
	}
	if err != nil {
		a.log.Error("MethodUsable could not read the Security part", "error", err)
		return false
	}
	return a.usableMethod(&sec, m)
}

// issuerOf is the issuer of sec's OIDC spec, "" while OIDC is off.
func issuerOf(sec *settings.Security) string {
	if !sec.OIDC.Enabled {
		return ""
	}
	return sec.OIDC.Issuer
}

func minutes(n int) time.Duration { return time.Duration(n) * time.Minute }
