// Package accounts is seadex-scout's account store: access's account.Store
// SPI over the accounts and security namespaces of the one bolttable file,
// every write through store.Write's grouped path. No access record is
// marshalled: each has one row struct here, mapped field by field, because
// the records tag their secret fields json:"-".
package accounts

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/sealed"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
)

// InitSeen writes a new account's seen mark in tx, the mark's own write.
// userID is [UserKey] of the new account's ID.
type InitSeen func(tx *store.Tx, userID string, now time.Time) error

// UserKey is the form of a user's ID that keys the user's own rows in other
// slices, triage's seen mark among them.
func UserKey(id int64) string { return strconv.FormatInt(id, 10) }

// Store is the account store over an open file.
type Store struct {
	st       *store.Store
	t        *Tables
	initSeen InitSeen
	// mark is nil outside tests: a test's hook marks the context of the one
	// call whose every commit run its CommitFault fails.
	mark func(context.Context) context.Context
}

var _ account.Store = (*Store)(nil)

// New returns the account store over st's accounts tables t. initSeen must
// not be nil: the composition's hook calls it for each account created.
func New(st *store.Store, t *Tables, initSeen InitSeen) *Store {
	return &Store{st: st, t: t, initSeen: initSeen}
}

// opWrite is every account write, grouped so a burst of counted sign-in
// attempts shares one commit.
var opWrite = store.Op{Name: "accounts.write", Kind: store.KindAction, Batch: true}

// write runs fn in one grouped write. fn may run more than once, and only
// its last run counts, so fn builds whatever it returns afresh each run.
func (s *Store) write(ctx context.Context, fn func(v *txView) error) error {
	if s.mark != nil {
		ctx = s.mark(ctx)
	}
	return s.st.Write(ctx, opWrite, func(tx *store.Tx) error {
		return fn(&txView{t: s.t, r: tx.Read(), w: tx})
	})
}

// opSeen is a new account's seen mark, written apart from its creation:
// the accounts tables are to move to a file of their own, and no write
// spans two files.
var opSeen = store.Op{Name: "accounts.seen", Kind: store.KindAction, Batch: true}

// writeSeen writes userID's seen mark at the account's creation time, read
// from the account: a setup that signs in stamps its event with the
// session's time.
func (s *Store) writeSeen(ctx context.Context, userID int64) error {
	u, found, err := s.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("no account %d", userID)
	}
	return s.st.Write(ctx, opSeen, func(tx *store.Tx) error { return s.initSeen(tx, UserKey(userID), u.CreatedAt) })
}

func (s *Store) read(ctx context.Context, fn func(v *txView) error) error {
	return s.st.View(ctx, func(r *bolttable.ReadTx) error { return fn(&txView{t: s.t, r: r}) })
}

// TxFor is account's view of tx, so an app write runs an account read or
// write, and Rules.MethodUsable, in its own transaction.
func (s *Store) TxFor(tx *store.Tx) account.Tx { return s.viewOf(tx) }

func (s *Store) viewOf(tx *store.Tx) *txView {
	return &txView{t: s.t, r: tx.Read(), w: tx}
}

// Update runs fn in one grouped write.
func (s *Store) Update(ctx context.Context, fn func(tx account.Tx) error) error {
	return s.write(ctx, func(v *txView) error { return fn(v) })
}

// CreateUser implements account.UserStore.
func (s *Store) CreateUser(ctx context.Context, user *access.User) error {
	var id int64
	err := s.write(ctx, func(v *txView) (err error) {
		id, err = v.createUser(user)
		return err
	})
	if err == nil {
		user.ID = id
	}
	return err
}

// CreateInitialUser implements account.UserStore; the owner's seen mark
// commits with the account.
func (s *Store) CreateInitialUser(ctx context.Context, user *access.User) error {
	var id int64
	err := s.write(ctx, func(v *txView) (err error) {
		id, err = v.createInitialUser(user)
		return err
	})
	if err == nil {
		user.ID = id
	}
	return err
}

// UserByID implements account.UserStore.
func (s *Store) UserByID(ctx context.Context, id int64) (user *access.User, found bool, err error) {
	err = s.read(ctx, func(v *txView) error {
		user, found, err = v.UserByID(ctx, id)
		return err
	})
	return user, found, err
}

