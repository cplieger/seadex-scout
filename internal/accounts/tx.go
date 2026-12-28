package accounts

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/jsonx"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
)

// txView is account.Tx over one transaction: a read for the Store's reads,
// a write (w set) inside Update and the single-call writes.
type txView struct {
	t *Tables
	r *bolttable.ReadTx
	w *store.Tx
}

var _ account.Tx = (*txView)(nil)

var (
	errIDsExhausted     = errors.New("accounts: ids exhausted")
	errNoHash           = errors.New("accounts: record has no hash")
	errNoSessionID      = errors.New("accounts: session has no id")
	errNoCredentialID   = errors.New("accounts: passkey has no credential id")
	errSessionIDTaken   = errors.New("accounts: session id already stored")
	errTokenTaken       = errors.New("accounts: token hash already stored")
	errRotationIdentity = errors.New("accounts: rotation changes the session's id or user")
	errNoUser           = errors.New("accounts: record has no user id")
)

// newID draws tb's next id: bbolt's bucket sequence, which commits with the
// row and which no delete lowers, so no id is handed out twice.
func newID[V any](v *txView, tb *bolttable.Table[uint64, V]) (key uint64, id int64, err error) {
	raw, err := tb.NextID(v.w.Tx)
	if err != nil {
		return 0, 0, err
	}
	if raw > jsonx.MaxSafeInteger {
		return 0, 0, errIDsExhausted
	}
	return raw, int64(raw), nil
}

// conflict maps a unique-index conflict to the sentinel account declares for
// it; any other conflict stays a backend error.
func conflict(err error) error {
	ce, ok := errors.AsType[*bolttable.ConflictError](err)
	if !ok {
		return err
	}
	switch ce.Index {
	case ixUsername:
		return account.ErrUsernameTaken
	case ixOIDC:
		return account.ErrOIDCIdentityTaken
	case ixWebAuthnID:
		return account.ErrDuplicateCredential
	}
	return err
}

// rowID is the table key of a record id; false for an id no row can have.
func rowID(id int64) (uint64, bool) { return uint64(id), id > 0 } //nolint:gosec // only a positive id is used

// --- Users ---

func (v *txView) createUser(u *access.User) (int64, error) {
	raw, id, err := newID(v, v.t.users)
	if err != nil {
		return 0, err
	}
	row := userRowOf(u)
	if err := v.t.users.Put(v.w.Tx, raw, &row); err != nil {
		return 0, conflict(err)
	}
	return id, nil
}

func (v *txView) createInitialUser(u *access.User) (int64, error) {
	n, err := v.userCount()
	if err != nil {
		return 0, err
	}
	if n > 0 {
		return 0, account.ErrSetupComplete
	}
	return v.createUser(u)
}

func (v *txView) CreateUser(_ context.Context, user *access.User) error {
	id, err := v.createUser(user)
	if err == nil {
		user.ID = id
	}
	return err
}

func (v *txView) CreateInitialUser(_ context.Context, user *access.User) error {
	id, err := v.createInitialUser(user)
	if err == nil {
		user.ID = id
	}
	return err
}

func (v *txView) userAt(key uint64, ok bool) (*access.User, bool, error) {
	if !ok {
		return nil, false, nil
	}
	row, found, err := v.t.users.Get(v.r, key)
	if err != nil || !found {
		return nil, false, err
	}
	return row.user(key), true, nil
}

func (v *txView) userBy(ix *bolttable.Index[uint64, userRow], key []byte) (*access.User, bool, error) {
	id, _, found, err := ix.Lookup(v.r, key)
	if err != nil {
		return nil, false, err
	}
	return v.userAt(id, found)
}

func (v *txView) UserByID(_ context.Context, id int64) (*access.User, bool, error) {
	return v.userAt(rowID(id))
}

func (v *txView) UserByUsername(_ context.Context, canonical string) (*access.User, bool, error) {
	return v.userBy(v.t.byUsername, lengthPrefixed(nil, canonical))
}

func (v *txView) UserByOIDC(_ context.Context, id access.OIDCIdentity) (*access.User, bool, error) {
	if id.IsZero() {
		return nil, false, nil
	}
	return v.userBy(v.t.byOIDC, oidcKey(id))
}

func (v *txView) UserByWebAuthnHandle(_ context.Context, handle []byte) (*access.User, bool, error) {
	if len(handle) == 0 {
		return nil, false, nil
	}
	return v.userBy(v.t.byHandle, handle)
}

