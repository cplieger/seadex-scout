// Package telemetry owns the store's telemetry namespace: one record per
// Torznab request, written by a bounded sink off the request path, and the
// reads the indexer listener's health rule takes from them; and the
// outbound clients' calls, folded into hourly buckets per upstream. Only
// this package writes telemetry.requests and telemetry.call_buckets.
package telemetry

import "time"

// Function is what a Torznab request asked for: capabilities, the RSS check
// (an empty q) or a search.
type Function string

// The functions.
const (
	FunctionCaps   Function = "caps"
	FunctionRSS    Function = "rss"
	FunctionSearch Function = "search"
)

// Class is the arr a request came from, read from its categories and search
// type; ClassNone is neither.
type Class string

// The classes.
const (
	ClassTV     Class = "tv"
	ClassMovies Class = "movies"
	ClassNone   Class = "none"
)

// Outcome is how the handler answered a request.
type Outcome string

// The outcomes.
const (
	OutcomeAnswered Outcome = "answered"
	OutcomeRejected Outcome = "rejected"
	OutcomeFault    Outcome = "fault"
)

// The reason codes of a rejected or faulted request.
const (
	ReasonBadKey              = "bad_apikey"
	ReasonNoScope             = "no_tracker_scope"
	ReasonNoSuchFunction      = "no_such_function"
	ReasonABPasskey           = "ab_passkey_not_configured" //nolint:gosec // a reason code, not a credential
	ReasonFeedKeyNotSet       = "feed_key_not_set"
	ReasonFeedKeysUnreadable  = "feed_keys_unreadable"
	ReasonSnapshotUnavailable = "snapshot_unavailable"
	ReasonUpstreamFailed      = "upstream_failed"
	ReasonPanic               = "panic"
)

// Key is the feed key a request presented: a stored key by ID, or
// SEADEX_SCOUT_FEED_KEY's when Env is set. The zero Key is none, or one that
// did not verify.
type Key struct {
	ID  uint64
	Env bool
}

// Request is one Torznab request as the handler saw it. Query, Season and
// Episode are the request's terms, already capped by the handler; the counts
// are what the answer held.
type Request struct {
	At                time.Time
	Scope             string
	Function          Function
	Class             Class
	Outcome           Outcome
	Reason            string
	Query             string
	Season            string
	Episode           string
	Client            string
	Key               Key
	Duration          time.Duration
	Returned          int
	Curated           int
	Catalogue         int
	IdentityConflicts int
	Placeholder       bool
	Truncated         bool
}

// Record is one stored row: a request, or, when Dropped is set, the count
// of requests a full sink dropped before the flush at At.
type Record struct {
	Request
	Dropped int64
}

// qualifies reports whether r is a read the indexer listener's rule counts:
// an answered RSS check or search from Sonarr or Radarr with a verified key.
func (r *Request) qualifies() bool {
	return r.Outcome == OutcomeAnswered &&
		(r.Function == FunctionRSS || r.Function == FunctionSearch) &&
		(r.Class == ClassTV || r.Class == ClassMovies) &&
		r.Key != Key{}
}