// UserByUsername implements account.UserStore.
func (s *Store) UserByUsername(ctx context.Context, canonical string) (user *access.User, found bool, err error) {
	err = s.read(ctx, func(v *txView) error {
		user, found, err = v.UserByUsername(ctx, canonical)
		return err
	})
	return user, found, err
}

// UserByOIDC implements account.UserStore.
func (s *Store) UserByOIDC(ctx context.Context, id access.OIDCIdentity) (user *access.User, found bool, err error) {
	err = s.read(ctx, func(v *txView) error {
		user, found, err = v.UserByOIDC(ctx, id)
		return err
	})
	return user, found, err
}

// UserByWebAuthnHandle implements account.UserStore.
func (s *Store) UserByWebAuthnHandle(ctx context.Context, handle []byte) (user *access.User, found bool, err error) {
	err = s.read(ctx, func(v *txView) error {
		user, found, err = v.UserByWebAuthnHandle(ctx, handle)
		return err
	})
	return user, found, err
}

// ListUsers implements account.UserStore.
func (s *Store) ListUsers(ctx context.Context) (users []access.User, err error) {
	err = s.read(ctx, func(v *txView) error {
		users, err = v.ListUsers(ctx)
		return err
	})
	return users, err
}

// UpdateUser implements account.UserStore.
func (s *Store) UpdateUser(ctx context.Context, user *access.User) error {
	return s.write(ctx, func(v *txView) error { return v.UpdateUser(ctx, user) })
}

// DeleteUser implements account.UserStore.
func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	return s.write(ctx, func(v *txView) error { return v.DeleteUser(ctx, id) })
}

// UserCount implements account.UserStore.
func (s *Store) UserCount(ctx context.Context) (n int, err error) {
	err = s.read(ctx, func(v *txView) error {
		n, err = v.UserCount(ctx)
		return err
	})
	return n, err
}

// CreateSession implements account.SessionStore.
func (s *Store) CreateSession(ctx context.Context, sess *access.Session) error {
	return s.write(ctx, func(v *txView) error { return v.CreateSession(ctx, sess) })
}

// SessionByHash implements account.SessionStore.
func (s *Store) SessionByHash(ctx context.Context, tokenHash access.Hash) (sess *access.Session, found bool, err error) {
	err = s.read(ctx, func(v *txView) error {
		sess, found, err = v.SessionByHash(ctx, tokenHash)
		return err
	})
	return sess, found, err
}

// SessionsByUserID implements account.SessionStore.
func (s *Store) SessionsByUserID(ctx context.Context, userID int64) (out []access.Session, err error) {
	err = s.read(ctx, func(v *txView) error {
		out, err = v.SessionsByUserID(ctx, userID)
		return err
	})
	return out, err
}

// UpdateSessionActivity implements account.SessionStore. A read first skips
// the commit of a write that would change nothing; the write decides again.
func (s *Store) UpdateSessionActivity(ctx context.Context, tokenHash access.Hash, act access.SessionActivity) error {
	var due bool
	if err := s.read(ctx, func(v *txView) (err error) {
		due, err = v.activityDue(tokenHash, act)
		return err
	}); err != nil || !due {
		return err
	}
	return s.write(ctx, func(v *txView) error { return v.UpdateSessionActivity(ctx, tokenHash, act) })
}

// RotateSession implements account.SessionStore.
func (s *Store) RotateSession(ctx context.Context, rot account.Rotation) error { //nolint:gocritic // hugeParam: the SPI's signature
	return s.write(ctx, func(v *txView) error { return v.RotateSession(ctx, rot) })
}

// UpdateSessionLabel implements account.SessionStore.
func (s *Store) UpdateSessionLabel(ctx context.Context, ref access.SessionRef, label string) error {
	return s.write(ctx, func(v *txView) error { return v.UpdateSessionLabel(ctx, ref, label) })
}

// DeleteSession implements account.SessionStore.
func (s *Store) DeleteSession(ctx context.Context, ref access.SessionRef) error {
	return s.write(ctx, func(v *txView) error { return v.DeleteSession(ctx, ref) })
}

// DeleteSessionByHash implements account.SessionStore.
func (s *Store) DeleteSessionByHash(ctx context.Context, tokenHash access.Hash) error {
	return s.write(ctx, func(v *txView) error { return v.DeleteSessionByHash(ctx, tokenHash) })
}

