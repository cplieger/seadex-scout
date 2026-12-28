package accounts

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/bolttable"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
)

// Tables are the accounts and security namespaces' tables, declared before Open.
type Tables struct {
	users         *bolttable.Table[uint64, userRow]
	byUsername    *bolttable.Index[uint64, userRow]
	byOIDC        *bolttable.Index[uint64, userRow]
	byHandle      *bolttable.Index[uint64, userRow]
	sessions      *bolttable.Table[[]byte, sessionRow]
	sessionHash   *bolttable.Index[[]byte, sessionRow]
	sessionUser   *bolttable.Index[[]byte, sessionRow]
	passkeys      *bolttable.Table[uint64, passkeyRow]
	byCredential  *bolttable.Index[uint64, passkeyRow]
	passkeyUser   *bolttable.Index[uint64, passkeyRow]
	keys          *bolttable.Table[uint64, keyRow]
	keyHash       *bolttable.Index[uint64, keyRow]
	keyUser       *bolttable.Index[uint64, keyRow]
	attributions  *bolttable.Table[uint64, attributionRow]
	tokens        *bolttable.Table[[]byte, tokenRow]
	failures      *bolttable.Table[account.FailureRef, failureRow]
	secrets       *bolttable.Table[uint64, secretsRow]
	totp          *bolttable.Table[uint64, totpRow]
	recovery      *bolttable.Table[uint64, recoveryCodeRow]
	tempPasswords *bolttable.Table[uint64, tempPasswordRow]
	ssoMode       *bolttable.Table[uint64, ssoModeRow]
	log           *bolttable.Table[uint64, logRow]
	logByClass    *bolttable.Index[uint64, logRow]
	logClasses    *bolttable.Table[[]byte, logClassRow]
}

// The unique index names a conflict maps to an access sentinel by.
const (
	ixUsername   = "users.by_username"
	ixOIDC       = "users.by_oidc"
	ixHandle     = "users.by_handle"
	ixWebAuthnID = "passkeys.by_credential"
)

// Declare defines the accounts and security tables in s.
func Declare(s *store.Schema) (*Tables, error) {
	t := &Tables{}
	if err := t.declareUsers(s); err != nil {
		return nil, err
	}
	if err := t.declareCredentials(s); err != nil {
		return nil, err
	}
	var err error
	if t.attributions, err = store.Define[uint64, attributionRow](s, store.AccountKeyAttributions, bolttable.Uint64Key{}, 1); err != nil {
		return nil, err
	}
	if t.tokens, err = store.Define[[]byte, tokenRow](s, store.AccountTokens, bolttable.BytesKey{}, 1); err != nil {
		return nil, err
	}
	if t.failures, err = store.Define[account.FailureRef, failureRow](s, store.AccountAuthFailures, failureKey{}, 1); err != nil {
		return nil, err
	}
	if t.secrets, err = store.Define[uint64, secretsRow](s, store.AccountSecrets, bolttable.Uint64Key{}, 1); err != nil {
		return nil, err
	}
	if err := t.declareSecondFactors(s); err != nil {
		return nil, err
	}
	if err := t.declareLog(s); err != nil {
		return nil, err
	}
	return t, nil
}

// declareSecondFactors defines the per-user records (store rule 24), each
// keyed by its user's id, and the one SSO mode row (rule 26).
func (t *Tables) declareSecondFactors(s *store.Schema) error {
	var err error
	if t.totp, err = store.Define[uint64, totpRow](s, store.AccountTOTP, bolttable.Uint64Key{}, 1); err != nil {
		return err
	}
	if t.recovery, err = store.Define[uint64, recoveryCodeRow](s, store.AccountRecoveryCodes, bolttable.Uint64Key{}, 1); err != nil {
		return err
	}
	if t.tempPasswords, err = store.Define[uint64, tempPasswordRow](s, store.AccountTempPasswords, bolttable.Uint64Key{}, 1); err != nil {
		return err
	}
	t.ssoMode, err = store.Define[uint64, ssoModeRow](s, store.AccountSSOMode, bolttable.Uint64Key{}, 1)
	return err
}

const logByClassName = "log.by_class"

// declareLog defines the security namespace's tables. by_class projects each
// entry's At, so an age prune reads no row it keeps.
func (t *Tables) declareLog(s *store.Schema) error {
	var err error
	if t.log, err = store.Define[uint64, logRow](s, store.SecurityLog, bolttable.Uint64Key{}, 1); err != nil {
		return err
	}
	if t.logByClass, err = bolttable.DefineIndex(t.log, logByClassName, bolttable.IndexOptions{Version: 1}, func(_ uint64, v *logRow) []bolttable.Entry {
		return []bolttable.Entry{{Key: logClassIndexKey(v.Class), Value: binary.BigEndian.AppendUint64(nil, uint64(v.At))}} //nolint:gosec // the bits as stored
	}); err != nil {
		return err
	}
	t.logClasses, err = store.Define[[]byte, logClassRow](s, store.SecurityLogClasses, bolttable.BytesKey{}, 1)
	return err
}

