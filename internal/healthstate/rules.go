package healthstate

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/callfail"
	"github.com/cplieger/seadex-scout/internal/degradation"
)

// FullCheckStale is how old the last completed full check may be before the
// scout is Failing: three daily full checks.
const FullCheckStale = 72 * time.Hour

// The reasons more than one rule or test names.
const (
	reasonWalkFailed        = "walk_failed"
	reasonArrUnavailable    = "arr_unavailable"
	reasonWalkEmpty         = "walk_empty"
	reasonWalkPartial       = "walk_partial"
	reasonFetchFailed       = "fetch_failed"
	reasonLookupsIncomplete = "lookups_incomplete"
	reasonMappingStale      = "mapping_stale"
)

// ProwlarrKeyMissing is an indexer whose Prowlarr wants a key that the app does not have.
const ProwlarrKeyMissing = "prowlarr_key_missing"

// RunResult is how the last finished pass ended, as the scout's rule reads
// it; "" is no pass yet.
type RunResult string

// The run results.
const (
	RunOK          RunResult = "ok"
	RunDegraded    RunResult = "degraded"
	RunFailed      RunResult = "failed"
	RunInterrupted RunResult = "interrupted"
)

// ScoutFacts are the scout and scheduler component's facts. Started stands in
// for LastCompletedFull before the first one.
type ScoutFacts struct {
	Started           time.Time `json:"started"`
	Deadline          time.Time `json:"deadline,omitzero"`
	LastCompletedFull time.Time `json:"last_completed_full,omitzero"`
	LastRun           RunResult `json:"last_run,omitempty"`
}

// Scout is the scout and scheduler component's rule at now. The time it
// returns is when a clock gave its verdict, zero for any other verdict. No check is late
// while there is no deadline, since something that has an alert of its own holds them back.
func Scout(f *ScoutFacts, now time.Time) (Verdict, time.Time) {
	stale := f.Started
	if !f.LastCompletedFull.IsZero() {
		stale = f.LastCompletedFull
	}
	stale = stale.Add(FullCheckStale)
	switch {
	case !f.Deadline.IsZero() && now.After(f.Deadline):
		return Verdict{State: Failing, Reason: "deadline_passed"}, f.Deadline
	case !f.Deadline.IsZero() && now.After(stale):
		return Verdict{State: Failing, Reason: "full_check_stale"}, stale
	}
	switch f.LastRun {
	case RunOK:
		return Verdict{State: OK}, time.Time{}
	case RunDegraded:
		return Verdict{State: Degraded, Reason: "pass_degraded"}, time.Time{}
	case RunInterrupted:
		return Verdict{State: Degraded, Reason: "pass_interrupted"}, time.Time{}
	case RunFailed:
		return Verdict{State: Failing, Reason: "pass_failed"}, time.Time{}
	default:
		return Verdict{State: Unknown}, time.Time{}
	}
}

// WalkOutcome is how a full check's walk of one arr ended.
type WalkOutcome string

// The walk outcomes; "" is no full check yet.
const (
	WalkComplete WalkOutcome = "complete"
	WalkPartial  WalkOutcome = "partial"
	WalkFailed   WalkOutcome = "walk_failed"
	WalkEmpty    WalkOutcome = "walk_empty"
)

// ArrFacts are one arr's walk component's facts: the last full check's walk
// and the consecutive full checks that ended walk_empty and partial. Unread
// are the series that walk could not fetch episodes for; the stored facts
// keep the unreadKept lowest item ids and count the rest in UnreadMore.
// Failure is a failed walk's own class, WalkBegan when that walk began, FailedAt when its failure
// was stored, and Heard that the arr has answered its watch since. FailedRow counts the failed
// walks in a row after each of which but the last it has, and Present says that waiting does not
// help: the arr answers and does not give its library.
type ArrFacts struct {
	FailedAt      time.Time           `json:"failed_at,omitzero"`
	WalkBegan     time.Time           `json:"walk_began,omitzero"`
	Failure       *arrwalk.ArrFailure `json:"failure,omitempty"`
	Walk          WalkOutcome         `json:"walk,omitempty"`
	Unread        []SeriesFailure     `json:"unread,omitempty"`
	EmptyStreak   int                 `json:"empty_streak,omitempty"`
	PartialStreak int                 `json:"partial_streak,omitempty"`
	UnreadMore    int                 `json:"unread_more,omitempty"`
	FailedRow     int                 `json:"failed_row,omitempty"`
	Configured    bool                `json:"configured,omitempty"`
	Heard         bool                `json:"heard,omitempty"`
	Present       bool                `json:"present,omitempty"`
}