// DeleteUserSessions implements account.SessionStore.
func (s *Store) DeleteUserSessions(ctx context.Context, userID int64, exceptID string) (ids []string, err error) {
	err = s.write(ctx, func(v *txView) error {
		ids, err = v.DeleteUserSessions(ctx, userID, exceptID)
		return err
	})
	return ids, err
}

// CreatePasskey implements account.PasskeyStore.
func (s *Store) CreatePasskey(ctx context.Context, cred *access.PasskeyCredential) error {
	var id int64
	err := s.write(ctx, func(v *txView) (err error) {
		id, err = v.createPasskey(cred)
		return err
	})
	if err == nil {
		cred.ID = id
	}
	return err
}

// PasskeysByUserID implements account.PasskeyStore.
func (s *Store) PasskeysByUserID(ctx context.Context, userID int64) (out []access.PasskeyCredential, err error) {
	err = s.read(ctx, func(v *txView) error {
		out, err = v.PasskeysByUserID(ctx, userID)
		return err
	})
	return out, err
}

// UpdatePasskeyAfterLogin implements account.PasskeyStore.
func (s *Store) UpdatePasskeyAfterLogin(ctx context.Context, userID int64, credID []byte, upd access.PasskeyLoginUpdate) error {
	return s.write(ctx, func(v *txView) error { return v.UpdatePasskeyAfterLogin(ctx, userID, credID, upd) })
}

// RenamePasskey implements account.PasskeyStore.
func (s *Store) RenamePasskey(ctx context.Context, ref access.PasskeyRef, name string) error {
	return s.write(ctx, func(v *txView) error { return v.RenamePasskey(ctx, ref, name) })
}

// DeletePasskey implements account.PasskeyStore.
func (s *Store) DeletePasskey(ctx context.Context, ref access.PasskeyRef) error {
	return s.write(ctx, func(v *txView) error { return v.DeletePasskey(ctx, ref) })
}

// DeleteUserPasskeys implements account.PasskeyStore.
func (s *Store) DeleteUserPasskeys(ctx context.Context, userID int64) (ids []int64, err error) {
	err = s.write(ctx, func(v *txView) error {
		ids, err = v.DeleteUserPasskeys(ctx, userID)
		return err
	})
	return ids, err
}

// CreateAPIKey implements account.KeyStore.
func (s *Store) CreateAPIKey(ctx context.Context, key *access.Key) error {
	var id int64
	var lineage []int64
	err := s.write(ctx, func(v *txView) (err error) {
		id, lineage, err = v.createKey(key)
		return err
	})
	if err == nil {
		key.ID, key.LineageIDs = id, lineage
	}
	return err
}

// APIKeyByHash implements account.KeyStore.
func (s *Store) APIKeyByHash(ctx context.Context, hash access.Hash) (key *access.Key, found bool, err error) {
	err = s.read(ctx, func(v *txView) error {
		key, found, err = v.APIKeyByHash(ctx, hash)
		return err
	})
	return key, found, err
}

// ListAPIKeysByUserID implements account.KeyStore.
func (s *Store) ListAPIKeysByUserID(ctx context.Context, userID int64) (keys []access.Key, err error) {
	err = s.read(ctx, func(v *txView) error {
		keys, err = v.ListAPIKeysByUserID(ctx, userID)
		return err
	})
	return keys, err
}

// ListAPIKeys implements account.KeyStore.
func (s *Store) ListAPIKeys(ctx context.Context) (keys []access.Key, err error) {
	err = s.read(ctx, func(v *txView) error {
		keys, err = v.ListAPIKeys(ctx)
		return err
	})
	return keys, err
}

// DeleteAPIKey implements account.KeyStore.
func (s *Store) DeleteAPIKey(ctx context.Context, ref access.KeyRef) error {
	return s.write(ctx, func(v *txView) error { return v.DeleteAPIKey(ctx, ref) })
}

// DeleteUserAPIKeys implements account.KeyStore.
func (s *Store) DeleteUserAPIKeys(ctx context.Context, userID int64) (ids []int64, err error) {
	err = s.write(ctx, func(v *txView) error {
		ids, err = v.DeleteUserAPIKeys(ctx, userID)
		return err
	})
	return ids, err
}

