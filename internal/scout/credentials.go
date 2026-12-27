package scout

import (
	"errors"
	"maps"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/feedscope"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/store"
)

// observeProwlarr records in o every Prowlarr scope's calls, in scope order.
func (s *Scout) observeProwlarr(o *Observed) {
	if s.calls == nil {
		return
	}
	facts, passkey := s.calls.Snapshot(), !indexer.UnusableABPasskey(s.upstream().ABPasskey)
	o.Prowlarr = map[string]healthstate.ProwlarrFacts{}
	for _, scope := range feedscope.Names() {
		f := facts[scope]
		o.Prowlarr[scope] = healthstate.ProwlarrFacts{
			LastAt: f.LastAt, Failures: maps.Clone(f.Failures), LastClass: f.LastClass, LastError: f.LastError,
			HarvestLatch: f.HarvestLatch, Successes: f.Successes, Latency: f.Latency,
			Configured: scope != feedscope.AB || passkey, Observed: f.Observed,
		}
	}
}

// observeProwlarr writes each scope in facts the Indexer part tx holds sets
// a Torznab URL for; while that part cannot be read it writes none.
func (s *StoreState) observeProwlarr(tx *store.Tx, facts map[string]healthstate.ProwlarrFacts, now time.Time) error {
	if len(facts) == 0 {
		return nil
	}
	ix, err := s.t.Settings.Indexer(tx.Read())
	switch {
	case errors.Is(err, bolttable.ErrCorrupt):
		return nil
	case err != nil:
		return err
	}
	for _, scope := range ix.Trackers() {
		f, ok := facts[scope]
		if !ok {
			continue
		}
		if _, err := s.t.Health.ObserveProwlarr(tx, scope, &f, now); err != nil {
			return err
		}
	}
	return nil
}
