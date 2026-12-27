package healthstate

import (
	"maps"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
)

type prowlarrObs struct {
	Failures     map[string]int `json:"failures,omitempty"`
	LastClass    string         `json:"last_class,omitempty"`
	LastError    string         `json:"last_error,omitempty"`
	HarvestLatch string         `json:"harvest_latch,omitempty"`
	LastAt       store.Millis   `json:"last_at,omitempty"`
	LatencyMS    int64          `json:"latency_ms,omitempty"`
	Successes    int            `json:"successes,omitempty"`
	Configured   bool           `json:"configured,omitempty"`
	Observed     bool           `json:"observed,omitempty"`
}

func (o *prowlarrObs) canonicalize() {
	if len(o.Failures) == 0 {
		o.Failures = nil
	}
}

func (o *prowlarrObs) equal(p *prowlarrObs) bool {
	return o.LastClass == p.LastClass && o.LastError == p.LastError && o.HarvestLatch == p.HarvestLatch &&
		o.LastAt == p.LastAt && o.LatencyMS == p.LatencyMS && o.Successes == p.Successes &&
		o.Configured == p.Configured && o.Observed == p.Observed &&
		maps.Equal(o.Failures, p.Failures)
}

// ObserveProwlarr writes Prowlarr scope's component from f at now.
func (t *Tables) ObserveProwlarr(tx *store.Tx, scope string, f *ProwlarrFacts, now time.Time) (Verdict, error) {
	v := Prowlarr(*f)
	obs := observationRow{Prowlarr: prowlarrObs{
		Failures: maps.Clone(f.Failures), LastClass: f.LastClass, LastError: f.LastError,
		HarvestLatch: f.HarvestLatch, LastAt: millisOrZero(f.LastAt), LatencyMS: f.Latency.Milliseconds(),
		Successes: f.Successes, Configured: f.Configured, Observed: f.Observed,
	}}
	obs.Canonicalize()
	return v, t.observe(tx, ComponentID(KindProwlarr, scope), "", v, nil, &obs, now)
}

// ProwlarrFacts reads Prowlarr scope's stored facts, the zero value before
// its first observation.
func (t *Tables) ProwlarrFacts(r *bolttable.ReadTx, scope string) (ProwlarrFacts, error) {
	row, _, err := t.observations.Get(r, []byte(ComponentID(KindProwlarr, scope)))
	if err != nil {
		return ProwlarrFacts{}, err
	}
	o := &row.Prowlarr
	return ProwlarrFacts{
		LastAt: timeOrZero(o.LastAt), Failures: maps.Clone(o.Failures), LastClass: o.LastClass,
		LastError: o.LastError, HarvestLatch: o.HarvestLatch, Successes: o.Successes,
		Latency: time.Duration(o.LatencyMS) * time.Millisecond, Configured: o.Configured,
		Observed: o.Observed,
	}, nil
}