// TouchAPIKey implements account.KeyStore. A read first skips the commit of
// a write that would change nothing; the write decides again.
func (s *Store) TouchAPIKey(ctx context.Context, keyID int64, hash access.Hash, at time.Time) error {
	var due bool
	if err := s.read(ctx, func(v *txView) (err error) {
		_, _, due, err = v.touchDue(keyID, hash, at)
		return err
	}); err != nil || !due {
		return err
	}
	return s.write(ctx, func(v *txView) error { return v.TouchAPIKey(ctx, keyID, hash, at) })
}

// UpdateAPIKeySecret implements account.KeyStore.
func (s *Store) UpdateAPIKeySecret(ctx context.Context, ref access.KeyRef, sec access.KeySecret) error {
	return s.write(ctx, func(v *txView) error { return v.UpdateAPIKeySecret(ctx, ref, sec) })
}

// UpdateAPIKeyLabel implements account.KeyStore.
func (s *Store) UpdateAPIKeyLabel(ctx context.Context, ref access.KeyRef, label string) error {
	return s.write(ctx, func(v *txView) error { return v.UpdateAPIKeyLabel(ctx, ref, label) })
}

// CreateOneTimeToken implements account.TokenStore.
func (s *Store) CreateOneTimeToken(ctx context.Context, tok access.OneTimeToken) error { //nolint:gocritic // hugeParam: the SPI's signature
	return s.write(ctx, func(v *txView) error { return v.CreateOneTimeToken(ctx, tok) })
}

// OneTimeTokenByHash implements account.TokenStore.
func (s *Store) OneTimeTokenByHash(ctx context.Context, hash access.Hash) (tok access.OneTimeToken, found bool, err error) {
	err = s.read(ctx, func(v *txView) error {
		tok, found, err = v.OneTimeTokenByHash(ctx, hash)
		return err
	})
	return tok, found, err
}

// ConsumeOneTimeToken implements account.TokenStore.
func (s *Store) ConsumeOneTimeToken(ctx context.Context, hash access.Hash, now time.Time) (tok access.OneTimeToken, found bool, err error) {
	err = s.write(ctx, func(v *txView) error {
		tok, found, err = v.ConsumeOneTimeToken(ctx, hash, now)
		return err
	})
	return tok, found, err
}

// DeleteOneTimeTokens implements account.TokenStore.
func (s *Store) DeleteOneTimeTokens(ctx context.Context, purpose access.TokenPurpose) (n int, err error) {
	err = s.write(ctx, func(v *txView) error {
		n, err = v.DeleteOneTimeTokens(ctx, purpose)
		return err
	})
	return n, err
}

// LiveOneTimeTokens implements account.TokenStore.
func (s *Store) LiveOneTimeTokens(ctx context.Context, purposes []access.TokenPurpose, now time.Time) (out []access.OneTimeToken, err error) {
	err = s.read(ctx, func(v *txView) error {
		out, err = v.LiveOneTimeTokens(ctx, purposes, now)
		return err
	})
	return out, err
}

// DeleteOneTimeTokensIssuedBy implements account.TokenStore.
func (s *Store) DeleteOneTimeTokensIssuedBy(ctx context.Context, keyIDs []int64) (n int, err error) {
	err = s.write(ctx, func(v *txView) error {
		n, err = v.DeleteOneTimeTokensIssuedBy(ctx, keyIDs)
		return err
	})
	return n, err
}

// CreateKeyAttribution implements account.AttributionStore.
func (s *Store) CreateKeyAttribution(ctx context.Context, a *access.KeyAttribution) error {
	var id int64
	err := s.write(ctx, func(v *txView) (err error) {
		id, err = v.createAttribution(a)
		return err
	})
	if err == nil {
		a.ID = id
	}
	return err
}

// ListKeyAttributions implements account.AttributionStore.
func (s *Store) ListKeyAttributions(ctx context.Context) (out []access.KeyAttribution, err error) {
	err = s.read(ctx, func(v *txView) error {
		out, err = v.ListKeyAttributions(ctx)
		return err
	})
	return out, err
}

// AuthFailure implements account.FailureStore.
func (s *Store) AuthFailure(ctx context.Context, ref account.FailureRef) (f account.FailureCount, found bool, err error) {
	err = s.read(ctx, func(v *txView) error {
		f, found, err = v.AuthFailure(ctx, ref)
		return err
	})
	return f, found, err
}

