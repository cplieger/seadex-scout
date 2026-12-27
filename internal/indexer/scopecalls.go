package indexer

import (
	"errors"
	"maps"
	"net/http"
	"sync"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/httpclient"
	"github.com/cplieger/go/textsafe"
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

// ScopeFacts are one Prowlarr scope's calls since the process started:
// LastAt is when the last call was sent, LastClass its failure class ("" when
// it succeeded) and LastError its text with the upstream's secrets redacted
// (TestScopeCallsRedactTheRecordedError); HarvestLatch is the latch the
// last harvest run that queried the scope left on it, "" for none.
type ScopeFacts struct {
	LastAt       time.Time
	Failures     map[string]int
	LastClass    string
	LastError    string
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

// call records one call on scope sent at sent that took latency; redacted is
// the error text record redacted.
func (c *ScopeCalls) call(scope string, sent time.Time, latency time.Duration, class, redacted string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.state(scope)
	f := &s.facts
	f.Observed, f.LastAt, f.Latency, f.LastClass, f.LastError = true, sent, latency, class, redacted
	if class == "" {
		f.Successes++
	} else {
		if f.Failures == nil {
			f.Failures = map[string]int{}
		}
		f.Failures[class]++
	}
}

// harvested records the latch one harvest run left on scope.
func (c *ScopeCalls) harvested(scope, latch string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.state(scope).facts.HarvestLatch = latch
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

// record reports one finished search to u's recorder. A call its caller
// abandoned says nothing about the upstream and is left out.
func (u *upstream) record(sent time.Time, latency time.Duration, err error, abandoned bool) {
	if u.calls == nil || abandoned {
		return
	}
	if err == nil {
		u.calls.call(u.name, sent, latency, "", "")
		return
	}
	msg, _ := textsafe.RedactSingleLineCapped(err.Error(), upstreamTextMaxBytes, "...", u.upstreamSecrets()...)
	u.calls.call(u.name, sent, latency, callClass(err), msg)
}
