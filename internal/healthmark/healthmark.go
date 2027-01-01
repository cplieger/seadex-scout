// Package healthmark owns the daemon's health verdict, which GET /healthz
// answers and the image HEALTHCHECK probes. One health.Loops sets it: healthy
// while the daemon is ready and every work loop holds its lease. What is wrong
// with the store, the accounts or the key file is a condition, whose checks
// stand beside these.
package healthmark

import (
	"context"
	"sync"

	"github.com/cplieger/go/health/v2"
)

// LoopID names one work loop; health.loop.stalled logs it as loop_id.
type LoopID string

// The work loops, each registered by its owner when it runs in this mode.
const (
	LoopPasses    LoopID = "passes"
	LoopSonarr    LoopID = "watch_sonarr"
	LoopRadarr    LoopID = "watch_radarr"
	LoopFeed      LoopID = "feed"
	LoopStoreCare LoopID = "store_care"
	// LoopHold is the one of a daemon whose store cannot open.
	LoopHold LoopID = "hold"
)

// The phase's and the owner's sentences.
const (
	statusSentence = "seadex-scout is starting or stopping"
	ownerSentence  = "seadex-scout's health check has stopped updating"
)

// loopSentences are /healthz's reasons, one fixed plain sentence each, in the
// order the body lists them. The endpoint answers without authentication, so
// none carries a variable part.
var loopSentences = []struct {
	id       LoopID
	sentence string
}{
	{LoopPasses, "the pass executor has stopped finishing passes"},
	{LoopSonarr, "the watch of Sonarr has stopped"},
	{LoopRadarr, "the watch of Radarr has stopped"},
	{LoopFeed, "the feed watch loop has stopped"},
	{LoopStoreCare, "the store care loop has stopped"},
	{LoopHold, "the loop that looks after the closed store has stopped"},
}

// Status is the daemon's one health verdict. It is unhealthy from New until
// Ready and for good after Close; between them it is healthy while Run
// keeps setting it and every registered loop holds its lease. Its methods are
// safe for concurrent use.
type Status struct {
	st     *health.Status
	loops  *health.Loops
	loop   map[LoopID]*health.Loop
	mu     sync.Mutex
	ready  bool
	closed bool
}

// New returns an unhealthy Status with no loop.
func New() *Status {
	s := &Status{st: health.NewStatus(), loop: map[LoopID]*health.Loop{}}
	loops, err := health.NewLoops(s.st, health.LoopsOptions{Also: []health.Signal{health.SignalFunc(s.live)}})
	if err != nil {
		// The Status and every Also entry above are non-nil and Tick is zero.
		panic(err)
	}
	s.loops = loops
	return s
}

// Loop registers the work loop id with lease; call it before Run, once per
// id. The loop's owner beats the loop it returns.
func (s *Status) Loop(id LoopID, lease health.Lease) (*health.Loop, error) {
	lp, err := s.loops.Add(string(id), lease)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loop[id] = lp
	return lp, nil
}

// Run sets the verdict until ctx ends, then calls Close before it stops
// setting, so the shutdown never reads healthy; it returns ctx.Err(), or
// health.Loops' refusal of a second Run.
func (s *Status) Run(ctx context.Context) error {
	inner, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		s.Close()
		cancel()
	})
	defer stop()
	if err := s.loops.Run(inner); ctx.Err() == nil {
		return err
	}
	return ctx.Err()
}

// Checks are /healthz's checks of the daemon itself: the phase, the owner and one per
// loop. The phase lasts until the owner's first set after Ready, within one
// tick, and stands aside while a loop fails, so each fault gives one sentence.
// The owner's check fails only once a healthy verdict is older than its lease.
// A loop not registered in this mode reads healthy.
func (s *Status) Checks() []health.Check {
	out := make([]health.Check, 0, 2+len(loopSentences))
	out = append(out,
		health.Check{Signal: health.SignalFunc(s.settled), Reason: statusSentence},
		health.Check{Signal: s.st.Fresh(s.loops.Lease().Duration()), Reason: ownerSentence},
	)
	for _, l := range loopSentences {
		out = append(out, health.Check{Signal: loopHolds{s, l.id}, Reason: l.sentence})
	}
	return out
}

// settled reports that the daemon runs and its verdict is healthy, or that a loop says why it is
// not.
func (s *Status) settled() bool {
	if !s.live() {
		return false
	}
	for _, l := range loopSentences {
		if !(loopHolds{s, l.id}).Healthy() {
			return true
		}
	}
	return s.st.Healthy()
}

func (s *Status) live() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ready && !s.closed
}

type loopHolds struct {
	s  *Status
	id LoopID
}

func (c loopHolds) Healthy() bool {
	c.s.mu.Lock()
	lp, ok := c.s.loop[c.id]
	c.s.mu.Unlock()
	return !ok || lp.Healthy()
}

// Ready ends boot. It is a no-op after Close.
func (s *Status) Ready() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ready = true
}

// Close starts the drain: the verdict stays unhealthy for good.
func (s *Status) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.st.BeginDrain()
}