func (t *Tables) declareUsers(s *store.Schema) error {
	var err error
	if t.users, err = store.Define[uint64, userRow](s, store.AccountUsers, bolttable.Uint64Key{}, 1); err != nil {
		return err
	}
	unique := bolttable.IndexOptions{Unique: true, Version: 1}
	if t.byUsername, err = bolttable.DefineIndex(t.users, ixUsername, unique, func(_ uint64, v *userRow) []bolttable.Entry {
		return []bolttable.Entry{{Key: lengthPrefixed(nil, v.Username)}}
	}); err != nil {
		return err
	}
	if t.byOIDC, err = bolttable.DefineIndex(t.users, ixOIDC, unique, func(_ uint64, v *userRow) []bolttable.Entry {
		id := access.OIDCIdentity{Issuer: v.OIDCIssuer, Subject: v.OIDCSubject}
		if id.IsZero() {
			return nil
		}
		return []bolttable.Entry{{Key: oidcKey(id)}}
	}); err != nil {
		return err
	}
	t.byHandle, err = bolttable.DefineIndex(t.users, ixHandle, unique, func(_ uint64, v *userRow) []bolttable.Entry {
		if len(v.WebAuthnHandle) == 0 {
			return nil
		}
		return []bolttable.Entry{{Key: v.WebAuthnHandle}}
	})
	return err
}

func (t *Tables) declareCredentials(s *store.Schema) error {
	var err error
	unique := bolttable.IndexOptions{Unique: true, Version: 1}
	many := bolttable.IndexOptions{Version: 1}
	if t.sessions, err = store.Define[[]byte, sessionRow](s, store.AccountSessions, bolttable.BytesKey{}, 1); err != nil {
		return err
	}
	if t.sessionHash, err = bolttable.DefineIndex(t.sessions, "sessions.by_hash", unique, func(_ []byte, v *sessionRow) []bolttable.Entry {
		return []bolttable.Entry{{Key: []byte(v.TokenHash)}}
	}); err != nil {
		return err
	}
	if t.sessionUser, err = bolttable.DefineIndex(t.sessions, "sessions.by_user", many, func(_ []byte, v *sessionRow) []bolttable.Entry {
		return []bolttable.Entry{{Key: userKey(v.UserID)}}
	}); err != nil {
		return err
	}
	if t.passkeys, err = store.Define[uint64, passkeyRow](s, store.AccountPasskeys, bolttable.Uint64Key{}, 1); err != nil {
		return err
	}
	if t.byCredential, err = bolttable.DefineIndex(t.passkeys, ixWebAuthnID, unique, func(_ uint64, v *passkeyRow) []bolttable.Entry {
		return []bolttable.Entry{{Key: v.CredentialID}}
	}); err != nil {
		return err
	}
	if t.passkeyUser, err = bolttable.DefineIndex(t.passkeys, "passkeys.by_user", many, func(_ uint64, v *passkeyRow) []bolttable.Entry {
		return []bolttable.Entry{{Key: userKey(v.UserID)}}
	}); err != nil {
		return err
	}
	if t.keys, err = store.Define[uint64, keyRow](s, store.AccountKeys, bolttable.Uint64Key{}, 1); err != nil {
		return err
	}
	if t.keyHash, err = bolttable.DefineIndex(t.keys, "keys.by_hash", unique, func(_ uint64, v *keyRow) []bolttable.Entry {
		if v.PreviousHash == "" {
			return []bolttable.Entry{{Key: []byte(v.KeyHash)}}
		}
		return []bolttable.Entry{{Key: []byte(v.KeyHash)}, {Key: []byte(v.PreviousHash)}}
	}); err != nil {
		return err
	}
	t.keyUser, err = bolttable.DefineIndex(t.keys, "keys.by_user", many, func(_ uint64, v *keyRow) []bolttable.Entry {
		return []bolttable.Entry{{Key: userKey(v.UserID)}}
	})
	return err
}

// lengthPrefixed appends s behind its 4-byte big-endian length, so an empty
// text is still a key and no key is a prefix of another.
func lengthPrefixed(dst []byte, s string) []byte {
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(s))) //nolint:gosec // a record field is far below 4 GiB
	return append(dst, s...)
}

func oidcKey(id access.OIDCIdentity) []byte {
	return lengthPrefixed(lengthPrefixed(nil, id.Issuer), id.Subject)
}

func userKey(id int64) []byte { return binary.BigEndian.AppendUint64(nil, uint64(id)) } //nolint:gosec // the bits as stored

// failureKey encodes an account.FailureRef: the name and the method
// length-prefixed, then one byte for the trust context.
type failureKey struct{}

func (failureKey) Version() uint32 { return 1 }

func (failureKey) AppendKey(dst []byte, k account.FailureRef) []byte {
	dst = lengthPrefixed(lengthPrefixed(dst, k.Name), string(k.Method))
	if k.Trusted {
		return append(dst, 1)
	}
	return append(dst, 0)
}

var errFailureKey = errors.New("accounts: a failure key is not a name, a method and a trust byte")

func (failureKey) ParseKey(b []byte) (account.FailureRef, error) {
	name, rest, ok := cutPrefixed(b)
	if !ok {
		return account.FailureRef{}, errFailureKey
	}
	method, rest, ok := cutPrefixed(rest)
	if !ok || len(rest) != 1 || rest[0] > 1 {
		return account.FailureRef{}, fmt.Errorf("%w (%d bytes)", errFailureKey, len(b))
	}
	return account.FailureRef{Name: name, Method: access.Method(method), Trusted: rest[0] == 1}, nil
}

func cutPrefixed(b []byte) (s string, rest []byte, ok bool) {
	if len(b) < 4 {
		return "", nil, false
	}
	n, rest := int64(binary.BigEndian.Uint32(b)), b[4:]
	if n > int64(len(rest)) {
		return "", nil, false
	}
	return string(rest[:n]), rest[n:], true
}
