package main

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/cplieger/access/account"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/signin"
	"github.com/cplieger/seadex-scout/internal/wire"
)

const (
	// certName is a name the certificate always carries. No public DNS answers
	// it.
	certName = "seadex-scout.internal"
	// reachClose bounds the wait for the sign-in's last writes at the end.
	reachClose = 10 * time.Second
)

// reach is how people and programs reach the app: the sign-in, the
// certificates and the two lists of the start. The normal start and the hold
// state open it alike, since people sign in in both.
type reach struct {
	// people is nil while its file or its key does not open, which since says.
	people *signin.Service
	since  time.Time
	// damaged is when its file was found damaged since, zero for never.
	damaged func() time.Time
	certs   *httpserver.Certs
	trusted *httpserver.TrustedProxies
	names   httpserver.AuthorityRefusals
}

// reachInputs are what a start opens reach over.
type reachInputs struct {
	// db is the people's file, or err why it does not open.
	db   *sqlitestore.DB
	err  error
	keys *sealed.Sealer
	// copy reports that the app or a backup in its folder holds what people
	// made, so that a first setup asks everybody for the code.
	copy func(context.Context) bool
	// damaged is reach's, nil in the hold state, which checks no file.
	damaged func() time.Time
}

// openReach opens reach. A sign-in that does not open is one ERROR, and the
// checks and the feed go on without it; certificates that do not open are the
// start's failure, since no port could serve.
func openReach(ctx context.Context, d *composeDeps, in *reachInputs) (r *reach, err error) {
	// close ends what these start, not the end of ctx: the ports still drain.
	ctx = context.WithoutCancel(ctx)
	r = &reach{damaged: in.damaged}
	trusted, refused := httpserver.NewTrustedProxies(ctx, d.listen.proxies, slog.Default())
	r.trusted = trusted
	defer func() {
		if err != nil {
			err = errors.Join(err, r.close())
			r = nil
		}
	}()
	for _, at := range refused {
		slog.Error("ignored a trusted proxy that is no address or network, or that names everybody", "variable", envTrustedProxies.String(), "position", at+1)
	}
	aliases := make([]string, len(d.listen.hosts))
	for i, h := range d.listen.hosts {
		if h != "" { // what a variable that is not set reads as
			aliases[i] = "https://" + h
		}
	}
	authorities, names := httpserver.NewAuthorities(nil, aliases)
	r.names = names
	for _, at := range names.Aliases {
		slog.Error("ignored an allowed host entry that no host name can match", "variable", wire.AllowedHostsVar, "position", at+1)
	}
	if r.certs, err = httpserver.OpenCerts(ctx, httpserver.CertConfig{
		Dir: filepath.Join(d.dir, "tls"), TrustBundleFile: filepath.Join(d.dir, "tls-public", "bundle.pem"),
		FixedName: certName, Logger: slog.Default(),
	}, authorities); err != nil {
		return r, err
	}
	perr := in.err
	if perr == nil {
		r.people, perr = signin.Open(ctx, &signin.Options{
			DB: in.db, Keys: in.keys, Trusted: trusted.Live, Copy: in.copy, Log: slog.Default(),
		})
	}
	if perr != nil {
		r.people, r.since = nil, d.clock.Now()
		if errors.Is(perr, sealed.ErrInvalid) {
			slog.Error("the key file is not the one the accounts were made with, so nobody can sign in and no API key works; put that one back at this path and restart the container; the checks and the Torznab feed go on",
				"path", d.keyPath, "error", perr)
			return r, nil
		}
		slog.Error("nobody can sign in and no API key works until this is repaired and the container restarts; the checks and the Torznab feed go on", "error", perr)
	}
	return r, nil
}

// accounts is the account service for the admin commands, nil while the
// people's file is not open.
func (r *reach) accounts() *account.Service {
	if r.people == nil {
		return nil
	}
	return r.people.Service
}

// conditions are what is wrong now with how people reach the app.
func (r *reach) conditions() []health.Condition {
	certs, since := r.certs.Facts(), r.since
	if since.IsZero() && r.damaged != nil {
		since = r.damaged()
	}
	return (&healthstate.AccessFacts{AccountsSince: since, Certs: &certs, Proxies: r.trusted.Refused(), Names: r.names}).Conditions()
}

// accountsLost reports that the people's file cannot be read or is damaged.
func (r *reach) accountsLost() bool {
	return r.people == nil || r.damaged != nil && !r.damaged().IsZero()
}

// unowned reports that nobody has set the app up. Where nobody can tell, somebody has.
func (r *reach) unowned(ctx context.Context) bool {
	if r.people == nil {
		return false
	}
	st, err := r.people.State(ctx, account.Client{})
	return err == nil && st.SetupRequired
}

// sayHowToSetUp tells the start's log how the first person gets in, while
// there is nobody, and with lost what somebody does whose store is gone.
func (r *reach) sayHowToSetUp(ctx context.Context, lost bool) {
	if lost {
		slog.Error("the store is gone, and a backup or the key file of it is still here. To bring a backup back, stop the container, " +
			"find it with `docker compose run --rm seadex-scout store backups` and take it back with `docker compose run --rm seadex-scout store restore <backup>`. " +
			"To begin with nothing, set seadex-scout up in the web UI with the code that `docker exec <container> /seadex-scout admin setup-token` prints")
		return
	}
	if !r.unowned(ctx) {
		return
	}
	slog.Info("nobody has an account yet: open the web UI at its address in numbers from your home network and set one up. " +
		"From anywhere else, or by a name, the setup asks for the code that `docker exec <container> /seadex-scout admin setup-token` prints")
}

// close ends what openReach opened. Call it once the ports have stopped.
func (r *reach) close() error {
	ctx, cancel := context.WithTimeout(context.Background(), reachClose)
	defer cancel()
	var errs []error
	if r.people != nil {
		errs = append(errs, r.people.Close(ctx))
	}
	if r.certs != nil {
		errs = append(errs, r.certs.Close())
	}
	return errors.Join(append(errs, r.trusted.Close())...)
}