// unheard reports that an answer of the arr at the time at is the first since its walk failed
// without one.
func (f *ArrFacts) unheard(at time.Time) bool {
	return f.Walk == WalkFailed && !f.Heard && f.Failure != nil && f.Failure.Unanswered() && !at.Before(f.FailedAt)
}

// rowPresent is how many walks in a row an arr fails that answers after each of them until that
// counts as Present although its watch missed it around each: the walk itself can be what
// silences it.
const rowPresent = 3

// present is Present once the arr has answered its watch, which it has done at each look since the
// time since. One that was there all the time was only slow where the failure is Late. Any other
// failure means that it was away for a moment that no look has met, as at a restart, and waiting
// helped unless the next walk fails as well.
func (f *ArrFacts) present(since time.Time) bool {
	there := !f.WalkBegan.IsZero() && !since.After(f.WalkBegan)
	return there && (f.Failure.Late() || f.FailedRow > 1) || f.FailedRow >= rowPresent
}

// SeriesFailure is one series whose episode fetch failed: its arr item id
// and the fetch's failure class.
type SeriesFailure struct {
	Failure arrwalk.ArrFailure `json:"failure"`
	ArrID   int                `json:"arr_id"`
}

// unreadKept bounds the unread series an arr's stored facts keep, so they
// stay a few kilobytes whatever the walk met.
const unreadKept = 50

// Arr is an arr's walk component's rule.
func Arr(f *ArrFacts) Verdict {
	esc := degradation.ReconcileEscalationThreshold
	switch {
	case !f.Configured:
		return Verdict{State: NotConfigured}
	case f.Walk == WalkComplete:
		return Verdict{State: OK}
	case f.Walk == WalkFailed && f.Present:
		return Verdict{State: Failing, Reason: reasonWalkFailed}
	case f.Walk == WalkFailed && f.Heard: // its library is that of before, until a check reads it
		return Verdict{State: Degraded, Reason: reasonArrUnavailable}
	case f.Walk == WalkFailed && f.Failure != nil && f.Failure.Unanswered():
		return Verdict{State: Failing, Reason: reasonArrUnavailable}
	case f.Walk == WalkFailed:
		return Verdict{State: Failing, Reason: reasonWalkFailed}
	case f.Walk == WalkEmpty:
		return escalated(f.EmptyStreak >= esc, reasonWalkEmpty, degradation.LibraryWalkEmpty)
	case f.Walk == WalkPartial:
		return escalated(f.PartialStreak >= esc, reasonWalkPartial, degradation.LibraryWalkPartial)
	default:
		return Verdict{State: Unknown}
	}
}

// escalated is Failing with the lasting condition once a streak reached its
// threshold, and Degraded with the same reason before.
func escalated(reached bool, reason string, c degradation.Condition) Verdict {
	if reached {
		return Verdict{State: Failing, Reason: reason, Condition: c}
	}
	return Verdict{State: Degraded, Reason: reason}
}

// SeaDexFacts are SeaDex's facts. CatalogueFailures counts consecutive full
// checks whose catalogue fetch failed; the two latches and whether each has
// outlasted its tolerance are the quick check's.
type SeaDexFacts struct {
	// Call is why the last failed call did, in these facts and in the two below.
	Call                 callfail.Failure `json:"call,omitzero"`
	CatalogueFailures    int              `json:"catalogue_failures,omitempty"`
	Observed             bool             `json:"observed,omitempty"`
	LastFailed           bool             `json:"last_failed,omitempty"`
	Unreachable          bool             `json:"unreachable,omitempty"`
	UnreachableEscalated bool             `json:"unreachable_escalated,omitempty"`
	Oversize             bool             `json:"oversize,omitempty"`
	OversizeEscalated    bool             `json:"oversize_escalated,omitempty"`
}

