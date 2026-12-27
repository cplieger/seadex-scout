package alerting

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// resolvedHold is how long a resolved finding exports 0: the shipped rules
// read last_over_time over 12 hours, so a series only removed would hold its
// last 1 that long, while a 0 resolves the alert at the next evaluation.
const resolvedHold = 12 * time.Hour

// Key is one ledger.alerts key: the copy's AniList id and arr, and SHA-256
// over the finding's identity (Release.Key).
type Key struct {
	Arr       string
	AniListID int
	Finding   [sha256Size]byte
}

const sha256Size = 32

// keyCodec lays a key out as the AniList id big-endian, the arr
// length-prefixed, then the finding digest, so one copy's keys are adjacent.
type keyCodec struct{}

func (keyCodec) Version() uint32 { return 1 }

func (keyCodec) AppendKey(dst []byte, k Key) []byte {
	dst = binary.BigEndian.AppendUint64(dst, uint64(k.AniListID)) //nolint:gosec // putKey refuses an id below 1
	dst = append(dst, byte(len(k.Arr)))                           //nolint:gosec // putKey refuses an arr over 255 bytes
	dst = append(dst, k.Arr...)
	return append(dst, k.Finding[:]...)
}

func (keyCodec) ParseKey(b []byte) (Key, error) {
	if len(b) < 9 || len(b) != 9+int(b[8])+sha256Size {
		return Key{}, fmt.Errorf("ledger.alerts key is %d bytes, not an id, a length-prefixed arr and a digest", len(b))
	}
	k := Key{AniListID: int(binary.BigEndian.Uint64(b)), Arr: string(b[9 : len(b)-sha256Size])} //nolint:gosec // the bits AppendKey wrote
	copy(k.Finding[:], b[len(b)-sha256Size:])
	return k, nil
}

// row is one release finding the ledger knows. A Forfeited row is a baseline
// finding, never exported; any other row is open until ResolvedAt is set.
// GoneAt is the newest completed full check's decision that every release
// in Releases is gone. A forfeited row stores no labels: it is never exported.
type row struct {
	Labels      Labels       `json:"labels"`
	Releases    []string     `json:"releases,omitempty"`
	AnnouncedAt store.Millis `json:"announced_at,omitempty"`
	ResolvedAt  store.Millis `json:"resolved_at,omitempty"`
	GoneAt      store.Millis `json:"gone_at,omitempty"`
	Forfeited   bool         `json:"forfeited,omitempty"`
}

func (r *row) Canonicalize() {
	if len(r.Releases) == 0 {
		r.Releases = nil
		return
	}
	r.Releases = slices.Clone(r.Releases)
	slices.Sort(r.Releases)
	r.Releases = slices.Compact(r.Releases)
}

// Tables is the ledger.alerts table and the sources Gate reads.
type Tables struct {
	alerts *bolttable.Table[Key, row]
	src    Sources
}

// Declare defines ledger.alerts on s, reading copies and labels from src.
func Declare(s *store.Schema, src Sources) (*Tables, error) {
	alerts, err := store.Define[Key, row](s, store.LedgerAlerts, keyCodec{}, 1)
	if err != nil {
		return nil, err
	}
	return &Tables{alerts: alerts, src: src}, nil
}

var errBadKey = errors.New("alerting: a ledger.alerts key needs an AniList id above 0 and an arr of at most 255 bytes")

// putKey is the one encoder of ledger.alerts: it stores r under k, or deletes
// k when r is nil.
func (t *Tables) putKey(tx *store.Tx, k Key, r *row) error {
	if k.AniListID < 1 || len(k.Arr) > 255 {
		return errBadKey
	}
	if r == nil {
		_, err := t.alerts.Delete(tx.Tx, k)
		return err
	}
	return t.alerts.Put(tx.Tx, k, r)
}

// Viewer opens a read transaction (store.Store.View).
type Viewer interface {
	View(ctx context.Context, fn func(*store.ReadTx) error) error
}

var _ Viewer = (*store.Store)(nil)

// Collector returns the release findings family: on every scrape it reads
// ledger.alerts in one read transaction and emits each row's frozen labels
// with 1 while open and 0 for 12 hours after its resolve, judged at now. A
// failed read serves the last run's samples.
func (t *Tables) Collector(v Viewer, now func() time.Time) *measure.Collector {
	desc := measure.NewGaugeDesc("seadex_scout_release_finding",
		"One series per exported release finding: 1 while open, 0 for 12 hours after it resolves.",
		measure.UnitNone, LabelNames(),
		measure.WithValues("class", string(BetterRelease), string(MixedGroup), string(Unverifiable)),
		measure.WithValues("cause", append([]string{""}, wire.PlaceCause("").Values()...)...))
	return measure.NewCollector(func(ctx context.Context, e *measure.Emitter) error {
		type sample struct {
			labels []string
			value  float64
		}
		var out []sample
		at := now()
		err := v.View(ctx, func(r *store.ReadTx) error {
			return t.alerts.Scan(r, bolttable.Range{}, func(_ Key, w *row) (bool, error) {
				switch {
				case w.Forfeited:
				case w.ResolvedAt == 0:
					out = append(out, sample{w.Labels.Values(), 1})
				case at.Sub(w.ResolvedAt.Time()) < resolvedHold:
					out = append(out, sample{w.Labels.Values(), 0})
				}
				return true, nil
			})
		})
		if err != nil {
			return err
		}
		for _, s := range out {
			e.Emit(desc, s.value, s.labels...)
		}
		return nil
	}, desc)
}
