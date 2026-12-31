// Package signin is who may use the app: its one owner, their sessions and
// their API keys, as access keeps and judges them.
package signin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accessdb"
	"github.com/cplieger/access/accesswire"
	libsignin "github.com/cplieger/access/accesswire/signin"
	"github.com/cplieger/access/account"
	"github.com/cplieger/access/ratelimit"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/storewire/settingsapi"
)

// RightTriage is what the app names itself beside the rights that mean the
// same in every app.
const RightTriage = "triage"

// Rights are what an API key may do, in the order a form shows them; the owner
// may do all of it. Their names are stored with every key.
func Rights() []account.Right {
	return []account.Right{
		{Name: access.RightView, Allows: "See the library, what SeaDex recommends for it, the feed and how the app is doing."},
		{Name: RightTriage, Label: "Run checks, hide entries and fix matches", Allows: "Start and stop checks, dismiss a finding, hide an entry, and correct which show or film an entry belongs to."},
		{Name: access.RightSettings, Allows: "Change how often the app checks, what it leaves out and what it shows, and check its data."},
		{Name: access.RightConnections, Allows: "Set the addresses and API keys of Sonarr, Radarr and Prowlarr, and make the keys that open the feed."},
		{Name: access.RightAPIKeys},
	}
}

// Options is what Open needs.
type Options struct {
	// DB is the people's file, with Part and that of Settings beside access's own.
	DB *sqlitestore.DB
	// Settings are those of DB, which Close ends.
	Settings *Settings
	// Named hears the names of the settings before the app goes by them, also inside a save:
	// it must not wait for one. nil hears nothing.
	Named func(libsignin.Address)
	// Keys is the key file's sealer.
	Keys *sealed.Sealer
	// Trusted answers the proxies whose word on a client is taken.
	Trusted func() []netip.Prefix
	// Forwarder reports an address that passes on what others send, such as the
	// gateway of a container's network; nil asks this machine's own routes.
	Forwarder func(netip.Addr) bool
	// Copy reports that the app is empty and finds a backup in its folder, so
	// the first setup asks everybody for the code; nil looks for none.
	Copy func(context.Context) bool
	// Log is nil for slog.Default().
	Log *slog.Logger
}

const (
	cookieName = "seadex_scout_session"
	keyPrefix  = "seadex_scout_"
)

// Service is the people of an open file.
type Service struct {
	*account.Service
	limiter  *ratelimit.Limiter
	people   account.Store
	settings *Settings
	unfollow func()
}

// Adapter are the calls over the settings of the sign-in and over those of others, since a
// table takes one adapter for all.
func (s *Service) Adapter(others ...settingsapi.Set) (*httpwire.Adapter, error) {
	return s.settings.Adapter(s.Service, others...)
}

// SetAddress saves the address people open the app by without a page that was opened there,
// "" for none, and answers what that takes from them.
func (s *Service) SetAddress(ctx context.Context, address string) (account.RulesImpact, error) {
	return s.settings.SetAddress(ctx, s.Service, address)
}

// Conditions are what the owner has to know about the sign-in, with a code of
// accesswire.ConditionCodes. An error says that nobody can tell now.
func (s *Service) Conditions(ctx context.Context) ([]health.Condition, error) {
	return accesswire.Conditions(ctx, s.Service)
}

// Note writes into the security log that p does what kind says, "backup.restore", to detail.
func (s *Service) Note(ctx context.Context, p access.Principal, kind, detail string) error { //nolint:gocritic // hugeParam: access gives a Principal by value
	return s.people.Update(ctx, func(tx account.Tx) error {
		_, err := s.AppendLog(ctx, tx, account.AppEntry{Kind: kind, Detail: detail, Actor: account.As(p)})
		return err
	})
}

// Open answers the people of o.DB. Close ends it.
func Open(ctx context.Context, o *Options) (s *Service, err error) {
	log := o.Log
	if log == nil {
		log = slog.Default()
	}
	keys, err := keysOf(ctx, o.DB, o.Keys)
	if err != nil {
		return nil, err
	}
	codes, err1 := access.NewSealer(keys.codes)
	hasher, err2 := access.NewHasher(access.HasherConfig{})
	people := accessdb.New(o.DB)
	authn, err3 := access.New(account.AuthStore(people), access.Config{
		Cookie: access.CookieConfig{Name: cookieName}, ActivityThrottle: time.Minute, ClientAddr: clientAddr(o.Trusted), Logger: log,
		TimeoutSource: o.Settings.Timeouts,
	})
	if e := errors.Join(err1, err2, err3); e != nil {
		return nil, e
	}
	// Close ends what these start, and not the end of ctx.
	ctx = context.WithoutCancel(ctx)
	o.Settings.home, o.Settings.named = account.Locality{Forwarder: o.Forwarder, Copy: o.Copy}, o.Named
	if o.Forwarder == nil {
		o.Settings.home.Forwarder = httpserver.NewForwarderCheck().IsForwarder
	}
	unfollow, err := o.Settings.Open(ctx, o.DB)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			unfollow()
		}
	}()
	limits := ratelimit.DefaultConfig()
	limits.Logger = log
	limiter, err := ratelimit.New(ctx, limits)
	if err != nil {
		return nil, err
	}
	accounts, err := account.New(ctx, account.Config{
		Store: people, Policy: account.SingleOwnerPolicy{}, Authenticator: authn, Hasher: hasher, Limiter: limiter,
		Rules: o.Settings.Rules, FirstOwner: o.Settings.FirstOwner(), TOTP: account.TOTPConfig{Sealer: codes, Issuer: appName},
		Rights: Rights(), FailureKey: keys.failures, Logger: log,
	})
	if err != nil {
		return nil, errors.Join(err, limiter.Shutdown(ctx))
	}
	return &Service{Service: accounts, limiter: limiter, people: people, settings: o.Settings, unfollow: unfollow}, nil
}

// Close ends what Open started.
func (s *Service) Close(ctx context.Context) error {
	defer s.unfollow()
	return errors.Join(s.Shutdown(ctx), s.limiter.Shutdown(ctx))
}

// clientAddr is how a request reached the app. The gates let no request
// through to the accounts that does not count as HTTPS.
func clientAddr(trusted func() []netip.Prefix) func(*http.Request) access.ClientAddr {
	return func(r *http.Request) access.ClientAddr {
		var from []netip.Prefix
		if trusted != nil {
			from = trusted()
		}
		c := httpserver.ResolveClient(r, from...)
		a := access.ClientAddr{
			Peer: c.Peer, Direct: !c.ForwardingSeen,
			Secure: httpserver.CountsAsHTTPS(r.Context()) || r.TLS != nil && !c.PeerTrusted,
		}
		if c.Forwarded {
			a.Forwarded = c.IP
		}
		return a
	}
}