// SeaDex is SeaDex's rule.
func SeaDex(f *SeaDexFacts) Verdict {
	switch {
	case !f.Observed:
		return Verdict{State: Unknown}
	case f.Unreachable && f.UnreachableEscalated:
		return Verdict{State: Failing, Reason: "unreachable", Condition: degradation.SeaDexUnreachable}
	case f.Oversize && f.OversizeEscalated:
		return Verdict{State: Failing, Reason: "window_oversize", Condition: degradation.SeaDexWindowOversize}
	case f.CatalogueFailures >= degradation.ReconcileEscalationThreshold:
		return Verdict{State: Failing, Reason: reasonFetchFailed, Condition: degradation.SeaDexCatalogueFetchFailing}
	case f.Unreachable:
		return Verdict{State: Degraded, Reason: "unreachable"}
	case f.Oversize:
		return Verdict{State: Degraded, Reason: "window_oversize"}
	case f.LastFailed || f.CatalogueFailures > 0:
		return Verdict{State: Degraded, Reason: reasonFetchFailed}
	default:
		return Verdict{State: OK}
	}
}

// AniListFacts are AniList's facts. DegradedStreak counts consecutive full
// checks whose matching left lookups incomplete.
type AniListFacts struct {
	Call           callfail.Failure `json:"call,omitzero"`
	DegradedStreak int              `json:"degraded_streak,omitempty"`
	Observed       bool             `json:"observed,omitempty"`
	PassDegraded   bool             `json:"pass_degraded,omitempty"`
	PenaltyActive  bool             `json:"penalty_active,omitempty"`
}

// AniList is AniList's rule.
func AniList(f *AniListFacts) Verdict {
	switch {
	case !f.Observed:
		return Verdict{State: Unknown}
	case f.DegradedStreak >= degradation.ReconcileEscalationThreshold:
		return Verdict{State: Failing, Reason: reasonLookupsIncomplete, Condition: degradation.AniListLookupsFailing}
	case f.PassDegraded:
		return Verdict{State: Degraded, Reason: reasonLookupsIncomplete}
	case f.PenaltyActive:
		return Verdict{State: Degraded, Reason: "rate_limited"}
	default:
		return Verdict{State: OK}
	}
}

// MappingFacts are the animap mapping's facts: whether the last load failed
// or was refused, so the kept map serves; the time of the last good refresh
// check (a release loaded, or the check confirmed the tag in use), zero when
// none is known; and RunStart, when the current run of failed loads began.
// The map is stale, or there is none yet, once the later of the two is older than
// degradation.TickEscalationThreshold pass intervals, so a quiet stretch
// with no load never counts.
type MappingFacts struct {
	LastGood     time.Time        `json:"last_good,omitzero"`
	RunStart     time.Time        `json:"run_start,omitzero"`
	Call         callfail.Failure `json:"call,omitzero"`
	PassInterval time.Duration    `json:"pass_interval_ns"`
	Observed     bool             `json:"observed,omitempty"`
	Refused      bool             `json:"refused,omitempty"`
}

// Mapping is the animap mapping's rule at now. The time it returns is when
// the map turned stale, or when the loads began to fail while it is not.
func Mapping(f *MappingFacts, now time.Time) (Verdict, time.Time) {
	switch {
	case !f.Observed:
		return Verdict{State: Unknown}, time.Time{}
	case !f.Refused:
		return Verdict{State: OK}, time.Time{}
	}
	from := f.RunStart
	if f.LastGood.After(from) {
		from = f.LastGood
	}
	stale := from.Add(degradation.TickEscalationThreshold * f.PassInterval)
	if now.After(stale) {
		return escalated(true, reasonMappingStale, degradation.MappingStale), stale
	}
	return escalated(false, reasonMappingStale, degradation.MappingStale), f.RunStart
}