func (v *txView) ListUsers(context.Context) ([]access.User, error) {
	out := []access.User{}
	err := v.t.users.Scan(v.r, bolttable.Range{}, func(id uint64, row *userRow) (bool, error) {
		out = append(out, *row.user(id))
		return true, nil
	})
	return out, err
}

func (v *txView) UpdateUser(_ context.Context, user *access.User) error {
	key, ok := rowID(user.ID)
	if _, found, err := v.userAt(key, ok); err != nil || !found {
		return orAbsent(err, account.ErrNotFound)
	}
	row := userRowOf(user)
	return conflict(v.t.users.Put(v.w.Tx, key, &row))
}

// orAbsent is err, or absent when err is nil.
func orAbsent(err, absent error) error {
	if err != nil {
		return err
	}
	return absent
}

func (v *txView) DeleteUser(_ context.Context, id int64) error {
	key, ok := rowID(id)
	if _, found, err := v.userAt(key, ok); err != nil || !found {
		return orAbsent(err, account.ErrNotFound)
	}
	if _, err := v.t.users.Delete(v.w.Tx, key); err != nil {
		return err
	}
	if _, err := v.deleteUserSessions(id, ""); err != nil {
		return err
	}
	if _, err := v.deleteUserPasskeys(id); err != nil {
		return err
	}
	if _, err := v.deleteUserKeys(id); err != nil {
		return err
	}
	if err := v.deleteSecondFactors(key); err != nil {
		return err
	}
	var gone []uint64
	err := v.t.attributions.Scan(v.r, bolttable.Range{}, func(k uint64, row *attributionRow) (bool, error) {
		if row.UserID == id {
			gone = append(gone, k)
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	return deleteAll(v, v.t.attributions, gone)
}

// setOf is xs as a set, so a scan's per-record membership test costs one map
// lookup whatever the caller-sized list's length.
func setOf[T comparable](xs []T) map[T]struct{} {
	set := make(map[T]struct{}, len(xs))
	for _, x := range xs {
		set[x] = struct{}{}
	}
	return set
}

func deleteAll[K, V any](v *txView, tb *bolttable.Table[K, V], keys []K) error {
	for _, k := range keys {
		if _, err := tb.Delete(v.w.Tx, k); err != nil {
			return err
		}
	}
	return nil
}

func (v *txView) UserCount(context.Context) (int, error) { return v.userCount() }

func (v *txView) UsersWaiting(_ context.Context, limit int) ([]access.User, error) {
	if limit < 1 {
		return nil, errLimit
	}
	out := []access.User{}
	err := v.t.users.Scan(v.r, bolttable.Range{}, func(id uint64, row *userRow) (bool, error) {
		if row.Waiting {
			out = append(out, *row.user(id))
		}
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	// The scan runs in ascending id, so a stable sort keeps equal times in id order (rule 25).
	slices.SortStableFunc(out, func(a, b access.User) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out[:min(limit, len(out))], nil
}

func (v *txView) userCount() (int, error) {
	n := 0
	err := v.t.users.Scan(v.r, bolttable.Range{}, func(uint64, *userRow) (bool, error) {
		n++
		return true, nil
	})
	return n, err
}

// --- Sessions ---

func (v *txView) CreateSession(_ context.Context, sess *access.Session) error {
	switch {
	case sess.TokenHash.IsZero():
		return errNoHash
	case sess.ID == "":
		return errNoSessionID
	}
	if _, found, err := v.t.sessions.Get(v.r, []byte(sess.ID)); err != nil || found {
		return orAbsent(err, errSessionIDTaken)
	}
	row := sessionRowOf(sess)
	return v.t.sessions.Put(v.w.Tx, []byte(sess.ID), &row)
}

// sessionByHash returns the session id and row under h.
func (v *txView) sessionByHash(h access.Hash) (id []byte, row sessionRow, found bool, err error) {
	if h.IsZero() {
		return nil, sessionRow{}, false, nil
	}
	id, _, found, err = v.t.sessionHash.Lookup(v.r, []byte(h.Reveal()))
	if err != nil || !found {
		return nil, sessionRow{}, false, err
	}
	row, found, err = v.t.sessions.Get(v.r, id)
	return id, row, found, err
}

func (v *txView) SessionByHash(_ context.Context, tokenHash access.Hash) (*access.Session, bool, error) {
	id, row, found, err := v.sessionByHash(tokenHash)
	if err != nil || !found {
		return nil, false, err
	}
	return row.session(string(id)), true, nil
}

// userSessions returns userID's sessions in id order.
func (v *txView) userSessions(userID int64) ([]access.Session, error) {
	var ids [][]byte
	err := v.t.sessionUser.Scan(v.r, bolttable.Exact(userKey(userID)), func(_, k, _ []byte) (bool, error) {
		ids = append(ids, k)
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]access.Session, 0, len(ids))
	for _, id := range ids {
		row, found, err := v.t.sessions.Get(v.r, id)
		if err != nil {
			return nil, err
		}
		if found {
			out = append(out, *row.session(string(id)))
		}
	}
	return out, nil
}

func (v *txView) SessionsByUserID(_ context.Context, userID int64) ([]access.Session, error) {
	return v.userSessions(userID)
}

// activityDue reports whether act would move tokenHash's session forward.
func (v *txView) activityDue(tokenHash access.Hash, act access.SessionActivity) (bool, error) {
	_, row, found, err := v.sessionByHash(tokenHash)
	return found && millis(act.At) > row.LastActivity, err
}

func (v *txView) UpdateSessionActivity(_ context.Context, tokenHash access.Hash, act access.SessionActivity) error {
	id, row, found, err := v.sessionByHash(tokenHash)
	if err != nil || !found || millis(act.At) <= row.LastActivity {
		return err
	}
	row.LastActivity, row.LastIP = millis(act.At), act.IP
	return v.t.sessions.Put(v.w.Tx, id, &row)
}

// owned returns ref's session row when ref names a session of ref.UserID.
func (v *txView) owned(ref access.SessionRef) (sessionRow, bool, error) {
	if ref.ID == "" || ref.UserID == 0 {
		return sessionRow{}, false, nil
	}
	row, found, err := v.t.sessions.Get(v.r, []byte(ref.ID))
	if err != nil || !found || row.UserID != ref.UserID {
		return sessionRow{}, false, err
	}
	return row, true, nil
}

func (v *txView) RotateSession(_ context.Context, rot account.Rotation) error { //nolint:gocritic // hugeParam: the SPI's signature
	cur, found, err := v.owned(access.SessionRef{ID: rot.ID, UserID: rot.UserID})
	if err != nil || !found {
		return orAbsent(err, account.ErrNotFound)
	}
	if !rot.ExpectHash.IsZero() && rot.ExpectHash.Reveal() != cur.TokenHash {
		return account.ErrNotFound
	}
	switch {
	case rot.Next.ID != rot.ID || rot.Next.UserID != rot.UserID:
		return errRotationIdentity
	case rot.Next.TokenHash.IsZero():
		return errNoHash
	}
	next := sessionRowOf(&rot.Next)
	if cur.LastActivity > next.LastActivity {
		next.LastActivity, next.LastIP = cur.LastActivity, cur.LastIP
	}
	return v.t.sessions.Put(v.w.Tx, []byte(rot.ID), &next)
}

func (v *txView) UpdateSessionLabel(_ context.Context, ref access.SessionRef, label string) error {
	row, found, err := v.owned(ref)
	if err != nil || !found {
		return orAbsent(err, account.ErrNotFound)
	}
	row.Label = label
	return v.t.sessions.Put(v.w.Tx, []byte(ref.ID), &row)
}

func (v *txView) DeleteSession(_ context.Context, ref access.SessionRef) error {
	_, found, err := v.owned(ref)
	if err != nil || !found {
		return orAbsent(err, account.ErrNotFound)
	}
	_, err = v.t.sessions.Delete(v.w.Tx, []byte(ref.ID))
	return err
}

func (v *txView) DeleteSessionByHash(_ context.Context, tokenHash access.Hash) error {
	id, _, found, err := v.sessionByHash(tokenHash)
	if err != nil || !found {
		return err
	}
	_, err = v.t.sessions.Delete(v.w.Tx, id)
	return err
}

func (v *txView) deleteUserSessions(userID int64, exceptID string) ([]string, error) {
	sessions, err := v.userSessions(userID)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for i := range sessions {
		if id := sessions[i].ID; id != exceptID {
			if _, err := v.t.sessions.Delete(v.w.Tx, []byte(id)); err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (v *txView) DeleteUserSessions(_ context.Context, userID int64, exceptID string) ([]string, error) {
	return v.deleteUserSessions(userID, exceptID)
}

// --- Passkeys ---

func (v *txView) createPasskey(cred *access.PasskeyCredential) (int64, error) {
	if len(cred.CredentialID) == 0 {
		return 0, errNoCredentialID
	}
	raw, id, err := newID(v, v.t.passkeys)
	if err != nil {
		return 0, err
	}
	row := passkeyRowOf(cred)
	if err := v.t.passkeys.Put(v.w.Tx, raw, &row); err != nil {
		return 0, conflict(err)
	}
	return id, nil
}

func (v *txView) CreatePasskey(_ context.Context, cred *access.PasskeyCredential) error {
	id, err := v.createPasskey(cred)
	if err == nil {
		cred.ID = id
	}
	return err
}

// byUser lists the keys ix holds under userID, in key order.
func byUser[V any](v *txView, ix *bolttable.Index[uint64, V], userID int64) ([]uint64, error) {
	var keys []uint64
	err := ix.Scan(v.r, bolttable.Exact(userKey(userID)), func(_ []byte, k uint64, _ []byte) (bool, error) {
		keys = append(keys, k)
		return true, nil
	})
	return keys, err
}

func (v *txView) PasskeysByUserID(_ context.Context, userID int64) ([]access.PasskeyCredential, error) {
	keys, err := byUser(v, v.t.passkeyUser, userID)
	if err != nil {
		return nil, err
	}
	out := make([]access.PasskeyCredential, 0, len(keys))
	for _, k := range keys {
		row, found, err := v.t.passkeys.Get(v.r, k)
		if err != nil {
			return nil, err
		}
		if found {
			out = append(out, row.passkey(k))
		}
	}
	return out, nil
}

func (v *txView) UpdatePasskeyAfterLogin(_ context.Context, userID int64, credID []byte, upd access.PasskeyLoginUpdate) error {
	if len(credID) == 0 || userID == 0 {
		return account.ErrNotFound
	}
	k, _, found, err := v.t.byCredential.Lookup(v.r, credID)
	if err != nil || !found {
		return orAbsent(err, account.ErrNotFound)
	}
	row, found, err := v.t.passkeys.Get(v.r, k)
	if err != nil || !found || row.UserID != userID {
		return orAbsent(err, account.ErrNotFound)
	}
	row.LastUsedAt, row.SignCount, row.RawFlags, row.CloneWarning = millis(upd.At), upd.SignCount, upd.RawFlags, upd.CloneWarning
	row.UserPresent, row.UserVerified, row.BackupEligible, row.BackupState = access.DecodePasskeyFlags(upd.RawFlags)
	return v.t.passkeys.Put(v.w.Tx, k, &row)
}

func (v *txView) ownedPasskey(ref access.PasskeyRef) (key uint64, row passkeyRow, found bool, err error) {
	k, ok := rowID(ref.ID)
	if !ok || ref.UserID == 0 {
		return 0, passkeyRow{}, false, nil
	}
	row, found, err = v.t.passkeys.Get(v.r, k)
	if err != nil || !found || row.UserID != ref.UserID {
		return 0, passkeyRow{}, false, err
	}
	return k, row, true, nil
}

func (v *txView) RenamePasskey(_ context.Context, ref access.PasskeyRef, name string) error {
	k, row, found, err := v.ownedPasskey(ref)
	if err != nil || !found {
		return orAbsent(err, account.ErrNotFound)
	}
	row.Name = name
	return v.t.passkeys.Put(v.w.Tx, k, &row)
}

func (v *txView) DeletePasskey(_ context.Context, ref access.PasskeyRef) error {
	k, _, found, err := v.ownedPasskey(ref)
	if err != nil || !found {
		return orAbsent(err, account.ErrNotFound)
	}
	_, err = v.t.passkeys.Delete(v.w.Tx, k)
	return err
}

func (v *txView) deleteUserPasskeys(userID int64) ([]int64, error) {
	keys, err := byUser(v, v.t.passkeyUser, userID)
	if err != nil {
		return nil, err
	}
	return idsOf(keys), deleteAll(v, v.t.passkeys, keys)
}

func idsOf(keys []uint64) []int64 {
	out := make([]int64, len(keys))
	for i, k := range keys {
		out[i] = int64(k) //nolint:gosec // ids stay below 2^53 (newID)
	}
	return out
}

func (v *txView) DeleteUserPasskeys(_ context.Context, userID int64) ([]int64, error) {
	return v.deleteUserPasskeys(userID)
}

// --- API keys ---

func (v *txView) createKey(key *access.Key) (id int64, lineage []int64, err error) {
	if key.KeyHash.IsZero() {
		return 0, nil, errNoHash
	}
	raw, id, err := newID(v, v.t.keys)
	if err != nil {
		return 0, nil, err
	}
	stored := *key
	stored.LineageIDs = append(slices.Clone(key.LineageIDs), id)
	row := keyRowOf(&stored)
	if err := v.t.keys.Put(v.w.Tx, raw, &row); err != nil {
		return 0, nil, conflict(err)
	}
	return id, stored.LineageIDs, nil
}

func (v *txView) CreateAPIKey(_ context.Context, key *access.Key) error {
	id, lineage, err := v.createKey(key)
	if err == nil {
		key.ID, key.LineageIDs = id, lineage
	}
	return err
}

func (v *txView) APIKeyByHash(_ context.Context, hash access.Hash) (*access.Key, bool, error) {
	if hash.IsZero() {
		return nil, false, nil
	}
	k, _, found, err := v.t.keyHash.Lookup(v.r, []byte(hash.Reveal()))
	if err != nil || !found {
		return nil, false, err
	}
	row, found, err := v.t.keys.Get(v.r, k)
	if err != nil || !found {
		return nil, false, err
	}
	key := row.key(k)
	return &key, true, nil
}

func (v *txView) keysAt(keys []uint64) ([]access.Key, error) {
	out := make([]access.Key, 0, len(keys))
	for _, k := range keys {
		row, found, err := v.t.keys.Get(v.r, k)
		if err != nil {
			return nil, err
		}
		if found {
			out = append(out, row.key(k))
		}
	}
	return out, nil
}

func (v *txView) ListAPIKeysByUserID(_ context.Context, userID int64) ([]access.Key, error) {
	keys, err := byUser(v, v.t.keyUser, userID)
	if err != nil {
		return nil, err
	}
	return v.keysAt(keys)
}

func (v *txView) ListAPIKeys(context.Context) ([]access.Key, error) {
	out := []access.Key{}
	err := v.t.keys.Scan(v.r, bolttable.Range{}, func(k uint64, row *keyRow) (bool, error) {
		out = append(out, row.key(k))
		return true, nil
	})
	return out, err
}

func (v *txView) DeleteAPIKey(_ context.Context, ref access.KeyRef) error {
	k, ok := rowID(ref.ID)
	if !ok || ref.UserID == 0 {
		return account.ErrNotFound
	}
	row, found, err := v.t.keys.Get(v.r, k)
	if err != nil || !found || row.UserID != ref.UserID {
		return orAbsent(err, account.ErrNotFound)
	}
	_, err = v.t.keys.Delete(v.w.Tx, k)
	return err
}

func (v *txView) deleteUserKeys(userID int64) ([]int64, error) {
	keys, err := byUser(v, v.t.keyUser, userID)
	if err != nil {
		return nil, err
	}
	return idsOf(keys), deleteAll(v, v.t.keys, keys)
}

func (v *txView) DeleteUserAPIKeys(_ context.Context, userID int64) ([]int64, error) {
	return v.deleteUserKeys(userID)
}

// touchDue reports whether at would move keyID's LastUsedAt forward under
// its current secret hash; a touch for a superseded secret is never due.
func (v *txView) touchDue(keyID int64, hash access.Hash, at time.Time) (k uint64, row keyRow, due bool, err error) {
	k, ok := rowID(keyID)
	if !ok || hash.IsZero() {
		return 0, keyRow{}, false, nil
	}
	row, found, err := v.t.keys.Get(v.r, k)
	if err != nil || !found {
		return 0, keyRow{}, false, err
	}
	due = millis(at) > row.LastUsedAt && hashOf(row.KeyHash).Equal(hash)
	return k, row, due, nil
}

func (v *txView) TouchAPIKey(_ context.Context, keyID int64, hash access.Hash, at time.Time) error {
	k, row, due, err := v.touchDue(keyID, hash, at)
	if err != nil || !due {
		return err
	}
	row.LastUsedAt = millis(at)
	return v.t.keys.Put(v.w.Tx, k, &row)
}

// ownedKey reads the key ref names; found is false for a zero or partial
// ref, or a key of another user.
func (v *txView) ownedKey(ref access.KeyRef) (k uint64, row keyRow, found bool, err error) {
	k, ok := rowID(ref.ID)
	if !ok || ref.UserID == 0 {
		return 0, keyRow{}, false, nil
	}
	row, found, err = v.t.keys.Get(v.r, k)
	if err != nil || !found || row.UserID != ref.UserID {
		return 0, keyRow{}, false, err
	}
	return k, row, true, nil
}

func (v *txView) UpdateAPIKeySecret(_ context.Context, ref access.KeyRef, s access.KeySecret) error {
	if s.KeyHash.IsZero() {
		return errNoHash
	}
	k, row, found, err := v.ownedKey(ref)
	if err != nil || !found {
		return orAbsent(err, account.ErrNotFound)
	}
	row.KeyHash, row.KeyPrefix, row.KeySuffix = s.KeyHash.Reveal(), s.KeyPrefix, s.KeySuffix
	row.PreviousHash, row.PreviousUntil = s.PreviousHash.Reveal(), optMillis(s.PreviousUntil)
	row.LastUsedAt = millis(time.Time{})
	return conflict(v.t.keys.Put(v.w.Tx, k, &row))
}

func (v *txView) UpdateAPIKeyLabel(_ context.Context, ref access.KeyRef, label string) error {
	k, row, found, err := v.ownedKey(ref)
	if err != nil || !found {
		return orAbsent(err, account.ErrNotFound)
	}
	row.Label = label
	return v.t.keys.Put(v.w.Tx, k, &row)
}

// clearRetiredKeys zeroes the previous secret of at most limit keys whose
// previous secret no longer verifies: its overlap ended at or before now,
// or the current secret has been used.
func (v *txView) clearRetiredKeys(now time.Time, limit int) (int, error) {
	unused := millis(time.Time{})
	var due []uint64
	err := v.t.keys.Scan(v.r, bolttable.Range{}, func(k uint64, row *keyRow) (bool, error) {
		if row.PreviousHash != "" && (!optTime(row.PreviousUntil).After(now) || row.LastUsedAt != unused) {
			due = append(due, k)
		}
		return len(due) < limit, nil
	})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, k := range due {
		row, found, err := v.t.keys.Get(v.r, k)
		if err != nil || !found {
			return n, err
		}
		row.PreviousHash, row.PreviousUntil = "", 0
		if err := v.t.keys.Put(v.w.Tx, k, &row); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// --- One-time tokens ---

func (v *txView) CreateOneTimeToken(_ context.Context, tok access.OneTimeToken) error { //nolint:gocritic // hugeParam: the SPI's signature
	if tok.Hash.IsZero() {
		return errNoHash
	}
	key := []byte(tok.Hash.Reveal())
	if _, found, err := v.t.tokens.Get(v.r, key); err != nil || found {
		return orAbsent(err, errTokenTaken)
	}
	row := tokenRowOf(&tok)
	return v.t.tokens.Put(v.w.Tx, key, &row)
}

func (v *txView) OneTimeTokenByHash(_ context.Context, hash access.Hash) (access.OneTimeToken, bool, error) {
	if hash.IsZero() {
		return access.OneTimeToken{}, false, nil
	}
	key := []byte(hash.Reveal())
	row, found, err := v.t.tokens.Get(v.r, key)
	if err != nil || !found {
		return access.OneTimeToken{}, false, err
	}
	return row.token(key), true, nil
}

func (v *txView) ConsumeOneTimeToken(ctx context.Context, hash access.Hash, now time.Time) (access.OneTimeToken, bool, error) {
	tok, found, err := v.OneTimeTokenByHash(ctx, hash)
	if err != nil || !found {
		return access.OneTimeToken{}, false, err
	}
	if _, err := v.t.tokens.Delete(v.w.Tx, []byte(hash.Reveal())); err != nil {
		return access.OneTimeToken{}, false, err
	}
	if !tok.ExpiresAt.After(now) {
		return access.OneTimeToken{}, false, nil
	}
	return tok, true, nil
}

// deleteTokens deletes every token match holds for and returns how many.
func (v *txView) deleteTokens(match func(*tokenRow) bool) (int, error) {
	var gone [][]byte
	err := v.t.tokens.Scan(v.r, bolttable.Range{}, func(k []byte, row *tokenRow) (bool, error) {
		if match(row) {
			gone = append(gone, k)
		}
		return true, nil
	})
	if err != nil {
		return 0, err
	}
	return len(gone), deleteAll(v, v.t.tokens, gone)
}

func (v *txView) DeleteOneTimeTokens(_ context.Context, purpose access.TokenPurpose) (int, error) {
	return v.deleteTokens(func(r *tokenRow) bool { return r.Purpose == string(purpose) })
}

func (v *txView) LiveOneTimeTokens(_ context.Context, purposes []access.TokenPurpose, now time.Time) ([]access.OneTimeToken, error) {
	out := []access.OneTimeToken{}
	err := v.t.tokens.Scan(v.r, bolttable.Range{}, func(k []byte, row *tokenRow) (bool, error) {
		if tok := row.token(k); slices.Contains(purposes, tok.Purpose) && tok.ExpiresAt.After(now) {
			out = append(out, tok)
		}
		return true, nil
	})
	return out, err
}

func (v *txView) DeleteOneTimeTokensIssuedBy(_ context.Context, keyIDs []int64) (int, error) {
	issuers := setOf(keyIDs)
	return v.deleteTokens(func(r *tokenRow) bool {
		_, issued := issuers[r.IssuedByKey]
		return r.IssuedByKey != 0 && issued
	})
}

// --- Key attributions ---

func (v *txView) createAttribution(a *access.KeyAttribution) (int64, error) {
	raw, id, err := newID(v, v.t.attributions)
	if err != nil {
		return 0, err
	}
	row := attributionRowOf(a)
	return id, v.t.attributions.Put(v.w.Tx, raw, &row)
}

func (v *txView) CreateKeyAttribution(_ context.Context, a *access.KeyAttribution) error {
	id, err := v.createAttribution(a)
	if err == nil {
		a.ID = id
	}
	return err
}

func (v *txView) ListKeyAttributions(context.Context) ([]access.KeyAttribution, error) {
	out := []access.KeyAttribution{}
	err := v.t.attributions.Scan(v.r, bolttable.Range{}, func(k uint64, row *attributionRow) (bool, error) {
		out = append(out, row.attribution(k))
		return true, nil
	})
	return out, err
}

// --- Failure records ---

func (v *txView) AuthFailure(_ context.Context, ref account.FailureRef) (account.FailureCount, bool, error) {
	row, found, err := v.t.failures.Get(v.r, ref)
	if err != nil || !found {
		return account.FailureCount{}, false, err
	}
	return row.failure(ref), true, nil
}

func (v *txView) PutAuthFailure(_ context.Context, f account.FailureCount) error { //nolint:gocritic // hugeParam: the SPI's signature
	row := failureRowOf(&f)
	return v.t.failures.Put(v.w.Tx, f.FailureRef, &row)
}

func (v *txView) UnreportedLocks(context.Context) ([]account.FailureCount, error) {
	out := []account.FailureCount{}
	err := v.t.failures.Scan(v.r, bolttable.Range{}, func(ref account.FailureRef, row *failureRow) (bool, error) {
		if row.Unreported {
			out = append(out, row.failure(ref))
		}
		return true, nil
	})
	return out, err
}

func (v *txView) DeleteAuthFailures(_ context.Context, name string, methods []access.Method) error {
	for _, m := range methods {
		for _, trusted := range []bool{false, true} {
			if _, err := v.t.failures.Delete(v.w.Tx, account.FailureRef{Name: name, Method: m, Trusted: trusted}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (v *txView) DeleteAuthFailure(_ context.Context, ref account.FailureRef) error {
	_, err := v.t.failures.Delete(v.w.Tx, ref)
	return err
}

func (v *txView) PruneAuthFailures(_ context.Context, keep []string) (int64, error) {
	gone, err := v.failuresOutside(keep)
	if err != nil {
		return 0, err
	}
	return int64(len(gone)), deleteAll(v, v.t.failures, gone)
}

// failuresOutside returns every failure record whose Name is not in keep.
func (v *txView) failuresOutside(keep []string) ([]account.FailureRef, error) {
	kept := setOf(keep)
	var gone []account.FailureRef
	err := v.t.failures.Scan(v.r, bolttable.Range{}, func(ref account.FailureRef, _ *failureRow) (bool, error) {
		if _, ok := kept[ref.Name]; !ok {
			gone = append(gone, ref)
		}
		return true, nil
	})
	return gone, err
}

// --- Second factors, temporary passwords and the SSO mode ---

// deleteSecondFactors removes the user's three per-user records (store
// rule 24), in DeleteUser's transaction.
func (v *txView) deleteSecondFactors(key uint64) error {
	if _, err := v.t.totp.Delete(v.w.Tx, key); err != nil {
		return err
	}
	if _, err := v.t.recovery.Delete(v.w.Tx, key); err != nil {
		return err
	}
	_, err := v.t.tempPasswords.Delete(v.w.Tx, key)
	return err
}

func (v *txView) TOTPByUserID(_ context.Context, userID int64) (access.TOTP, bool, error) {
	key, ok := rowID(userID)
	if !ok {
		return access.TOTP{}, false, nil
	}
	row, found, err := v.t.totp.Get(v.r, key)
	if err != nil || !found {
		return access.TOTP{}, false, err
	}
	return row.totp(key), true, nil
}

func (v *txView) SetTOTP(_ context.Context, rec access.TOTP) error {
	key, ok := rowID(rec.UserID)
	if !ok {
		return errNoUser
	}
	row := totpRowOf(&rec)
	return v.t.totp.Put(v.w.Tx, key, &row)
}

func (v *txView) DeleteTOTP(_ context.Context, userID int64) error {
	key, ok := rowID(userID)
	if !ok {
		return nil
	}
	_, err := v.t.totp.Delete(v.w.Tx, key)
	return err
}

func (v *txView) ListTOTP(_ context.Context, afterUserID int64, limit int) ([]access.TOTP, error) {
	if limit < 1 {
		return nil, errLimit
	}
	out := []access.TOTP{}
	err := v.t.totp.Scan(v.r, bolttable.Range{}, func(k uint64, row *totpRow) (bool, error) {
		if int64(k) > afterUserID { //nolint:gosec // ids stay below 2^53 (newID)
			out = append(out, row.totp(k))
		}
		return len(out) < limit, nil
	})
	return out, err
}

func (v *txView) RecoveryCodeByUserID(_ context.Context, userID int64) (access.RecoveryCode, bool, error) {
	key, ok := rowID(userID)
	if !ok {
		return access.RecoveryCode{}, false, nil
	}
	row, found, err := v.t.recovery.Get(v.r, key)
	if err != nil || !found {
		return access.RecoveryCode{}, false, err
	}
	return row.code(key), true, nil
}

func (v *txView) SetRecoveryCode(_ context.Context, rec access.RecoveryCode) error {
	key, ok := rowID(rec.UserID)
	if !ok {
		return errNoUser
	}
	row := recoveryCodeRowOf(&rec)
	return v.t.recovery.Put(v.w.Tx, key, &row)
}

func (v *txView) DeleteRecoveryCode(_ context.Context, userID int64) error {
	key, ok := rowID(userID)
	if !ok {
		return nil
	}
	_, err := v.t.recovery.Delete(v.w.Tx, key)
	return err
}

func (v *txView) TemporaryPasswordByUserID(_ context.Context, userID int64) (access.TemporaryPassword, bool, error) {
	key, ok := rowID(userID)
	if !ok {
		return access.TemporaryPassword{}, false, nil
	}
	row, found, err := v.t.tempPasswords.Get(v.r, key)
	if err != nil || !found {
		return access.TemporaryPassword{}, false, err
	}
	return row.password(key), true, nil
}

func (v *txView) SetTemporaryPassword(_ context.Context, rec access.TemporaryPassword) error {
	key, ok := rowID(rec.UserID)
	if !ok {
		return errNoUser
	}
	row := tempPasswordRowOf(&rec)
	return v.t.tempPasswords.Put(v.w.Tx, key, &row)
}

func (v *txView) DeleteTemporaryPassword(_ context.Context, userID int64) error {
	key, ok := rowID(userID)
	if !ok {
		return nil
	}
	_, err := v.t.tempPasswords.Delete(v.w.Tx, key)
	return err
}

// ssoModeKey is the one row of accounts.sso_mode.
const ssoModeKey = 1

func (v *txView) SSOMode(context.Context) (account.SSOMode, bool, error) {
	row, found, err := v.t.ssoMode.Get(v.r, ssoModeKey)
	if err != nil || !found {
		return account.SSOAlongside, false, err
	}
	return account.SSOMode(row.Mode), true, nil
}

func (v *txView) SetSSOMode(_ context.Context, mode account.SSOMode) error {
	return v.t.ssoMode.Put(v.w.Tx, ssoModeKey, &ssoModeRow{Mode: int(mode)})
}

// --- Sweeper ---

// cleanupSessions deletes, in session id order, at most limit of the
// sessions access.ValidateSession refuses at now.
func (v *txView) cleanupSessions(now time.Time, timeouts access.SessionTimeouts, limit int) ([]access.SessionRef, error) {
	refs := []access.SessionRef{}
	err := v.t.sessions.Scan(v.r, bolttable.Range{}, func(id []byte, row *sessionRow) (bool, error) {
		if access.ValidateSession(row.session(string(id)), timeouts, now) != nil {
			refs = append(refs, access.SessionRef{ID: string(id), UserID: row.UserID})
		}
		return len(refs) < limit, nil
	})
	if err != nil {
		return nil, err
	}
	for _, ref := range refs {
		if _, err := v.t.sessions.Delete(v.w.Tx, []byte(ref.ID)); err != nil {
			return nil, err
		}
	}
	return refs, nil
}

func (v *txView) cleanupTokens(now time.Time) (int64, error) {
	n, err := v.deleteTokens(func(r *tokenRow) bool { return !r.ExpiresAt.Time().After(now) })
	return int64(n), err
}