// PutAuthFailure implements account.FailureStore.
func (s *Store) PutAuthFailure(ctx context.Context, f account.FailureCount) error { //nolint:gocritic // hugeParam: the SPI's signature
	return s.write(ctx, func(v *txView) error { return v.PutAuthFailure(ctx, f) })
}

// UnreportedLocks implements account.FailureStore.
func (s *Store) UnreportedLocks(ctx context.Context) (out []account.FailureCount, err error) {
	err = s.read(ctx, func(v *txView) error {
		out, err = v.UnreportedLocks(ctx)
		return err
	})
	return out, err
}

// DeleteAuthFailures implements account.FailureStore.
func (s *Store) DeleteAuthFailures(ctx context.Context, name string, methods []access.Method) error {
	return s.write(ctx, func(v *txView) error { return v.DeleteAuthFailures(ctx, name, methods) })
}

// DeleteAuthFailure implements account.FailureStore.
func (s *Store) DeleteAuthFailure(ctx context.Context, ref account.FailureRef) error {
	return s.write(ctx, func(v *txView) error { return v.DeleteAuthFailure(ctx, ref) })
}

// UsersWaiting implements account.UserStore.
func (s *Store) UsersWaiting(ctx context.Context, limit int) (users []access.User, err error) {
	err = s.read(ctx, func(v *txView) error {
		users, err = v.UsersWaiting(ctx, limit)
		return err
	})
	return users, err
}

// TOTPByUserID implements account.SecondFactorStore.
func (s *Store) TOTPByUserID(ctx context.Context, userID int64) (rec access.TOTP, found bool, err error) {
	err = s.read(ctx, func(v *txView) error {
		rec, found, err = v.TOTPByUserID(ctx, userID)
		return err
	})
	return rec, found, err
}

// SetTOTP implements account.SecondFactorStore.
func (s *Store) SetTOTP(ctx context.Context, rec access.TOTP) error {
	return s.write(ctx, func(v *txView) error { return v.SetTOTP(ctx, rec) })
}

// DeleteTOTP implements account.SecondFactorStore.
func (s *Store) DeleteTOTP(ctx context.Context, userID int64) error {
	return s.write(ctx, func(v *txView) error { return v.DeleteTOTP(ctx, userID) })
}

// ListTOTP implements account.SecondFactorStore.
func (s *Store) ListTOTP(ctx context.Context, afterUserID int64, limit int) (out []access.TOTP, err error) {
	err = s.read(ctx, func(v *txView) error {
		out, err = v.ListTOTP(ctx, afterUserID, limit)
		return err
	})
	return out, err
}

// RecoveryCodeByUserID implements account.SecondFactorStore.
func (s *Store) RecoveryCodeByUserID(ctx context.Context, userID int64) (rec access.RecoveryCode, found bool, err error) {
	err = s.read(ctx, func(v *txView) error {
		rec, found, err = v.RecoveryCodeByUserID(ctx, userID)
		return err
	})
	return rec, found, err
}

// SetRecoveryCode implements account.SecondFactorStore.
func (s *Store) SetRecoveryCode(ctx context.Context, rec access.RecoveryCode) error {
	return s.write(ctx, func(v *txView) error { return v.SetRecoveryCode(ctx, rec) })
}

// DeleteRecoveryCode implements account.SecondFactorStore.
func (s *Store) DeleteRecoveryCode(ctx context.Context, userID int64) error {
	return s.write(ctx, func(v *txView) error { return v.DeleteRecoveryCode(ctx, userID) })
}

// TemporaryPasswordByUserID implements account.TemporaryPasswordStore.
func (s *Store) TemporaryPasswordByUserID(ctx context.Context, userID int64) (rec access.TemporaryPassword, found bool, err error) {
	err = s.read(ctx, func(v *txView) error {
		rec, found, err = v.TemporaryPasswordByUserID(ctx, userID)
		return err
	})
	return rec, found, err
}

// SetTemporaryPassword implements account.TemporaryPasswordStore.
func (s *Store) SetTemporaryPassword(ctx context.Context, rec access.TemporaryPassword) error {
	return s.write(ctx, func(v *txView) error { return v.SetTemporaryPassword(ctx, rec) })
}

