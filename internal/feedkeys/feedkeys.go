// Package feedkeys owns the store's user.feed_keys table: the keys an arr
// or Prowlarr reads the Torznab feed with, stored as hashes and keyed by id,
// so no diagnostics line carries a hash.
package feedkeys

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/store"
)

// OpWrite is a feed key's create, rename or revoke.
var OpWrite = store.Op{Name: "feedkeys.write"}

// The refusals of the writes.
var (
	ErrNoKey         = errors.New("feedkeys: no such key")
	ErrDuplicateHash = errors.New("feedkeys: a key with this hash exists")
	ErrInvalid       = errors.New("feedkeys: invalid key")
	ErrNameTaken     = errors.New("feedkeys: another usable key has this name")
)

// MaxNameLen bounds a key's name in bytes.
const MaxNameLen = 64

// New is a key to create: its hash, the name the owner gave it and the
// display prefix and suffix of the plaintext shown once.
type New struct {
	Name   string
	Prefix string
	Suffix string
	Hash   []byte
}

// Key is one stored feed key.
type Key struct {
	CreatedAt time.Time
	// RevokedAt is zero while the key is usable.
	RevokedAt time.Time
	Name      string
	Prefix    string
	Suffix    string
	Hash      []byte
	ID        uint64
}

// Tables is the feed_keys table's one writer. The zero value is ready.
type Tables struct {
	// gen counts the committed writes that change which keys verify; a
	// Verifier reloads when it differs from the one its set was read at.
	gen atomic.Uint64
}

func (t *Tables) changed(tx *store.Tx) {
	tx.Changed(store.TopicFeedKeys)
	tx.AfterCommit(func() { t.gen.Add(1) })
}

const selectKeys = "select id, name, prefix, suffix, hash, created_at, revoked_at from feed_keys "

func scanKey(scan store.Scan) (Key, error) {
	var k Key
	var hash string
	var created, revoked store.Millis
	err := scan(&k.ID, &k.Name, &k.Prefix, &k.Suffix, &hash, &created, &revoked)
	k.Hash, k.CreatedAt, k.RevokedAt = []byte(hash), created.Time(), revoked.TimeOrZero()
	return k, err
}

func validName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > MaxNameLen {
		return "", fmt.Errorf("%w: a key's name is 1 to %d bytes", ErrInvalid, MaxNameLen)
	}
	return name, nil
}

// refuseTakenName refuses name with ErrNameTaken when a usable key other
// than self holds it, compared case-folded, so two keys an owner tells
// apart only by case cannot both read the feed.
func (t *Tables) refuseTakenName(r *store.ReadTx, name string, self uint64) error {
	keys, err := t.List(r)
	if err != nil {
		return err
	}
	for i := range keys {
		if k := &keys[i]; k.ID != self && k.RevokedAt.IsZero() && strings.EqualFold(k.Name, name) {
			return ErrNameTaken
		}
	}
	return nil
}

// Create writes k as a new key at now and answers its id, refusing a blank
// or over-long name or an empty hash with ErrInvalid, a usable key's name
// with ErrNameTaken and a hash already stored with ErrDuplicateHash.
func (t *Tables) Create(tx *store.Tx, k *New, now time.Time) (uint64, error) {
	name, err := validName(k.Name)
	if err != nil {
		return 0, err
	}
	if len(k.Hash) == 0 {
		return 0, fmt.Errorf("%w: a key needs its hash", ErrInvalid)
	}
	switch dup, err := store.Value[bool](tx.Read(), "select true from feed_keys where hash = ?", string(k.Hash)); {
	case err != nil:
		return 0, err
	case dup:
		return 0, ErrDuplicateHash
	}
	if err := t.refuseTakenName(tx.Read(), name, 0); err != nil {
		return 0, err
	}
	id, err := tx.Insert("insert into feed_keys (name, prefix, suffix, hash, created_at) values (?, ?, ?, ?, ?)",
		name, k.Prefix, k.Suffix, string(k.Hash), store.MillisOf(now))
	if err != nil {
		return 0, err
	}
	t.changed(tx)
	tx.Line(slog.LevelInfo, "feed key created", "key_id", id, "name", logattr.Text(name))
	return id, nil
}

// Rename sets key id's name, refusing an absent key with ErrNoKey, a blank
// or over-long name with ErrInvalid and another usable key's name with
// ErrNameTaken.
func (t *Tables) Rename(tx *store.Tx, id uint64, name string) error {
	name, err := validName(name)
	if err != nil {
		return err
	}
	k, found, err := t.Get(tx.Read(), id)
	switch {
	case err != nil:
		return err
	case !found:
		return ErrNoKey
	case k.Name == name:
		return nil
	}
	if k.RevokedAt.IsZero() {
		if err := t.refuseTakenName(tx.Read(), name, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecFor([]string{store.TopicFeedKeys}, "update feed_keys set name = ? where id = ?", name, id); err != nil {
		return err
	}
	return nil
}

// Revoke marks key id revoked at now, refusing an absent key with ErrNoKey;
// a revoked key keeps its first revocation time.
func (t *Tables) Revoke(tx *store.Tx, id uint64, now time.Time) error {
	k, found, err := t.Get(tx.Read(), id)
	switch {
	case err != nil:
		return err
	case !found:
		return ErrNoKey
	case !k.RevokedAt.IsZero():
		return nil
	}
	if _, err := tx.Exec("update feed_keys set revoked_at = ? where id = ?", store.MillisOf(now), id); err != nil {
		return err
	}
	t.changed(tx)
	tx.Line(slog.LevelInfo, "feed key revoked", "key_id", id, "name", logattr.Text(k.Name))
	return nil
}

// Get reads key id.
func (*Tables) Get(r *store.ReadTx, id uint64) (k Key, found bool, err error) {
	return store.One(r, scanKey, selectKeys+"where id = ?", id)
}

// List reads every key, oldest first.
func (*Tables) List(r *store.ReadTx) ([]Key, error) {
	return store.All(r, scanKey, selectKeys+"order by id")
}

// Owner maps the writes' refusals to the error codes their routes answer.
var Owner = &httpwire.Owner{
	Name: "feedkeys",
	Sentinels: map[string]error{
		"ErrNoKey": ErrNoKey, "ErrDuplicateHash": ErrDuplicateHash, "ErrInvalid": ErrInvalid,
		"ErrNameTaken": ErrNameTaken, "ErrNoneSet": ErrNoneSet, "ErrRefused": ErrRefused,
	},
	Outside: map[string]string{
		"ErrDuplicateHash": "a minted key colliding with a stored one is a bug, answered internal_error",
		"ErrNoneSet":       "a Torznab feed refusal, which the feed answers in its own error document",
		"ErrRefused":       "a Torznab feed refusal, which the feed answers in its own error document",
	},
	Codes: []httpwire.OwnerCode{
		{Err: ErrNoKey, Code: "not_found"},
		{Err: ErrInvalid, Code: "feed_key_invalid"},
		{Err: ErrNameTaken, Code: "feed_key_name_taken"},
	},
}
