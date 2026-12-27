package feedkeys

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/cplieger/access"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/telemetry"
)

// The refusals of Verify.
var (
	ErrNoneSet = errors.New("feedkeys: no feed key is set")
	ErrRefused = errors.New("feedkeys: the key is not a feed key")
)

// Verifier answers whether a presented key reads the feed: an unrevoked key
// of the table, or the environment key, which it holds as a hash in memory
// and never writes. A Verifier is safe for concurrent use.
type Verifier struct {
	st  *store.Store
	t   *Tables
	env access.Hash
	set atomic.Pointer[keySet]
	mu  sync.Mutex
}

type keySet struct {
	keys map[access.HashKey]setEntry
	gen  uint64
}

type setEntry struct {
	ak  *access.Key
	key telemetry.Key
}

// APIKeyByHash makes a keySet the reader access.VerifyAPIKey looks keys up
// in, so a key verifies the way a UI key does, by its hash alone.
func (s *keySet) APIKeyByHash(_ context.Context, h access.Hash) (*access.Key, bool, error) {
	e, ok := s.keys[h.Key()]
	return e.ak, ok, nil
}

// Verifier returns the verifier over t's keys in st and envKey, the
// SEADEX_SCOUT_FEED_KEY value ("" for none).
func (t *Tables) Verifier(st *store.Store, envKey string) *Verifier {
	v := &Verifier{st: st, t: t}
	if envKey != "" {
		v.env = access.APIKeyHash(envKey)
	}
	return v
}

// Verify answers the key presented as: a stored key by ID or the environment
// key. It refuses with ErrNoneSet while no key is set at all, ErrRefused for
// any other key, and returns a store read's error as is. A key revoked or
// created is answered for at the first Verify after its write commits.
func (v *Verifier) Verify(ctx context.Context, presented string) (telemetry.Key, error) {
	set, err := v.current(ctx)
	if err != nil {
		return telemetry.Key{}, err
	}
	if len(set.keys) == 0 {
		return telemetry.Key{}, ErrNoneSet
	}
	if presented == "" {
		return telemetry.Key{}, ErrRefused
	}
	k, err := access.VerifyAPIKey(ctx, set, presented)
	switch {
	case errors.Is(err, access.ErrInvalidAPIKey):
		return telemetry.Key{}, ErrRefused
	case err != nil:
		return telemetry.Key{}, err
	}
	return set.keys[k.KeyHash.Key()].key, nil
}

// NoneSet is whether Verify answers ErrNoneSet at r: no environment key and
// no stored key that reads the feed.
func (v *Verifier) NoneSet(r *bolttable.ReadTx) (bool, error) {
	if !v.env.IsZero() {
		return false, nil
	}
	none := true
	err := v.t.keys.Scan(r, bolttable.Range{}, func(_ uint64, row *keyRow) (bool, error) {
		none = !row.usable()
		return none, nil
	})
	return none, err
}

// current returns the set read at the table's latest generation. The
// generation is read before the View, so a write committing during the read
// leaves the set stale and the next call reads again.
func (v *Verifier) current(ctx context.Context) (*keySet, error) {
	if s := v.set.Load(); s != nil && s.gen == v.t.gen.Load() {
		return s, nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	gen := v.t.gen.Load()
	if s := v.set.Load(); s != nil && s.gen == gen {
		return s, nil
	}
	s := &keySet{keys: map[access.HashKey]setEntry{}, gen: gen}
	if !v.env.IsZero() {
		s.add(v.env, telemetry.Key{Env: true})
	}
	err := v.st.View(ctx, func(r *bolttable.ReadTx) error {
		return v.t.keys.Scan(r, bolttable.Range{}, func(id uint64, row *keyRow) (bool, error) {
			if row.usable() {
				s.add(access.NewHash(string(row.Hash)), telemetry.Key{ID: id})
			}
			return true, nil
		})
	})
	if err != nil {
		return nil, err
	}
	v.set.Store(s)
	return s, nil
}

func (s *keySet) add(h access.Hash, key telemetry.Key) {
	s.keys[h.Key()] = setEntry{ak: &access.Key{KeyHash: h}, key: key}
}
