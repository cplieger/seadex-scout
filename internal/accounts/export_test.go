package accounts

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/access/oidc"
	"github.com/cplieger/access/webauthn"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/sealed"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
	"github.com/cplieger/seadex-scout/internal/settings"
)

type armedKey struct{}

// ErrArmed is the commit fault ArmedFault injects.
var ErrArmed = errors.New("accounts test: armed commit fault")

// ArmedFault is a store.Options.CommitFault failing every commit run of a
// call whose context Arm marked.
func ArmedFault(ctx context.Context) error {
	if ctx.Value(armedKey{}) != nil {
		return ErrArmed
	}
	return nil
}

// Arm makes s's next write call carry the mark ArmedFault fails, so every
// run of that call, a grouped commit's solo re-run included, fails through
// bolttable's ErrCommit path.
func Arm(s *Store) (arm func()) {
	var armed atomic.Bool
	s.mark = func(ctx context.Context) context.Context {
		if armed.CompareAndSwap(true, false) {
			return context.WithValue(ctx, armedKey{}, true)
		}
		return ctx
	}
	return func() { armed.Store(true) }
}

// PutSecrets stores the row as given, bypassing EnsureSecrets' generation.
func PutSecrets(tx *store.Tx, t *Tables, failure, generation string) error {
	return t.secrets.Put(tx.Tx, secretsKey, &secretsRow{FailureKey: failure, DeviceGeneration: generation})
}

// FailureKeyPurpose is the purpose the stored failure key is sealed for.
const FailureKeyPurpose = failureKeyPurpose

// DeviceLabel is the device key's label under generation.
func DeviceLabel(generation string) sealed.Label { return deviceLabel(generation) }

// FailuresOutside runs PruneAuthFailures' scan in a read transaction and
// returns how many records the prune would delete; it deletes none.
func FailuresOutside(ctx context.Context, s *Store, keep []string) (n int, err error) {
	err = s.read(ctx, func(v *txView) error {
		gone, err := v.failuresOutside(keep)
		n = len(gone)
		return err
	})
	return n, err
}

// Failures lists every stored failure record.
func Failures(ctx context.Context, s *Store) (out []account.FailureCount, err error) {
	err = s.read(ctx, func(v *txView) error {
		return v.t.failures.Scan(v.r, bolttable.Range{}, func(ref account.FailureRef, row *failureRow) (bool, error) {
			out = append(out, row.failure(ref))
			return true, nil
		})
	})
	return out, err
}

// PutLogIP stores a change entry at seq whose IP is ip as given, bypassing
// AppendLog's encoding.
func PutLogIP(tx *store.Tx, t *Tables, seq uint64, ip string) error {
	return t.log.Put(tx.Tx, seq, &logRow{Class: "change", IP: ip})
}

// RawSecrets reads the stored row without Secrets' checks.
func RawSecrets(r *store.ReadTx, t *Tables) (failure, generation string, found bool, err error) {
	row, found, err := t.secrets.Get(r, secretsKey)
	return row.FailureKey, row.DeviceGeneration, found, err
}

// RulesOf is the Rules a's account service reads now.
func RulesOf(a *Auth) account.Rules { return a.security.Load().rules }

// RelyingPartyOf is the relying party a's account service reads now.
func RelyingPartyOf(a *Auth) *webauthn.RelyingParty { return a.security.Load().rp.rp }

// ProviderOf is the OIDC provider a has built, nil while none.
func ProviderOf(a *Auth) *oidc.Provider { return a.oidc.Load().provider }

// AgeSessions moves every stored session's times back by d, as d passing
// would.
func AgeSessions(tx *store.Tx, t *Tables, d time.Duration) error {
	rows := map[string]sessionRow{}
	err := t.sessions.Scan(tx.Read(), bolttable.Range{}, func(id []byte, r *sessionRow) (bool, error) {
		rows[string(id)] = *r
		return true, nil
	})
	if err != nil {
		return err
	}
	back := func(m store.Millis) store.Millis { return store.MillisOf(m.Time().Add(-d)) }
	for id, r := range rows {
		r.CreatedAt, r.LastActivity = back(r.CreatedAt), back(r.LastActivity)
		if r.AuthTime != 0 {
			r.AuthTime = back(r.AuthTime)
		}
		if err := t.sessions.Put(tx.Tx, []byte(id), &r); err != nil {
			return err
		}
	}
	return nil
}

// OIDCConfigOf is the oidc.Config a's builder would build the published
// spec's provider from.
func OIDCConfigOf(a *Auth) oidc.Config {
	return a.builder.config(a.oidc.Load())
}

// Held is what an operation that loaded a's published values now reads
// through them, for as long as it runs.
func Held(a *Auth) func() (account.Rules, *webauthn.RelyingParty, access.SessionTimeouts) {
	p := a.security.Load()
	return func() (account.Rules, *webauthn.RelyingParty, access.SessionTimeouts) {
		return p.rules, p.rp.rp, p.timeouts
	}
}

// RulesFor are the rules a would publish for sec, publishing nothing.
func RulesFor(a *Auth, sec *settings.Security) (account.Rules, error) {
	p, err := a.publish(sec)
	if err != nil {
		return account.Rules{}, err
	}
	return p.rules, nil
}

// TestOptions are the clocks ComposeWith replaces; a zero field keeps the
// production one.
type TestOptions struct {
	SetupTicks <-chan time.Time
	// OIDCRetry arms the OIDC builder's retry after a failed discovery.
	OIDCRetry       func() <-chan time.Time
	CleanupInterval time.Duration
}

// ComposeWith is Compose under o's clocks.
func ComposeWith(ctx context.Context, d *Deps, o TestOptions) (*Auth, error) {
	return compose(ctx, d, composeOptions{setupTicks: o.SetupTicks, oidcRetry: o.OIDCRetry, cleanupInterval: o.CleanupInterval})
}

// HooksOf is a's account.Config.OnEvent and accesshttp.Config.Audit.
func HooksOf(a *Auth) (onEvent func(account.Event), audit func(*http.Request, access.AuditEvent)) {
	return a.onEvent, a.onAudit
}

// EndsSessions is the kind table's answer for k; listed is false for a kind
// the table does not classify.
func EndsSessions(k account.EventKind) (closes, listed bool) {
	closes, listed = endsSessions[k]
	return closes, listed
}

// OIDCCallback is the path a provider's redirect URL ends in.
const OIDCCallback = oidcCallback
