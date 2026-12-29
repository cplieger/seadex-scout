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

// Tables is the one writer of the ledger, over the sources Gate reads.
type Tables struct{ src Sources }

// New returns the ledger, reading copies and labels from src.
func New(src Sources) *Tables { return &Tables{src: src} }

// Viewer opens a read transaction (store.Store.View).
type Viewer interface {
	View(ctx context.Context, fn func(*store.ReadTx) error) error
}

var _ Viewer = (*store.Store)(nil)

// Told is one finding as it was first told: ID is its finding label, and
// ResolvedAt is zero while it is open.
type Told struct {
	AnnouncedAt time.Time
	ResolvedAt  time.Time
	ID          string
	Release
}

const selectTold = "select finding, facts, announced_at, resolved_at from alerts where not forfeited "

func scanTold(scan store.Scan) (t Told, err error) {
	var announced, resolved store.Millis
	err = scan(&t.ID, store.JSON(&t.Release), &announced, &resolved)
	t.AnnouncedAt, t.ResolvedAt = announced.TimeOrZero(), resolved.TimeOrZero()
	return t, err
}

// Get is the told finding of id; found is false for an unknown one and for one
// there at the first check, which is never told.
func (*Tables) Get(r *store.ReadTx, id string) (t Told, found bool, err error) {
	return store.One(r, scanTold, selectTold+"and finding = ?", id)
}

// Collector returns the release findings family: on every scrape it emits
// each told finding with its labels at 1 while it is open and 0 for 12
// hours after its resolve, judged at now. A failed read serves the last
// run's samples.
func (*Tables) Collector(v Viewer, now func() time.Time) *measure.Collector {
	desc := measure.NewGaugeDesc("seadex_scout_release_finding",
		"One series per exported release finding: 1 while open, 0 for 12 hours after it resolves.",
		measure.UnitNone, LabelNames(),
		measure.WithValues("class", string(BetterRelease), string(MixedGroup), string(Unverifiable)),
		measure.WithValues("cause", append([]string{""}, wire.PlaceCause("").Values()...)...))
	return measure.NewCollector(func(ctx context.Context, e *measure.Emitter) error {
		var out []Told
		err := v.View(ctx, func(r *store.ReadTx) (err error) {
			out, err = store.All(r, scanTold, selectTold+"and (resolved_at = 0 or resolved_at > ?)", store.MillisOf(now().Add(-resolvedHold)))
			return err
		})
		if err != nil {
			return err
		}
		for i := range out {
			value := 0.0
			if out[i].ResolvedAt.IsZero() {
				value = 1
			}
			labels := out[i].Labels(out[i].ID)
			e.Emit(desc, value, labels.Values()...)
		}
		return nil
	}, desc)
}
