package healthstate

import (
	"maps"
	"slices"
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
	reasonWalkEmpty         = "walk_empty"
	reasonWalkPartial       = "walk_partial"
	reasonFetchFailed       = "fetch_failed"
	reasonLookupsIncomplete = "lookups_incomplete"
	reasonMappingStale      = "mapping_stale"
)

// RunResult is how the last finished pass ended, as the scout's rule reads
// it; RunNone is no pass yet.
type RunResult string

// The run results.
const (
	RunNone        RunResult = ""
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
// returns is when a clock gave its verdict, zero for any other verdict.
func Scout(f *ScoutFacts, now time.Time) (Verdict, time.Time) {
	stale := f.Started
	if !f.LastCompletedFull.IsZero() {
		stale = f.LastCompletedFull
	}
	stale = stale.Add(FullCheckStale)
	switch {
	case !f.Deadline.IsZero() && now.After(f.Deadline):
		return Verdict{State: Failing, Reason: "deadline_passed"}, f.Deadline
	case now.After(stale):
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

// The walk outcomes; WalkNone is no full check yet.
const (
	WalkNone     WalkOutcome = ""
	WalkComplete WalkOutcome = "complete"
	WalkPartial  WalkOutcome = "partial"
	WalkFailed   WalkOutcome = "walk-failed"
	WalkEmpty    WalkOutcome = "walk-empty"
)

// ArrFacts are one arr's walk component's facts: the last full check's walk
// and the consecutive full checks that ended walk-empty and partial. Unread
// are the series that walk could not fetch episodes for; the stored facts
// keep the UnreadKept lowest item ids and count the rest in UnreadMore.
// Failure is a failed walk's own class.
type ArrFacts struct {
	Failure       *arrwalk.ArrFailure `json:"failure,omitempty"`
	Walk          WalkOutcome         `json:"walk,omitempty"`
	Unread        []SeriesFailure     `json:"unread,omitempty"`
	EmptyStreak   int                 `json:"empty_streak,omitempty"`
	PartialStreak int                 `json:"partial_streak,omitempty"`
	UnreadMore    int                 `json:"unread_more,omitempty"`
	Configured    bool                `json:"configured,omitempty"`
}

// SeriesFailure is one series whose episode fetch failed: its arr item id
// and the fetch's failure class.
type SeriesFailure struct {
	Failure arrwalk.ArrFailure `json:"failure"`
	ArrID   int                `json:"arr_id"`
}

// UnreadKept bounds the unread series an arr's stored facts keep, so they
// stay a few kilobytes whatever the walk met.
const UnreadKept = 50

// Arr is an arr's walk component's rule.
func Arr(f *ArrFacts) Verdict {
	esc := degradation.ReconcileEscalationThreshold
	switch {
	case !f.Configured:
		return Verdict{State: NotConfigured}
	case f.Walk == WalkComplete:
		return Verdict{State: OK}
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
// The map is stale once the later of the two is older than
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
	case f.LastGood.IsZero():
		return escalated(true, reasonMappingStale, degradation.MappingStale), f.RunStart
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
// whether no feed key exists, and whether, in the last 24 hours, a request
// presented no known key or an answer left items out.
type IndexerFacts struct {
	// Hint is what is set by half, one of the Hint words, "" for nothing. The feed works
	// all the same.
	Hint      string `json:"hint,omitempty"`
	NoFeedKey bool   `json:"no_feed_key,omitempty"`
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

// StoreFacts are the store's facts, all held in memory.
type StoreFacts struct {
	// Backup is what is wrong with the backups, one of backup.Conditions.
	Backup  string
	Damaged bool
}

// Store is the store's rule.
func Store(f StoreFacts) Verdict {
	switch {
	case f.Damaged:
		return Verdict{State: Failing, Reason: "store_damaged"}
	case f.Backup != "":
		return Verdict{State: Degraded, Reason: f.Backup}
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
	// Refused holds the ids of the connections whose entered URL their gate
	// refused as a destination, so it sends them nothing.
	Refused []string
}

// KeyRead is one outbound key's verdict at its gate: Code is
// callgate.StateCredentialDisabled for a key turned off, with At when its
// stored record says, callgate.StateCredentialWait for one waiting until
// Until after a refusal, and "" for an accepted key. Upstream is the id of
// the component whose gate gives the verdict. Idle marks a key of an arr that is
// turned off: its verdict stands, and is nobody's problem.
type KeyRead struct {
	At       time.Time
	Until    time.Time
	Upstream string
	Code     callgate.StateCode
	Disable  callgate.DisableReason
	// Status is the HTTP status of the refusal, 0 for none.
	Status int
	Idle   bool
}

// Judge is v, id's stored verdict, with its gate's state at this read: a
// connection whose URL its gate refused Failing destination_refused over
// any stored verdict; a Prowlarr scope Failing while its key is off, and
// it, SeaDex and AniList Degraded while their gate is not ok; Credentials
// Failing on a key turned off and Degraded on one waiting. Otherwise a
// gate's state outranks a stored Degraded reason, since it says why calls
// are not sent now, and never a Failing one. An arr's, its watch's and the
// mapping's verdicts stay their own calls'. A nil g leaves v.
func (g *GateReads) Judge(id string, v Verdict) Verdict {
	if g == nil || v.State == NotConfigured {
		return v
	}
	if slices.Contains(g.Refused, id) {
		return Verdict{State: Failing, Reason: "destination_refused"}
	}
	if v.State == Failing {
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
// gated component, every refused connection and Credentials, once each in
// id order.
func (g *GateReads) Judged() []string {
	if g == nil {
		return nil
	}
	ids := append(slices.Collect(maps.Keys(g.Gates)), ComponentID(KindCredentials, ""))
	ids = append(ids, g.Refused...)
	slices.Sort(ids)
	return slices.Compact(ids)
}

// KeysOff names the outbound keys in use that a gate has turned off, by setting
// name in name order.
func (g *GateReads) KeysOff() []string {
	if g == nil {
		return nil
	}
	var out []string
	for name, k := range g.Keys {
		if k.Code == callgate.StateCredentialDisabled && !k.Idle {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}