// IndexerFacts are the facts of an indexer with a Prowlarr Torznab URL set:
// whether no feed key exists, whether Prowlarr refused the last call of a tracker
// while the app has no key to send, and whether, in the last 24 hours, a request
// presented no known key or an answer left items out.
type IndexerFacts struct {
	// Hint is what is set by half, one of the Hint words, "" for nothing. The feed works
	// all the same.
	Hint      string `json:"hint,omitempty"`
	NoFeedKey bool   `json:"no_feed_key,omitempty"`
	KeyWanted bool   `json:"key_wanted,omitempty"`
	Refused   bool   `json:"refused,omitempty"`
	Cut       bool   `json:"cut,omitempty"`
}

// What is set by half: searches go to Prowlarr without a key, which it takes only from
// addresses it trusts; an AnimeBytes passkey has no AnimeBytes address to serve; the feed
// serves AnimeBytes releases that the filters keep out of the findings.
const (
	HintNoProwlarrKey = "no_prowlarr_key"
	HintPasskeyUnused = "passkey_unused"
	HintAnimeBytesOff = "animebytes_off"
)

// Indexer is the indexer listener's rule.
func Indexer(f *IndexerFacts) Verdict {
	switch {
	case f.NoFeedKey:
		return Verdict{State: Failing, Reason: "no_feed_key"}
	case f.KeyWanted:
		return Verdict{State: Failing, Reason: ProwlarrKeyMissing}
	case f.Refused:
		return Verdict{State: Degraded, Reason: "bad_apikey"}
	case f.Cut:
		return Verdict{State: Degraded, Reason: "truncation"}
	default:
		return Verdict{State: OK, Reason: f.Hint}
	}
}

// ProwlarrFacts are one Prowlarr scope's facts as its calls left them:
// LastClass is the last call's failure class, "" when it succeeded;
// LastError its text (indexer.ScopeFacts owns its redaction) and Call httpclient's
// words for it; Failures counts the failed calls by class;
// HarvestLatch names the latch the last harvest run set on the scope, ""
// for none. The key's state is the scope's gate's (GateReads).
type ProwlarrFacts struct {
	LastAt       time.Time        `json:"last_at,omitzero"`
	Failures     map[string]int   `json:"failures,omitempty"`
	LastClass    string           `json:"last_class,omitempty"`
	LastError    string           `json:"last_error,omitempty"`
	Call         callfail.Failure `json:"call,omitzero"`
	HarvestLatch string           `json:"harvest_latch,omitempty"`
	Successes    int              `json:"successes,omitempty"`
	Latency      time.Duration    `json:"latency_ns,omitempty"`
	Configured   bool             `json:"configured,omitempty"`
	Observed     bool             `json:"observed,omitempty"`
}

// Prowlarr is a Prowlarr scope's rule.
func Prowlarr(f *ProwlarrFacts) Verdict {
	switch {
	case !f.Configured:
		return Verdict{State: NotConfigured}
	case !f.Observed:
		return Verdict{State: Unknown}
	case f.LastClass != "":
		return Verdict{State: Degraded, Reason: "request_failed"}
	case f.HarvestLatch != "":
		return Verdict{State: Degraded, Reason: "harvest_latched"}
	default:
		return Verdict{State: OK}
	}
}

// CredentialsFacts are whether a feed request presented no known key in the
// last 24 hours.
type CredentialsFacts struct {
	FeedRefused bool `json:"feed_refused,omitempty"`
}

// Credentials is the credentials component's rule over its stored facts;
// GateReads.Judge adds its outbound keys' verdicts.
func Credentials(f *CredentialsFacts) Verdict {
	if f.FeedRefused {
		return Verdict{State: Degraded, Reason: "feed_key_rejected"}
	}
	return Verdict{State: OK}
}

// GateReads are the upstream gates' states at one read. They live in the
// gates' memory and are never stored, so an answer judges them when it is
// built.
type GateReads struct {
	// Gates holds each gate's State by the id of the component it shows on.
	Gates map[string]callgate.State
	// Keys holds each outbound key a gate binds by its setting's name.
	Keys map[string]KeyRead
}

