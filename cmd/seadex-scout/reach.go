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
	// lost is since when its file is damaged or gone, and which of both, zero for a sound one.
	lost    func() (at time.Time, gone bool)
	certs   *httpserver.Certs
	trusted *httpserver.TrustedProxies
	names   httpserver.AuthorityRefusals
	// known are the sign-in's own conditions as they were asked last.
	known health.LastKnown
	// hosts are the names of ALLOWED_HOSTS as addresses, "" for an entry that is none, and
	// address the names of the settings, nil until somebody can read them.
	hosts   []string
	address atomic.Pointer[libsignin.Address]
	// open are the keys that everybody on the machine can open, and tls is the certificate's folder.
	open openFiles
	tls  string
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
	// held is that the app's store did not open, so that nothing runs.
	held bool
	// copy reports that the app or a backup in its folder holds what people
	// made, so that a first setup asks everybody for the code.
	copy func(context.Context) bool
	// lost is reach's, nil in the hold state, which checks no file.
	lost func() (at time.Time, gone bool)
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
		slog.Error("envx.value.malformed", "detail", "ignored a trusted proxy that is no address or network, or that names everybody", "key", envTrustedProxies.String(), "position", at+1)
	}
	for i, h := range d.listen.hosts {
		if h != "" { // what a variable that is not set reads as
			r.hosts[i] = "https://" + h
		}
	}
	_, r.names = httpserver.NewAuthorities(nil, r.hosts)
	for _, at := range r.names.Aliases {
		slog.Error("envx.value.malformed", "detail", "ignored an allowed host entry that no host name can match", "key", wire.AllowedHostsVar, "position", at+1)
	}
	r.openPeople(ctx, d, in) // first, since the certificate has the names of their settings
	r.tls = filepath.Join(d.dir, "tls")
	r.certs, err = httpserver.OpenCerts(ctx, httpserver.CertConfig{
		Dir: r.tls, TrustBundleFile: filepath.Join(d.dir, "tls-public", "bundle.pem"),
		FixedName: certName, Logger: slog.Default(),
	}, r.authorities())
	if err == nil {
		r.open.look(r.key.path, r.tls, d.clock.Now())
	}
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
	says := "nobody can sign in and no API key works until this is repaired and the container restarts; the checks and the Torznab feed go on"
	if in.held {
		says = "nobody can sign in, no API key works and no check runs until the files of the store can be opened; the line store.file.open_failed says what helps, and whether seadex-scout then goes on by itself"
	}
	slog.Error("auth.accounts.unavailable", "detail", says, "error", err)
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
		if at, gone := r.lost(); !gone { // for a file that went away store_gone speaks
			since = at
		}
	}
	return (&healthstate.AccessFacts{AccountsSince: since, Certs: &certs, Proxies: r.trusted.Refused(), Names: r.names, SignIn: slices.Concat(r.key.conditions(ctx), r.open.conditions(), r.ofSignIn(ctx))}).Conditions()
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
	if r.people == nil || r.lost == nil {
		return r.people == nil
	}
	at, _ := r.lost()
	return !at.IsZero()
}

// lockedOut reports that the owner may not be able to sign in, now or after a restart: the
// accounts are lost, or the key file that opens their authenticator app is.
func (r *reach) lockedOut() bool {
	return r.key.lost != "" || r.key.gone.Load() != nil || r.accountsLost()
}

var errNoAccounts = errors.New("the accounts are not open")

// owned reports whether somebody has set the app up, or why nobody can tell.
func (r *reach) owned(ctx context.Context) (is bool, err error) {
	if r.people == nil {
		return false, errNoAccounts
	}
	st, err := r.people.State(ctx, account.Client{})
	return err == nil && !st.SetupRequired, err
}

// sayHowToSetUp tells the start's log how the first person gets in, while there is nobody.
func (r *reach) sayHowToSetUp(ctx context.Context) {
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
