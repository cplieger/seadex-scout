package scout

import (
	"time"

	"github.com/cplieger/seadex-scout/internal/feedscope"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/store"
)

// observeProwlarr writes the calls of each scope on turns on. The AnimeBytes
// scope is not configured without its passkey.
func (s *StoreState) observeProwlarr(tx *store.Tx, on indexer.Switches, calls map[string]indexer.ScopeFacts, now time.Time) error {
	if calls == nil {
		return nil
	}
	for _, scope := range feedscope.Names() {
		if !on.On(scope) {
			continue
		}
		f := calls[scope]
		err := s.t.Health.ObserveProwlarr(tx, scope, &healthstate.ProwlarrFacts{
			LastAt: f.LastAt, Failures: f.Failures, LastClass: f.LastClass, LastError: f.LastError, Call: f.Call,
			HarvestLatch: f.HarvestLatch, Successes: f.Successes, Latency: f.Latency,
			Configured: scope != feedscope.AB || on.Passkey, Observed: f.Observed,
		}, now)
		if err != nil {
			return err
		}
	}
	return nil
}