// KeyRead is one outbound key's verdict at its gate: Code is
// callgate.StateCredentialDisabled for a key turned off, with At when its
// stored record says and Seen when this process first saw it so, callgate.StateCredentialWait for one waiting until
// Until after a refusal, and "" for an accepted key. Upstream is the id of
// the component whose gate gives the verdict. Idle marks a key of an arr that is
// turned off: its verdict stands, and is nobody's problem.
type KeyRead struct {
	At       time.Time
	Seen     time.Time
	Until    time.Time
	Upstream string
	Code     callgate.StateCode
	Disable  callgate.DisableReason
	// Status is the HTTP status of the refusal, 0 for none.
	Status int
	Idle   bool
}

// Judge is v, id's stored verdict, with its gate's state at this read: a
// Prowlarr scope Failing while its key is off, and
// it, SeaDex and AniList Degraded while their gate is not ok; Credentials
// Failing on a key turned off and Degraded on one waiting. Otherwise a
// gate's state outranks a stored Degraded reason, since it says why calls
// are not sent now, and never a Failing one. An arr's, its watch's and the
// mapping's verdicts stay their own calls'. A nil g leaves v.
func (g *GateReads) Judge(id string, v Verdict) Verdict {
	if g == nil || v.State == NotConfigured || v.State == Failing {
		return v
	}
	kind, _, err := ParseComponentID(id)
	if err != nil {
		return v
	}
	switch kind {
	case KindCredentials:
		return g.keysVerdict(v)
	case KindProwlarr:
		if s := g.Gates[id]; s.Health == callgate.HealthDisabled {
			return Verdict{State: Failing, Reason: string(s.Code)}
		}
		return g.gateVerdict(id, v)
	case KindSeaDex, KindAniList:
		return g.gateVerdict(id, v)
	case KindScout, KindArr, KindArrWatch, KindMapping, KindIndexer, KindStore, KindAccess:
	}
	return v
}

// gateVerdict is v Degraded while id's gate is not ok.
func (g *GateReads) gateVerdict(id string, v Verdict) Verdict {
	s := g.Gates[id]
	if s.Health == callgate.HealthOK || s.Health == "" {
		return v
	}
	return Verdict{State: Degraded, Reason: gateReason(s.Code)}
}

// gateReason is the reason a gate's code gives its component: held for a
// hold of the upstream or of a pool, cooling after repeated temporary
// failures, else the code itself.
func gateReason(c callgate.StateCode) string {
	switch c {
	case callgate.StateHeld, callgate.StateSlowed:
		return "held"
	case callgate.StateUnreachable:
		return "cooling"
	case callgate.StateCredentialWait, callgate.StateCredentialDisabled, callgate.StatePaced:
	}
	return string(c)
}

// keysVerdict is v with the worst verdict of a key in use: a key turned off
// outranks every stored reason, a waiting one every Degraded one.
func (g *GateReads) keysVerdict(v Verdict) Verdict {
	waiting := false
	for _, k := range g.Keys {
		if k.Idle {
			continue
		}
		switch k.Code {
		case callgate.StateCredentialDisabled:
			return Verdict{State: Failing, Reason: string(k.Code)}
		case callgate.StateCredentialWait:
			waiting = true
		default:
		}
	}
	if waiting {
		return Verdict{State: Degraded, Reason: string(callgate.StateCredentialWait)}
	}
	return v
}

// Judged are the ids of the components a gate's state can judge: every
// gated component and Credentials, in id order.
func (g *GateReads) Judged() []string {
	if g == nil {
		return nil
	}
	return slices.Sorted(slices.Values(append(slices.Collect(maps.Keys(g.Gates)), ComponentID(KindCredentials, ""))))
}

// KeyOff is an outbound key in use that a gate has turned off: the name of its setting, and
// since when, zero where nobody can tell.
type KeyOff struct {
	At   time.Time
	Name string
}

// KeysOff are the keys in use that a gate has turned off, in name order.
func (g *GateReads) KeysOff() []KeyOff {
	if g == nil {
		return nil
	}
	var out []KeyOff
	for name, k := range g.Keys {
		if k.Code == callgate.StateCredentialDisabled && !k.Idle {
			out = append(out, KeyOff{Name: name, At: cmp.Or(k.At, k.Seen)})
		}
	}
	slices.SortFunc(out, func(a, b KeyOff) int { return strings.Compare(a.Name, b.Name) })
	return out
}