// DeleteTemporaryPassword implements account.TemporaryPasswordStore.
func (s *Store) DeleteTemporaryPassword(ctx context.Context, userID int64) error {
	return s.write(ctx, func(v *txView) error { return v.DeleteTemporaryPassword(ctx, userID) })
}

// SSOMode implements account.SSOModeStore.
func (s *Store) SSOMode(ctx context.Context) (mode account.SSOMode, set bool, err error) {
	err = s.read(ctx, func(v *txView) error {
		mode, set, err = v.SSOMode(ctx)
		return err
	})
	return mode, set, err
}

// SetSSOMode implements account.SSOModeStore.
func (s *Store) SetSSOMode(ctx context.Context, mode account.SSOMode) error {
	return s.write(ctx, func(v *txView) error { return v.SetSSOMode(ctx, mode) })
}

// PruneAuthFailures implements account.FailureStore.
func (s *Store) PruneAuthFailures(ctx context.Context, keep []string) (n int64, err error) {
	err = s.write(ctx, func(v *txView) error {
		n, err = v.PruneAuthFailures(ctx, keep)
		return err
	})
	return n, err
}

var (
	errLimit    = errors.New("accounts: limit below 1")
	errTimeouts = errors.New("accounts: cleanup timeouts not positive")
)

// CleanupExpiredSessions implements account.Sweeper. It refuses a limit
// below 1 and a timeout that is not positive.
func (s *Store) CleanupExpiredSessions(ctx context.Context, now time.Time, timeouts access.SessionTimeouts, limit int) ([]access.SessionRef, error) {
	switch {
	case limit < 1:
		return nil, errLimit
	case timeouts.Idle <= 0 || timeouts.Absolute <= 0:
		return nil, errTimeouts
	}
	var refs []access.SessionRef
	err := s.write(ctx, func(v *txView) (err error) {
		refs, err = v.cleanupSessions(now, timeouts, limit)
		return err
	})
	if err != nil {
		return nil, err
	}
	return refs, nil
}

// CleanupExpiredOneTimeTokens implements account.Sweeper.
func (s *Store) CleanupExpiredOneTimeTokens(ctx context.Context, now time.Time) (n int64, err error) {
	err = s.write(ctx, func(v *txView) error {
		n, err = v.cleanupTokens(now)
		return err
	})
	return n, err
}

// ClearRetiredAPIKeySecrets implements account.Sweeper.
func (s *Store) ClearRetiredAPIKeySecrets(ctx context.Context, now time.Time, limit int) (n int, err error) {
	if limit < 1 {
		return 0, errLimit
	}
	err = s.write(ctx, func(v *txView) error {
		n, err = v.clearRetiredKeys(now, limit)
		return err
	})
	return n, err
}

// Secrets is the app's keys: the failure-name HMAC key (access's
// Config.FailureKey), and the device-cookie and TOTP sealers' keys, derived
// from the key file's Sealer and never stored.
type Secrets struct {
	FailureKey []byte
	DeviceKey  []byte
	TOTPKey    []byte
}

// secretsKey is the one row of accounts.secrets.
const secretsKey = 1

// failureKeyPurpose seals the stored failure key. The failure key is stored,
// not derived, because failure names must outlive a key rotation.
const failureKeyPurpose sealed.Purpose = "seadex-scout/accounts/failure-key"

// deviceLabel is the device key's label under generation, so a new
// generation untrusts every device cookie.
func deviceLabel(generation string) sealed.Label {
	return sealed.Label("seadex-scout/accounts/device/" + generation)
}

// totpLabel is the TOTP sealer's key label. It carries no generation: a
// new label would leave every stored TOTP secret unopenable.
const totpLabel sealed.Label = "seadex-scout/accounts/totp"

// generationLen is a generation's length: 16 random bytes in lowercase hex.
const generationLen = 32

// OpSecrets is the write EnsureSecrets runs in: its own transaction, so a
// refusal fails no other start step.
var OpSecrets = store.Op{Name: "accounts.secrets", Kind: store.KindAction}

