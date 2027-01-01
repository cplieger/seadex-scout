package main

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/access/accessadmin"
	"github.com/cplieger/access/accesswire"
	libsignin "github.com/cplieger/access/accesswire/signin"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/server"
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
	key *keyFile
	// people is nil while its file or its key does not open, which since says.
	people *signin.Service
	since  time.Time
	// lost is since when its file is damaged or gone, zero for a sound one.
	lost    func() time.Time
	certs   *httpserver.Certs
	trusted *httpserver.TrustedProxies
	names   httpserver.AuthorityRefusals
	// known are the sign-in's own conditions as they were asked last.
	known health.LastKnown
	// hosts are the names of ALLOWED_HOSTS as addresses, "" for an entry that is none, and
	// address the names of the settings, nil until somebody can read them.
	hosts   []string
	address atomic.Pointer[libsignin.Address]
	// byNumber is where somebody opens an app that has no address.
	byNumber string
	// renames run while the certificate for new names is made, one after the other.
	renames  sync.WaitGroup
	renaming sync.Mutex
}

// reachInputs are what a start opens reach over.
type reachInputs struct {
	// db is the people's file, or err why it does not open.
	db  *sqlitestore.DB
	err error
	key *keyFile
	// copy reports that the app or a backup in its folder holds what people
	// made, so that a first setup asks everybody for the code.
	copy func(context.Context) bool
	// lost is reach's, nil in the hold state, which checks no file.
	lost func() time.Time
}

// openReach opens reach. A sign-in that does not open is one ERROR, and the
// checks and the feed go on without it; certificates that do not open are the
// start's failure, since no port could serve.
func openReach(ctx context.Context, d *composeDeps, in *reachInputs) (r *reach, err error) {
	// close ends what these start, not the end of ctx: the ports still drain.
	ctx = context.WithoutCancel(ctx)
	r = &reach{
		key: in.key, lost: in.lost, hosts: make([]string, len(d.listen.hosts)),
		byNumber: "https://<IP address of this server>:" + server.WebPort(d.listen.addr),
	}
	trusted, refused := httpserver.NewTrustedProxies(ctx, d.listen.proxies, slog.Default())
	r.trusted = trusted
	defer func() {
		if err != nil {
			err = errors.Join(err, r.close())
			r = nil
		}
	}()
	for _, at := range refused {
		slog.Error("reach.proxy.refused", "detail", "ignored a trusted proxy that is no address or network, or that names everybody", "variable", envTrustedProxies.String(), "position", at+1)
	}
	for i, h := range d.listen.hosts {
		if h != "" { // what a variable that is not set reads as
			r.hosts[i] = "https://" + h
		}
	}
	_, r.names = httpserver.NewAuthorities(nil, r.hosts)
	for _, at := range r.names.Aliases {
		slog.Error("reach.host.refused", "detail", "ignored an allowed host entry that no host name can match", "variable", wire.AllowedHostsVar, "position", at+1)
	}
	r.openPeople(ctx, d, in) // first, since the certificate has the names of their settings
	r.certs, err = httpserver.OpenCerts(ctx, httpserver.CertConfig{
		Dir: filepath.Join(d.dir, "tls"), TrustBundleFile: filepath.Join(d.dir, "tls-public", "bundle.pem"),
		FixedName: certName, Logger: slog.Default(),
	}, r.authorities())
	return r, err
}

// openPeople opens the sign-in, or says why nobody can sign in.
func (r *reach) openPeople(ctx context.Context, d *composeDeps, in *reachInputs) {
	err := errors.Join(in.key.err, in.err)
	if err == nil {
		r.people, err = signin.Open(ctx, &signin.Options{
			DB: in.db, Settings: d.schema.signIn, Named: r.rename, Keys: in.key.sealer, Trusted: r.trusted.Live, Copy: in.copy, Log: slog.Default(),
		})
	}
	if err == nil {
		return
	}
	r.people, r.since = nil, d.clock.Now()
	slog.Error("auth.accounts.unavailable", "detail", "nobody can sign in and no API key works until this is repaired and the container restarts; the checks and the Torznab feed go on", "error", err)
}

