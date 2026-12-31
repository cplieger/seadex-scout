package gates

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/seadex-scout/internal/store"
)

// opDisables is a disable record's write or delete.
var opDisables = store.Op{Name: "gates.disables"}

// disableStore is callgate's DisableStore over gate_disables. Its
// fingerprint is the SHA-256 of the credential: every key a v3 gate binds is
// one its upstream generated, so the digest reveals nothing of it.
type disableStore struct{ st *store.Store }

var _ callgate.DisableStore = (*disableStore)(nil)

func (d *disableStore) Disables(ctx context.Context, gate string) (out []callgate.Record, err error) {
	err = d.st.View(ctx, func(r *store.ReadTx) (err error) {
		out, err = store.All(r, func(scan store.Scan) (rec callgate.Record, err error) {
			var at store.Millis
			err = scan(&rec.Fingerprint, &rec.Reason, &rec.Status, &at)
			rec.At = at.Time()
			return rec, err
		}, "select fingerprint, reason, status, at from gate_disables where gate = ? order by fingerprint", gate)
		return err
	})
	return out, err
}

func (d *disableStore) PutDisable(ctx context.Context, gate string, r callgate.Record) error {
	return d.st.Write(ctx, opDisables, func(tx *store.Tx) error {
		// The gate told its state before this, and when a key went off is read here.
		_, err := tx.ExecFor([]string{store.TopicHealth}, `insert into gate_disables (gate, fingerprint, reason, status, at) values (?, ?, ?, ?, ?)
			on conflict (gate, fingerprint) do update set reason = excluded.reason, status = excluded.status, at = excluded.at`,
			gate, r.Fingerprint, r.Reason, r.Status, store.MillisOf(r.At))
		return err
	})
}

func (d *disableStore) DeleteDisable(ctx context.Context, gate, fingerprint string) error {
	return d.st.Write(ctx, opDisables, func(tx *store.Tx) error {
		_, err := tx.ExecFor([]string{store.TopicHealth}, "delete from gate_disables where gate = ? and fingerprint = ?", gate, fingerprint)
		return err
	})
}

// ForgetDisables deletes in tx the record of every key that gate turned off, for a save
// that moves the gate to another address.
func ForgetDisables(tx *store.Tx, gate string) error {
	_, err := tx.ExecFor([]string{store.TopicHealth}, "delete from gate_disables where gate = ?", gate)
	return err
}

func (*disableStore) Hash(_ context.Context, credential masked.Secret) (string, error) {
	sum := sha256.Sum256([]byte(credential.Reveal()))
	return hex.EncodeToString(sum[:]), nil
}

func (d *disableStore) Verify(ctx context.Context, fingerprint string, credential masked.Secret) (bool, error) {
	fp, err := d.Hash(ctx, credential)
	return subtle.ConstantTimeCompare([]byte(fp), []byte(fingerprint)) == 1, err
}
