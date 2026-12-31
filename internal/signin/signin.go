// Package signin is who may use the app: its one owner, their sessions and
// their API keys, as access keeps and judges them.
package signin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accessdb"
	"github.com/cplieger/access/account"
	"github.com/cplieger/access/ratelimit"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/sqlitestore"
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
	// DB is the people's file, with Part beside access's own.
	DB *sqlitestore.DB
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
	cookieName         = "seadex_scout_session"
	keyPrefix          = "seadex_scout_"
	maxSessionsPerUser = 50
)

// rules are the app's own rules for signing in. Neither the app's address nor
// a login service is a setting yet, so no link names one and no passkey is
// offered, and everybody has a second factor.
func rules(o *Options) account.Rules {
	home := account.Locality{Forwarder: o.Forwarder, Copy: o.Copy}
	if home.Forwarder == nil {
		home.Forwarder = httpserver.NewForwarderCheck().IsForwarder
	}
	return account.Rules{
		SetupTokenRequired:  home.TokenRequired,
		RequireSecondFactor: true,
		KeyPrefix:           keyPrefix,
		ForbiddenWords:      []string{"seadex-scout", "seadex"},
		MaxSessionsPerUser:  maxSessionsPerUser,
	}
}

// Service is the people of an open file.
type Service struct {
	*account.Service
	limiter *ratelimit.Limiter
	people  account.Store
}

// Note writes into the security log that p does what kind says, "backup.restore", to detail.
func (s *Service) Note(ctx context.Context, p access.Principal, kind, detail string) error { //nolint:gocritic // hugeParam: access gives a Principal by value
	return s.people.Update(ctx, func(tx account.Tx) error {
		_, err := s.AppendLog(ctx, tx, account.AppEntry{Kind: kind, Detail: detail, Actor: account.As(p)})
		return err
	})
}

// Open answers the people of o.DB. Close ends it.
func Open(ctx context.Context, o *Options) (*Service, error) {
	log := o.Log
	if log == nil {
		log = slog.Default()
	}
	keys, err := keysOf(ctx, o.DB, o.Keys)
	if err != nil {
		return nil, err
	}
	devices, err1 := access.NewSealer(keys.devices)
	codes, err2 := access.NewSealer(keys.codes)
	hasher, err3 := access.NewHasher(access.HasherConfig{})
	people := accessdb.New(o.DB)
	authn, err4 := access.New(account.AuthStore(people), access.Config{
		Cookie: access.CookieConfig{Name: cookieName}, ActivityThrottle: time.Minute, ClientAddr: clientAddr(o.Trusted), Logger: log,
	})
	if e := errors.Join(err1, err2, err3, err4); e != nil {
		return nil, e
	}
	// Close ends what these two start, and not the end of ctx.
	ctx = context.WithoutCancel(ctx)
	limits := ratelimit.DefaultConfig()
	limits.Devices, limits.Logger = devices, log
	limiter, err := ratelimit.New(ctx, limits)
	if err != nil {
		return nil, err
	}
	r := rules(o)
	s, err := account.New(ctx, account.Config{
		Store: people, Policy: account.SingleOwnerPolicy{}, Authenticator: authn, Hasher: hasher, Limiter: limiter,
		Rules: func() account.Rules { return r }, TOTP: account.TOTPConfig{Sealer: codes, Issuer: "seadex-scout"},
		Rights: Rights(), FailureKey: keys.failures, OnEvent: tellOf(log), Logger: log,
	})
	if err != nil {
		return nil, errors.Join(err, limiter.Shutdown(ctx))
	}
	return &Service{Service: s, limiter: limiter, people: people}, nil
}

// Close ends what Open started.
func (s *Service) Close(ctx context.Context) error {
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

// tellOf writes a line for each change of the accounts, which access itself
// keeps in its security log alone.
func tellOf(log *slog.Logger) func(account.Event) {
	return func(e account.Event) {
		level := slog.LevelInfo
		if e.Kind == account.EventMethodLocked {
			level = slog.LevelWarn
		}
		log.LogAttrs(context.Background(), level, "auth event", attrsOf(
			text("kind", string(e.Kind)), text("method", string(e.Method)), number("user_id", e.UserID), text("actor", actorOf(&e.Actor)),
			number("key_id", e.KeyID), number("passkey_id", e.PasskeyID), number("sessions", int64(len(e.SessionIDs))),
		)...)
	}
}

// Audit writes a line for each request to sign in or to act that is told of.
// It never says the name a request gave, which a stranger typed.
func Audit(log *slog.Logger) func(*http.Request, access.AuditEvent) {
	return func(r *http.Request, e access.AuditEvent) {
		level := slog.LevelInfo
		if !e.Success {
			level = slog.LevelWarn
		}
		log.LogAttrs(r.Context(), level, "auth request", attrsOf(
			text("kind", e.Kind), text("client", e.IP), text("method", string(e.Method)), text("reason", e.Reason),
			number("user_id", e.UserID), number("key_id", e.KeyID),
		)...)
	}
}

func text(key, value string) slog.Attr {
	return slog.String(key, textsafe.SanitizeSingleLine(value))
}

func number(key string, value int64) slog.Attr { return slog.Int64(key, value) }

// attrsOf leaves out what an event says nothing of.
func attrsOf(all ...slog.Attr) []slog.Attr {
	var out []slog.Attr
	for _, a := range all {
		if a.Value.Kind() == slog.KindString && a.Value.String() != "" || a.Value.Kind() == slog.KindInt64 && a.Value.Int64() != 0 {
			out = append(out, a)
		}
	}
	return out
}

// actorOf is who caused an event: an id, never a session's own.
func actorOf(a *account.EventActor) string {
	switch {
	case a.OutOfBand != "":
		return "out_of_band:" + a.OutOfBand
	case a.KeyID != 0:
		return "key:" + strconv.FormatInt(a.KeyID, 10)
	case a.UserID != 0:
		return "user:" + strconv.FormatInt(a.UserID, 10)
	}
	return ""
}