// authorities are the names the app answers to: those of ALLOWED_HOSTS and of the settings.
func (r *reach) authorities() *httpserver.Authorities {
	var address []string
	aliases := slices.Clone(r.hosts)
	if of := r.address.Load(); of != nil {
		address = append(address, string(of.Address))
		for _, a := range of.Aliases {
			aliases = append(aliases, string(a))
		}
	}
	names, _ := httpserver.NewAuthorities(address, aliases)
	return names
}

// openedAt is the address people open the app by, "" while it has none.
func (r *reach) openedAt() string {
	if of := r.address.Load(); of != nil {
		return string(of.Address)
	}
	return ""
}

// rename has the app answer to the names of the settings. It can run inside a save, which must
// not wait for a certificate.
func (r *reach) rename(to libsignin.Address) {
	r.address.Store(&to)
	if r.certs == nil {
		return // the start makes one for them
	}
	r.renames.Go(func() {
		r.renaming.Lock()
		defer r.renaming.Unlock()
		if err := r.certs.Save(r.authorities(), func() error { return nil }); err != nil {
			slog.Warn("tls.certificate.names_failed", "detail", "the certificate for the new names of the app could not be made or not be written; the next start tries again", "error", err)
		}
	})
}

// setAddress is the command that saves where people open the app.
func (r *reach) setAddress(ctx context.Context, address string) (account.RulesImpact, error) {
	return r.people.SetAddress(ctx, address)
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
func (r *reach) conditions(ctx context.Context) []health.Condition {
	certs, since := r.certs.Facts(), r.since
	if since.IsZero() && r.lost != nil {
		since = r.lost()
	}
	return (&healthstate.AccessFacts{AccountsSince: since, Certs: &certs, Proxies: r.trusted.Refused(), Names: r.names, SignIn: append(r.key.conditions(), r.ofSignIn(ctx)...)}).Conditions()
}

func (r *reach) ofSignIn(ctx context.Context) []health.Condition {
	if r.people == nil {
		return nil
	}
	is, err := r.people.Conditions(ctx)
	if err != nil {
		return r.known.Fill(nil, accesswire.ConditionCodes().Names()...)
	}
	return r.known.Fill(is)
}

// accountsLost reports that the people's file cannot be read, is damaged or is gone.
func (r *reach) accountsLost() bool {
	return r.people == nil || r.lost != nil && !r.lost().IsZero()
}

// lockedOut reports that the owner may not be able to sign in: the accounts are lost, or the key
// file that opens their authenticator app is.
func (r *reach) lockedOut() bool { return r.key.lost != "" || r.accountsLost() }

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
		slog.Error("store.data.missing", "detail", "the store is gone, and a backup or the key file of it is still here. To bring a backup back, stop the container, "+
			"find it with `docker compose run --rm seadex-scout store backups` and take it back with `docker compose run --rm seadex-scout store restore <backup>`. "+
			"To begin with nothing, set seadex-scout up in the web UI with the code that `docker exec <container> /seadex-scout admin setup-token` prints. "+
			"With that code the calls under /api/backups/setup/ bring a backup back too, while seadex-scout runs")
		return
	}
	accessadmin.LogSetup(ctx, slog.Default(), r.accounts(), "docker exec <container> /seadex-scout", cmp.Or(r.openedAt(), r.byNumber))
}

// close ends what openReach opened. Call it once the ports have stopped.
func (r *reach) close() error {
	ctx, cancel := context.WithTimeout(context.Background(), reachClose)
	defer cancel()
	var errs []error
	if r.people != nil {
		errs = append(errs, r.people.Close(ctx))
	}
	r.renames.Wait()
	if r.certs != nil {
		errs = append(errs, r.certs.Close())
	}
	return errors.Join(append(errs, r.trusted.Close())...)
}
