package main

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"slices"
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
)

// reachClose bounds the wait for the sign-in's last writes at the end.
const reachClose = 10 * time.Second

// reach is how people and programs reach the app: the sign-in and the ports. The normal start and
// the hold state open it alike, since people sign in in both.
type reach struct {
	key *keyFile
	// people is nil while its file or its key does not open, which since says.
	people *signin.Service
	since  time.Time
	// lost is since when its file is damaged or gone, and which of both, zero for a sound one.
	lost func() (at time.Time, gone bool)
	// ports are nil until openPorts.
	ports atomic.Pointer[httpserver.Ports]
	// known are the sign-in's own conditions as they were asked last.
	known health.LastKnown
	// address are the names of the settings, nil until somebody can read them.
	address atomic.Pointer[libsignin.Address]
	// open are the keys that everybody on the machine can open, and tls is the certificate's folder.
	open openFiles
	tls  string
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

// openReach opens reach but for its ports. A sign-in that does not open is one ERROR, and the
// checks and the feed go on without it.
func openReach(ctx context.Context, d *composeDeps, in *reachInputs) *reach {
	r := &reach{key: in.key, lost: in.lost, tls: filepath.Join(d.dir, "tls")}
	r.openPeople(context.WithoutCancel(ctx), d, in) // close ends what it starts, and not the end of ctx
	return r
}

// portError is a port that does not open. Its text is the library's, which names the variable of
// the port and a fixed reason, never what stands in the variable.
type portError struct{ error }

func (e *portError) Unwrap() error { return e.error }

// openPorts opens the ports, on which srv answers, by what the settings of the sign-in say.
func (r *reach) openPorts(ctx context.Context, d *composeDeps, srv *server.Server) error {
	c := httpserver.PortsConfig{Name: "seadex-scout", DataDir: d.dir, Addrs: server.Addrs(d.listen.addr, d.listen.plain, d.listen.ops), Logger: slog.Default()}
	srv.Ops(&c)
	ports, err := d.schema.signIn.Reach.OpenPorts(ctx, &c)
	if errors.Is(err, httpserver.ErrPortsCertificates) {
		return err
	}
	if err != nil {
		return &portError{err}
	}
	r.ports.Store(ports)
	r.open.look(r.key.path, r.tls, d.clock.Now())
	return nil
}

// visitor is who a request comes from, and trusted are the proxies whose word on that is taken.
func (r *reach) visitor(of *http.Request) httpserver.Visitor {
	if ports := r.ports.Load(); ports != nil {
		return ports.Visitor(of)
	}
	return httpserver.Visitor{}
}

func (r *reach) trusted() []netip.Prefix {
	if ports := r.ports.Load(); ports != nil {
		return ports.TrustedProxies().Live()
	}
	return nil
}

// openPeople opens the sign-in, or says why nobody can sign in.
func (r *reach) openPeople(ctx context.Context, d *composeDeps, in *reachInputs) {
	err := errors.Join(in.key.err, in.err)
	if err == nil {
		r.people, err = signin.Open(ctx, &signin.Options{
			DB: in.db, Settings: d.schema.signIn, Named: func(a libsignin.Address) { r.address.Store(&a) }, Keys: in.key.sealer, Visitor: r.visitor, Copy: in.copy, Log: slog.Default(),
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

// openedAt is the address people open the app by, "" while it has none.
func (r *reach) openedAt() string {
	if of := r.address.Load(); of != nil {
		return string(of.Address)
	}
	return ""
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
	since := r.since
	if since.IsZero() && r.lost != nil {
		if at, gone := r.lost(); !gone { // for a file that went away store_gone speaks
			since = at
		}
	}
	var ofPorts []health.Condition
	if ports := r.ports.Load(); ports != nil {
		ofPorts = ports.Conditions()
	}
	return healthstate.AccessConditions(since, slices.Concat(r.key.conditions(ctx), r.open.conditions(), r.ofSignIn(ctx), ofPorts))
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
	_, port, _ := net.SplitHostPort(r.ports.Load().Addrs().HTTPS) // of a port that is open
	byNumber := "https://<IP address of this server>:" + port     // where somebody opens an app that has no address
	accessadmin.LogSetup(ctx, slog.Default(), r.accounts(), "docker exec <container> /seadex-scout", cmp.Or(r.openedAt(), byNumber))
}

// close ends what openReach and openPorts opened. Call it once no port serves any more.
func (r *reach) close() error {
	ctx, cancel := context.WithTimeout(context.Background(), reachClose)
	defer cancel()
	var errs []error
	if r.people != nil {
		errs = append(errs, r.people.Close(ctx))
	}
	if ports := r.ports.Load(); ports != nil {
		errs = append(errs, ports.Close())
	}
	return errors.Join(errs...)
}
