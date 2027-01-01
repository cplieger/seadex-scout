// Package healthmark owns the daemon's health verdict, which GET /healthz
// answers and the image HEALTHCHECK probes. One health.Loops sets it: healthy
// while the daemon is ready, every work loop holds its lease and the store
// is open.
package healthmark

import (
	"context"
	"slices"
	"sync"

	"github.com/cplieger/go/health/v2"
)

// OpenClass is why the store could not open, the hold state's class.
type OpenClass string

// The open classes, store.classifyOpen's reasons.
const (
	ClassUnreadable   OpenClass = "store_unreadable"
	ClassFormat       OpenClass = "store_format"
	ClassUpdateFailed OpenClass = "store_update_failed"
)

// LoopID names one work loop; health.loop.stalled logs it as loop_id.
type LoopID string

// The work loops, each registered by its owner when it runs in this mode.
const (
	LoopPasses    LoopID = "passes"
	LoopArrWatch  LoopID = "arr_watch"
	LoopFeed      LoopID = "feed"
	LoopStoreCare LoopID = "store_care"
)

// The phase's and the owner's sentences.
const (
	statusSentence = "seadex-scout is starting or stopping"
	ownerSentence  = "seadex-scout's health check has stopped updating"
)

// loopSentences, openClasses' unavailableSentence and
// otherSentence are /healthz's reasons, one fixed plain sentence each, in the
// order the body lists them. The endpoint answers without authentication, so
// none carries a variable part: store_unavailable has one sentence per class,
// never the file's path or the open's error.
var (
	loopSentences = []struct {
		id       LoopID
		sentence string
	}{
		{LoopPasses, "the pass executor has stopped finishing passes"},
		{LoopArrWatch, "the arr watch loop has stopped"},
		{LoopFeed, "the feed watch loop has stopped"},
		{LoopStoreCare, "the store care loop has stopped"},
	}
	openClasses = []OpenClass{ClassUnreadable, ClassFormat, ClassUpdateFailed}
)

// otherSentence is listed while the class is one openClasses does not name.
const otherSentence = "the store cannot be opened; stop the container and run " +
	"seadex-scout store restore <backup> or seadex-scout store reset seadex-scout"

func unavailableSentence(c OpenClass) string {
	return "the store cannot be opened (" + string(c) + "); stop the container and run " +
		"seadex-scout store restore <backup> or seadex-scout store reset seadex-scout"
}

// Status is the daemon's one health verdict. It is unhealthy from New until
// Ready and for good after Close; between them it is healthy while Run
// keeps setting it, every registered loop holds its lease and the store is
// open. Its methods are safe for concurrent use.
type Status struct {
	st    *health.Status
	loops *health.Loops
	loop  map[LoopID]*health.Loop
	// unavailable is the hold state's class, "" while the store is open.
	unavailable OpenClass
	mu          sync.Mutex
	ready       bool
	closed      bool
}

// New returns an unhealthy Status with no loop.
func New() *Status {
	s := &Status{st: health.NewStatus(), loop: map[LoopID]*health.Loop{}}
	also := make([]health.Signal, 0, 2+len(openClasses))
	also = append(also, health.SignalFunc(s.live))
	for _, c := range openClasses {
		also = append(also, openNot{s, c})
	}
	also = append(also, openListed{s})
	loops, err := health.NewLoops(s.st, health.LoopsOptions{Also: also})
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

// SetStoreUnavailable records that the store could not open with class, for
// the rest of the process: the hold state ends only with a restart.
func (s *Status) SetStoreUnavailable(class OpenClass) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unavailable = class
}

// Checks are /healthz's checks: the phase, the owner, one per loop, one per
// open class, then one for any other class. The phase lasts until the owner's
// first set after Ready, within one tick, and stands aside while another check
// fails, so each fault gives one sentence. The owner's check fails only once a
// healthy verdict is older than its lease. A loop not registered in this mode
// reads healthy.
func (s *Status) Checks() []health.Check {
	out := make([]health.Check, 0, 3+len(loopSentences)+len(openClasses))
	out = append(out,
		health.Check{Signal: health.SignalFunc(s.settled), Reason: statusSentence},
		health.Check{Signal: s.st.Fresh(s.loops.Lease().Duration()), Reason: ownerSentence},
	)
	for _, l := range loopSentences {
		out = append(out, health.Check{Signal: loopHolds{s, l.id}, Reason: l.sentence})
	}
	for _, c := range openClasses {
		out = append(out, health.Check{Signal: openNot{s, c}, Reason: unavailableSentence(c)})
	}
	out = append(out, health.Check{Signal: openListed{s}, Reason: otherSentence})
	return out
}

// settled reports that the daemon runs and its verdict is healthy, or that a loop or the store
// says why it is not.
func (s *Status) settled() bool {
	if !s.live() {
		return false
	}
	for _, l := range loopSentences {
		if !(loopHolds{s, l.id}).Healthy() {
			return true
		}
	}
	for _, c := range openClasses {
		if !(openNot{s, c}).Healthy() {
			return true
		}
	}
	return !(openListed{s}).Healthy() || s.st.Healthy()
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

type openNot struct {
	s     *Status
	class OpenClass
}

func (c openNot) Healthy() bool {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	return c.s.unavailable != c.class
}

// openListed fails while the class is set and openClasses does not name it, so
// a store reason added without a sentence here still fails /healthz.
type openListed struct{ s *Status }

func (c openListed) Healthy() bool {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	return c.s.unavailable == "" || slices.Contains(openClasses, c.s.unavailable)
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
