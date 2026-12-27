package gates

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/seadex-scout/internal/store"
)

// opDisables is a disable record's write or delete.
var opDisables = store.Op{Name: "gates.disables", Kind: store.KindObserve}

// Tables is the upstream.disables table, defined by Declare.
type Tables struct {
	disables *bolttable.Table[disableKey, disableRow]
}

// Declare defines upstream.disables on s.
func Declare(s *store.Schema) (*Tables, error) {
	t, err := store.Define[disableKey, disableRow](s, store.UpstreamDisables, disableKeyCodec{}, 1)
	if err != nil {
		return nil, err
	}
	return &Tables{disables: t}, nil
}

// store is the one DisableStore every gate shares over st.
func (t *Tables) store(st *store.Store) *disableStore { return &disableStore{st: st, t: t} }

type disableKey struct {
	gate, fingerprint string
}

// disableRow is callgate's Record less its fingerprint, which the key holds.
type disableRow struct {
	Reason string       `json:"reason,omitempty"`
	At     store.Millis `json:"at"`
}

func (*disableRow) Canonicalize() {}

type disableKeyCodec struct{}

func (disableKeyCodec) Version() uint32 { return 1 }

func (disableKeyCodec) AppendKey(dst []byte, k disableKey) []byte {
	return append(gatePrefix(dst, k.gate), k.fingerprint...)
}

func (disableKeyCodec) ParseKey(b []byte) (disableKey, error) {
	if len(b) == 0 || len(b) < 1+int(b[0]) {
		return disableKey{}, fmt.Errorf("disable key is %d bytes, not a length-prefixed gate and a fingerprint", len(b))
	}
	n := 1 + int(b[0])
	return disableKey{gate: string(b[1:n]), fingerprint: string(b[n:])}, nil
}

// gatePrefix appends gate's length-prefixed name: every gate name is one of
// the short constants in gates.go, so its length fits the byte.
func gatePrefix(dst []byte, gate string) []byte {
	return append(append(dst, byte(len(gate))), gate...) //nolint:gosec // see gatePrefix
}

// disableStore is callgate's DisableStore over upstream.disables. Its
// fingerprint is the SHA-256 of the credential: every key a v3 gate binds is
// one its upstream generated, so the digest reveals nothing of it.
type disableStore struct {
	st *store.Store
	t  *Tables
}

var _ callgate.DisableStore = (*disableStore)(nil)

func (d *disableStore) Disables(ctx context.Context, gate string) ([]callgate.Record, error) {
	var out []callgate.Record
	err := d.st.View(ctx, func(r *bolttable.ReadTx) error {
		return d.t.disables.Scan(r, bolttable.Range{Prefix: gatePrefix(nil, gate)}, func(k disableKey, v *disableRow) (bool, error) {
			out = append(out, callgate.Record{At: v.At.Time(), Fingerprint: k.fingerprint, Reason: v.Reason})
			return true, nil
		})
	})
	return out, err
}

func (d *disableStore) PutDisable(ctx context.Context, gate string, r callgate.Record) error {
	return d.st.Write(ctx, opDisables, func(tx *store.Tx) error {
		return d.t.disables.Put(tx.Tx, disableKey{gate: gate, fingerprint: r.Fingerprint},
			&disableRow{At: store.MillisOf(r.At), Reason: r.Reason})
	})
}

func (d *disableStore) DeleteDisable(ctx context.Context, gate, fingerprint string) error {
	return d.st.Write(ctx, opDisables, func(tx *store.Tx) error {
		_, err := d.t.disables.Delete(tx.Tx, disableKey{gate: gate, fingerprint: fingerprint})
		return err
	})
}

func (*disableStore) Hash(_ context.Context, credential masked.Secret) (string, error) {
	sum := sha256.Sum256([]byte(credential.Reveal()))
	return hex.EncodeToString(sum[:]), nil
}

func (d *disableStore) Verify(ctx context.Context, fingerprint string, credential masked.Secret) (bool, error) {
	fp, err := d.Hash(ctx, credential)
	return subtle.ConstantTimeCompare([]byte(fp), []byte(fingerprint)) == 1, err
}
