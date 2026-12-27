// Package feedkeys owns the store's user.feed_keys table: the keys an arr
// or Prowlarr reads the Torznab feed with, stored as hashes and keyed by id,
// so no diagnostics line carries a hash.
package feedkeys

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/store"
)

// OpWrite is a feed key's create, rename or revoke.
var OpWrite = store.Op{Name: "feedkeys.write", Kind: store.KindAction}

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

type keyRow struct {
	Name      string       `json:"name"`
	Prefix    string       `json:"prefix,omitempty"`
	Suffix    string       `json:"suffix,omitempty"`
	Hash      []byte       `json:"hash,omitempty"`
	CreatedAt store.Millis `json:"created_at"`
	RevokedAt store.Millis `json:"revoked_at,omitempty"`
}

func (r *keyRow) Canonicalize() {
	if len(r.Hash) == 0 {
		r.Hash = nil
	}
}

// usable is whether the key reads the feed.
func (r *keyRow) usable() bool {
	return r.RevokedAt == 0 && len(r.Hash) > 0
}

func (r *keyRow) key(id uint64) Key {
	return Key{
		CreatedAt: r.CreatedAt.Time(), RevokedAt: timeOrZero(r.RevokedAt),
		Name: r.Name, Prefix: r.Prefix, Suffix: r.Suffix, Hash: slices.Clone(r.Hash), ID: id,
	}
}

func timeOrZero(m store.Millis) time.Time {
	if m == 0 {
		return time.Time{}
	}
	return m.Time()
}

// Tables is the feed-key table and its hash index, defined by Declare.
type Tables struct {
	keys   *bolttable.Table[uint64, keyRow]
	byHash *bolttable.Index[uint64, keyRow]
	// gen counts the committed writes that change which keys verify; a
	// Verifier reloads when it differs from the one its set was read at.
	gen atomic.Uint64
}

func (t *Tables) changed(tx *store.Tx) {
	tx.AfterCommit(func() { t.gen.Add(1) })
}

// Declare defines user.feed_keys on s.
func Declare(s *store.Schema) (*Tables, error) {
	t := &Tables{}
	var err error
	if t.keys, err = store.Define[uint64, keyRow](s, store.FeedKeys, bolttable.Uint64Key{}, 1); err != nil {
		return nil, err
	}
	t.byHash, err = bolttable.DefineIndex(t.keys, "feed_keys.by_hash", bolttable.IndexOptions{Unique: true, Version: 1}, hashEntries)
	return t, err
}

func hashEntries(_ uint64, v *keyRow) []bolttable.Entry {
	return []bolttable.Entry{{Key: v.Hash}}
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
func (t *Tables) refuseTakenName(r *bolttable.ReadTx, name string, self uint64) error {
	taken := false
	err := t.keys.Scan(r, bolttable.Range{}, func(id uint64, row *keyRow) (bool, error) {
		taken = id != self && row.usable() && strings.EqualFold(row.Name, name)
		return !taken, nil
	})
	if err == nil && taken {
		err = ErrNameTaken
	}
	return err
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
	_, _, dup, err := t.byHash.Lookup(tx.Read(), k.Hash)
	switch {
	case err != nil:
		return 0, err
	case dup:
		return 0, ErrDuplicateHash
	}
	if taken := t.refuseTakenName(tx.Read(), name, 0); taken != nil {
		return 0, taken
	}
	id, err := t.keys.NextID(tx.Tx)
	if err != nil {
		return 0, err
	}
	row := keyRow{Name: name, Prefix: k.Prefix, Suffix: k.Suffix, Hash: slices.Clone(k.Hash), CreatedAt: store.MillisOf(now)}
	if err := t.keys.Put(tx.Tx, id, &row); err != nil {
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
	row, found, err := t.keys.Get(tx.Read(), id)
	switch {
	case err != nil:
		return err
	case !found:
		return ErrNoKey
	}
	if taken := t.refuseTakenName(tx.Read(), name, id); taken != nil {
		return taken
	}
	row.Name = name
	return t.keys.Put(tx.Tx, id, &row)
}

// Revoke marks key id revoked at now, refusing an absent key with ErrNoKey;
// a revoked key keeps its first revocation time.
func (t *Tables) Revoke(tx *store.Tx, id uint64, now time.Time) error {
	row, found, err := t.keys.Get(tx.Read(), id)
	switch {
	case err != nil:
		return err
	case !found:
		return ErrNoKey
	case row.RevokedAt != 0:
		return nil
	}
	row.RevokedAt = store.MillisOf(now)
	if err := t.keys.Put(tx.Tx, id, &row); err != nil {
		return err
	}
	t.changed(tx)
	tx.Line(slog.LevelInfo, "feed key revoked", "key_id", id, "name", logattr.Text(row.Name))
	return nil
}

// Get reads key id.
func (t *Tables) Get(r *bolttable.ReadTx, id uint64) (k Key, found bool, err error) {
	row, found, err := t.keys.Get(r, id)
	if err != nil || !found {
		return Key{}, false, err
	}
	return row.key(id), true, nil
}

// ByHash reads the key whose hash is hash, revoked or not.
func (t *Tables) ByHash(r *bolttable.ReadTx, hash []byte) (k Key, found bool, err error) {
	if len(hash) == 0 {
		return Key{}, false, nil
	}
	id, _, found, err := t.byHash.Lookup(r, hash)
	if err != nil || !found {
		return Key{}, false, err
	}
	return t.Get(r, id)
}

// List reads every key, oldest first.
func (t *Tables) List(r *bolttable.ReadTx) ([]Key, error) {
	var out []Key
	err := t.keys.Scan(r, bolttable.Range{}, func(id uint64, row *keyRow) (bool, error) {
		out = append(out, row.key(id))
		return true, nil
	})
	return out, err
}

// KeyNames lists every key that reads the feed, oldest first, by name and
// creation time, for the restore record.
func (t *Tables) KeyNames(tx *store.Tx) ([]store.RestoredKey, error) {
	var out []store.RestoredKey
	err := t.keys.Scan(tx.Read(), bolttable.Range{}, func(_ uint64, row *keyRow) (bool, error) {
		if row.usable() {
			out = append(out, store.RestoredKey{Kind: "feed", Name: row.Name, CreatedAt: row.CreatedAt.Time()})
		}
		return true, nil
	})
	return out, err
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
