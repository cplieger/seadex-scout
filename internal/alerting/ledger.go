package alerting

import (
	"context"
	"time"

	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// resolvedHold is how long a resolved finding exports 0: the shipped rules
// read last_over_time over 12 hours, so a series only removed would hold its
// last 1 that long, while a 0 resolves the alert at the next evaluation.
const resolvedHold = 12 * time.Hour

// Key names one finding in the ledger: the copy's AniList id and arr, and
// the hash of the finding's identity (Release.Key).
type Key struct {
	Arr       string
	Finding   string
	AniListID int
}

// Tables is the one writer of the ledger, over the sources Gate reads.
type Tables struct{ src Sources }

// New returns the ledger, reading copies and labels from src.
func New(src Sources) *Tables { return &Tables{src: src} }

// Viewer opens a read transaction (store.Store.View).
type Viewer interface {
	View(ctx context.Context, fn func(*store.ReadTx) error) error
}

var _ Viewer = (*store.Store)(nil)

// Collector returns the release findings family: on every scrape it emits
// each told finding's frozen labels with 1 while it is open and 0 for 12
// hours after its resolve, judged at now. A failed read serves the last
// run's samples.
func (*Tables) Collector(v Viewer, now func() time.Time) *measure.Collector {
	desc := measure.NewGaugeDesc("seadex_scout_release_finding",
		"One series per exported release finding: 1 while open, 0 for 12 hours after it resolves.",
		measure.UnitNone, LabelNames(),
		measure.WithValues("class", string(BetterRelease), string(MixedGroup), string(Unverifiable)),
		measure.WithValues("cause", append([]string{""}, wire.PlaceCause("").Values()...)...))
	return measure.NewCollector(func(ctx context.Context, e *measure.Emitter) error {
		type sample struct {
			labels Labels
			open   bool
		}
		var out []sample
		err := v.View(ctx, func(r *store.ReadTx) (err error) {
			out, err = store.All(r, func(scan store.Scan) (s sample, err error) {
				err = scan(store.JSON(&s.labels), &s.open)
				return s, err
			}, "select labels, resolved_at = 0 from alerts where not forfeited and (resolved_at = 0 or resolved_at > ?)",
				store.MillisOf(now().Add(-resolvedHold)))
			return err
		})
		if err != nil {
			return err
		}
		for i := range out {
			value := 0.0
			if out[i].open {
				value = 1
			}
			e.Emit(desc, value, out[i].labels.Values()...)
		}
		return nil
	}, desc)
}
