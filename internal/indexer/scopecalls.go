package indexer

import (
	"errors"
	"maps"
	"net/http"
	"sync"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/seadex-scout/internal/callfail"
)

// The failure classes a Prowlarr call is counted under.
const (
	// ClassCredentials is a refused key: an answer the scope gate's switch
	// reads as Refused (GateAnswer).
	ClassCredentials = "credentials"
	ClassRateLimited = "rate_limited"
	// ClassMalformed is a 2xx answer whose body would not decode.
	ClassMalformed = "malformed"
	// ClassRejected is a request the upstream refused for this query alone.
	ClassRejected = "rejected"
	// ClassUnavailable is any other failure: a 5xx, a timeout, a transport
	// error.
	ClassUnavailable = "unavailable"
)

// The harvest latches a run can leave on a scope.
const (
	LatchMalformed  = "malformed"
	LatchRejected   = "rejected"
	LatchNoProgress = "no_progress"
)

// ScopeFacts are one Prowlarr scope's calls: the counts since the process
// started and, since ScopeCalls.Bind, the last call and the latch. LastAt is
// when that call was sent, LastClass its failure class ("" when it succeeded)
// and LastError its text through the upstream's text rule
// (TestScopeCallsRedactTheRecordedError), Call httpclient's words for it; HarvestLatch is the latch the
// last harvest run that queried the scope left on it, "" for none.
type ScopeFacts struct {
	LastAt       time.Time
	Failures     map[string]int
	LastClass    string
	LastError    string
	Call         callfail.Failure
	HarvestLatch string
	Successes    int
	Latency      time.Duration
	Observed     bool
}

// ScopeCalls records every Prowlarr call's outcome per scope, for the
// request path and the title harvest alike. A nil *ScopeCalls records
// nothing. It is safe for concurrent use.
type ScopeCalls struct {
	scopes map[string]*scopeState
	mu     sync.Mutex
}

type scopeState struct {
	// bind is the binding whose calls set the last call and the latch.
	bind  *callgate.Binding
	facts ScopeFacts
}

// NewScopeCalls returns an empty recorder.
func NewScopeCalls() *ScopeCalls {
	return &ScopeCalls{scopes: map[string]*scopeState{}}
}

// Snapshot returns each called scope's facts.
func (c *ScopeCalls) Snapshot() map[string]ScopeFacts {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]ScopeFacts, len(c.scopes))
	for scope, s := range c.scopes {
		f := s.facts
		f.Failures = maps.Clone(f.Failures)
		out[scope] = f
	}
	return out
}

func (c *ScopeCalls) state(scope string) *scopeState {
	s, ok := c.scopes[scope]
	if !ok {
		s = &scopeState{}
		c.scopes[scope] = s
	}
	return s
}

// Bind starts scope's last call and latch anew for the calls on b, which
// alone set them from now on: what a call on the URL or key b replaced still
// answers is only counted.
func (c *ScopeCalls) Bind(scope string, b *callgate.Binding) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.state(scope)
	s.bind, s.facts = b, ScopeFacts{Failures: s.facts.Failures, Successes: s.facts.Successes}
}

// call records one call of u sent at sent that took latency and failed with err, whose
// text u redacts, or succeeded with nil.
func (c *ScopeCalls) call(u *upstream, sent time.Time, latency time.Duration, err error) {
	if c == nil {
		return
	}
	var class, text string
	if err != nil {
		class, text = callClass(err), u.text(err.Error())
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.state(u.name)
	f := &s.facts
	if s.bind == u.bind {
		f.Observed, f.LastAt, f.Latency, f.LastClass, f.LastError, f.Call = true, sent, latency, class, text, callfail.Of(err)
	}
	if class == "" {
		f.Successes++
	} else {
		if f.Failures == nil {
			f.Failures = map[string]int{}
		}
		f.Failures[class]++
	}
}

// harvested records the latch one harvest run left on u's scope.
func (c *ScopeCalls) harvested(u *upstream, latch string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.state(u.name); s.bind == u.bind {
		s.facts.HarvestLatch = latch
	}
}

// callClass is the failure class err is counted under.
func callClass(err error) string {
	switch {
	case GateAnswer(err).Kind == callgate.Refused:
		return ClassCredentials
	case malformedUpstreamBody(err):
		return ClassMalformed
	case requestScopedHarvestError(err):
		return ClassRejected
	}
	if statusErr, ok := errors.AsType[*httpclient.StatusError](err); ok && statusErr.Code == http.StatusTooManyRequests {
		return ClassRateLimited
	}
	return ClassUnavailable
}

// failureAttrs are what a line says of a failed call to u: its class, then the status, the
// cause, and when a gate that refused it opens again, each only when known. Prowlarr's
// own words can repeat the search or a key, so no line holds them.
func (u *upstream) failureAttrs(err error) []any {
	attrs := []any{"upstream", u.name, "class", callClass(err)}
	if status, _ := statusOf(err); status != 0 {
		return append(attrs, "status", status)
	}
	if refused, ok := errors.AsType[*callgate.RefusedError](err); ok {
		attrs = append(attrs, "cause", string(refused.Code))
		if !refused.Until.IsZero() {
			attrs = append(attrs, "until", refused.Until)
		}
		return attrs
	}
	if _, ok := errors.AsType[*upstreamDocError](err); ok {
		return append(attrs, "cause", "torznab_error")
	}
	if cause := httpclient.CauseOf(err); cause != httpclient.CauseUnknown {
		attrs = append(attrs, "cause", cause.String())
	}
	return attrs
}

// record reports one finished search to u's recorder. A call its caller
// abandoned, or one its gate refused because a save retired the binding it
// was captured with, says nothing about the upstream and is left out.
func (u *upstream) record(sent time.Time, latency time.Duration, err error, abandoned bool) {
	if u.calls == nil || abandoned || errors.Is(err, callgate.ErrReleased) {
		return
	}
	u.calls.call(u, sent, latency, err)
}