// EnsureSecrets creates the row in tx when the file holds none: a new failure
// key sealed by keys and a new device generation. It never rewrites a
// stored row, and answers HasSecrets' error for one that does not decode, or
// keys' error (sealed.ErrNoKey for a Sealer holding none) with nothing
// written.
func (t *Tables) EnsureSecrets(tx *store.Tx, keys *sealed.Sealer) error {
	found, err := t.HasSecrets(tx.Read())
	if err != nil || found {
		return err
	}
	failure, err := keys.SealAtRest(failureKeyPurpose, access.GenerateSealerKey())
	if err != nil {
		return fmt.Errorf("accounts.secrets: seal the failure key: %w", err)
	}
	var gen [generationLen / 2]byte
	_, _ = rand.Read(gen[:]) // never fails: crypto/rand.Read's doc
	return t.secrets.Put(tx.Tx, secretsKey, &secretsRow{FailureKey: failure, DeviceGeneration: hex.EncodeToString(gen[:])})
}

// HasSecrets reports whether the file holds the row, which only a key file
// opens. A row that does not decode answers an error wrapping
// bolttable.ErrCorrupt.
func (t *Tables) HasSecrets(r *store.ReadTx) (bool, error) {
	_, found, err := t.secrets.Get(r, secretsKey)
	return found, err
}

// Secrets opens the key pair under keys; found is false before EnsureSecrets
// committed. A row of the wrong shape answers an error wrapping
// bolttable.ErrCorrupt that names accounts.secrets; a failure key keys does
// not open answers keys' error (sealed.ErrInvalid, sealed.ErrNoKey).
func (t *Tables) Secrets(r *store.ReadTx, keys *sealed.Sealer) (Secrets, bool, error) {
	row, found, err := t.secrets.Get(r, secretsKey)
	if err != nil || !found {
		return Secrets{}, false, err
	}
	if row.FailureKey == "" || !isGeneration(row.DeviceGeneration) {
		return Secrets{}, false, t.corruptSecrets("no sealed failure key or no device generation")
	}
	failure, _, err := keys.OpenAtRest(failureKeyPurpose, row.FailureKey)
	if err != nil {
		return Secrets{}, false, fmt.Errorf("accounts.secrets: open the failure key: %w", err)
	}
	if len(failure) != access.SealerKeySize {
		return Secrets{}, false, t.corruptSecrets(fmt.Sprintf("a failure key of %d bytes, want %d", len(failure), access.SealerKeySize))
	}
	device, err := keys.Subkey(deviceLabel(row.DeviceGeneration))
	if err != nil {
		return Secrets{}, false, fmt.Errorf("accounts.secrets: derive the device key: %w", err)
	}
	totpKey, err := keys.Subkey(totpLabel)
	if err != nil {
		return Secrets{}, false, fmt.Errorf("accounts.secrets: derive the TOTP key: %w", err)
	}
	return Secrets{FailureKey: failure, DeviceKey: device[:], TOTPKey: totpKey[:]}, true, nil
}

func (*Tables) corruptSecrets(what string) error {
	return fmt.Errorf("%w: table %s.%s, key %d: %s", bolttable.ErrCorrupt,
		store.AccountSecrets.Namespace.Name, store.AccountSecrets.Name, secretsKey, what)
}

func isGeneration(g string) bool {
	if len(g) != generationLen {
		return false
	}
	_, err := hex.DecodeString(g)
	return err == nil && g == strings.ToLower(g)
}

// DeleteSessions deletes every session record: the restore step's part, so
// no session of the restored backup signs in again.
func (t *Tables) DeleteSessions(tx *store.Tx) error {
	var ids [][]byte
	err := t.sessions.Scan(tx.Read(), bolttable.Range{}, func(id []byte, _ *sessionRow) (bool, error) {
		ids = append(ids, id)
		return true, nil
	})
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := t.sessions.Delete(tx.Tx, id); err != nil {
			return err
		}
	}
	return nil
}

// KeyNames lists every API key in id order, by label and creation time, for
// the restore record.
func (t *Tables) KeyNames(tx *store.Tx) ([]store.RestoredKey, error) {
	var out []store.RestoredKey
	err := t.keys.Scan(tx.Read(), bolttable.Range{}, func(_ uint64, row *keyRow) (bool, error) {
		out = append(out, store.RestoredKey{Kind: "api", Name: row.Label, CreatedAt: row.CreatedAt.Time()})
		return true, nil
	})
	return out, err
}
