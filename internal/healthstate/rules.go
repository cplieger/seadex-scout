package healthstate

import (
	"maps"
	"slices"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
)

// FullCheckStale is how old the last completed full check may be before the
// scout is Failing: three daily full checks.
const FullCheckStale = 72 * time.Hour

// The reasons a component's verdict and its stored read share.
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
	Now               time.Time
	Started           time.Time
	Deadline          time.Time
	LastCompletedFull time.Time
	LastRun           RunResult
}

// Scout is the scout and scheduler component's rule.
func Scout(f ScoutFacts) Verdict { //nolint:gocritic // every rule takes its facts by value, so one table runner serves them all
	full := f.LastCompletedFull
	if full.IsZero() {
		full = f.Started
	}
	switch {
	case !f.Deadline.IsZero() && f.Now.After(f.Deadline):
		return Verdict{State: Failing, Reason: "deadline_passed"}
	case f.Now.Sub(full) > FullCheckStale:
		return Verdict{State: Failing, Reason: "full_check_stale"}
	}
	switch f.LastRun {
	case RunOK:
		return Verdict{State: OK}
	case RunDegraded:
		return Verdict{State: Degraded, Reason: "pass_degraded"}
	case RunInterrupted:
		return Verdict{State: Degraded, Reason: "pass_interrupted"}
	case RunFailed:
		return Verdict{State: Failing, Reason: "pass_failed"}
	default:
		return Verdict{State: Unknown}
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
type ArrFacts struct {
	Walk          WalkOutcome
	Unread        []SeriesFailure
	EmptyStreak   int
	PartialStreak int
	UnreadMore    int
	Configured    bool
}

// SeriesFailure is one series whose episode fetch failed: its arr item id
// and the fetch's failure class.
type SeriesFailure struct {
	Failure arrwalk.ArrFailure
	ArrID   int
}

// UnreadKept bounds the unread series an arr's observation row keeps, so the
// row stays a few kilobytes whatever the walk met.
const UnreadKept = 50

// Arr is an arr's walk component's rule.
func Arr(f ArrFacts) Verdict {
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
	CatalogueFailures int
	Observed          bool
	// Fetched is an observation that carries a catalogue fetch's outcome,
	// LastFailed; the quick check's latches carry none.
	Fetched              bool
	LastFailed           bool
	Unreachable          bool
	UnreachableEscalated bool
	Oversize             bool
	OversizeEscalated    bool
}

// SeaDex is SeaDex's rule.
func SeaDex(f SeaDexFacts) Verdict {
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
	DegradedStreak int
	Observed       bool
	PassDegraded   bool
	PenaltyActive  bool
}

// AniList is AniList's rule.
func AniList(f AniListFacts) Verdict {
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
// none is known; and RunStart, when the current run of failed loads began,
// zero on its first failure. The map is stale once the later of the two is
// older than degradation.TickEscalationThreshold pass intervals, so a quiet
// stretch with no load never counts.
type MappingFacts struct {
	Now          time.Time
	LastGood     time.Time
	RunStart     time.Time
	PassInterval time.Duration
	Observed     bool
	Refused      bool
}

// Mapping is the animap mapping's rule.
func Mapping(f MappingFacts) Verdict { //nolint:gocritic // every rule takes its facts by value, so one table runner serves them all
	switch {
	case !f.Observed:
		return Verdict{State: Unknown}
	case f.Refused:
		since := f.RunStart
		if since.IsZero() {
			since = f.Now
		}
		if f.LastGood.After(since) {
			since = f.LastGood
		}
		stale := f.LastGood.IsZero() || f.Now.Sub(since) > degradation.TickEscalationThreshold*f.PassInterval
		return escalated(stale, reasonMappingStale, degradation.MappingStale)
	default:
		return Verdict{State: OK}
	}
}

// PairID names a (feed key, class) pair: a stored key's id or the env key.
type PairID struct {
	Class  string
	KeyID  uint64
	EnvKey bool
}

// ReadPair is one (feed key, class) pair's qualifying reads, oldest first.
type ReadPair struct {
	Reads []time.Time
	ID    PairID
}

// IndexerFacts are the indexer listener's facts at Now.
type IndexerFacts struct {
	Now            time.Time
	Pairs          []ReadPair
	Callers        []CallerFacts
	BadAPIKey24h   int
	Configured     bool
	ListenerFailed bool
	NoFeedKey      bool
	Truncation     bool
}

// CallerFacts are one expected caller's facts: its arr, the (key, class)
// pair it reads as, when the owner recorded the expectation, and that pair's
// qualifying reads in any order. A read before RecordedAt does not count.
type CallerFacts struct {
	RecordedAt time.Time
	Arr        string
	Reads      []time.Time
	Pair       PairID
}

// CallerState is an expected caller's read state.
type CallerState string

// The caller states. A waiting or read-once caller is Unknown until its
// deadline, then not-read or read-once-only, each Failing.
const (
	CallerWaiting      CallerState = "waiting"
	CallerReadOnce     CallerState = "read_once"
	CallerOK           CallerState = "ok"
	CallerNotRead      CallerState = "not_read"
	CallerReadOnceOnly CallerState = "read_once_only"
)

// The expected-caller thresholds. An arr's indexer test reads the feed
// once, so only a second read secondReadAfter after the first proves the
// arr's own RSS sync reads it.
const (
	secondReadAfter = 10 * time.Minute
	callerDeadline  = 24 * time.Hour
)

// callerReads are c's reads from RecordedAt on, oldest first.
func callerReads(c *CallerFacts) []time.Time {
	var out []time.Time
	for _, r := range c.Reads {
		if !r.Before(c.RecordedAt) {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, time.Time.Compare)
	return out
}

// callerState is c's state at now over reads, callerReads(c).
func callerState(c *CallerFacts, reads []time.Time, now time.Time) CallerState {
	if len(reads) > 0 && reads[len(reads)-1].Sub(reads[0]) >= secondReadAfter {
		return CallerOK
	}
	due := now.Sub(c.RecordedAt) >= callerDeadline
	switch {
	case len(reads) == 0 && due:
		return CallerNotRead
	case due:
		return CallerReadOnceOnly
	case len(reads) == 0:
		return CallerWaiting
	default:
		return CallerReadOnce
	}
}

// Indexer is the indexer listener's rule.
func Indexer(f IndexerFacts) Verdict { //nolint:gocritic // every rule takes its facts by value, so one table runner serves them all
	switch {
	case !f.Configured:
		return Verdict{State: NotConfigured}
	case f.ListenerFailed:
		return Verdict{State: Failing, Reason: "listener_failed"}
	case f.NoFeedKey:
		return Verdict{State: Failing, Reason: "no_feed_key"}
	}
	waiting := false
	for i := range f.Callers {
		c := &f.Callers[i]
		switch callerState(c, callerReads(c), f.Now) {
		case CallerNotRead:
			return Verdict{State: Failing, Reason: "caller_not_read"}
		case CallerReadOnceOnly:
			return Verdict{State: Failing, Reason: "caller_read_once"}
		case CallerWaiting, CallerReadOnce:
			waiting = true
		case CallerOK:
		}
	}
	gap := OK
	for _, p := range f.Pairs {
		gap = worse(gap, readGap(p, f.Now))
	}
	switch {
	case gap == Failing:
		return Verdict{State: Failing, Reason: "read_gap"}
	case f.BadAPIKey24h > 0:
		return Verdict{State: Degraded, Reason: "bad_apikey"}
	case f.Truncation:
		return Verdict{State: Degraded, Reason: "truncation"}
	case gap == Degraded:
		return Verdict{State: Degraded, Reason: "read_gap"}
	case waiting:
		return Verdict{State: Unknown}
	default:
		return Verdict{State: OK}
	}
}

// The read-gap thresholds. assumedReadInterval is the longest RSS
// interval Sonarr and Radarr accept, taken while a pair has fewer than
// minReadIntervals intervals to measure.
const (
	assumedReadInterval = 120 * time.Minute
	minReadIntervals    = 3
	gapDegradedFactor   = 4
	gapDegradedFloor    = time.Hour
	gapFailingFactor    = 12
	gapFailingFloor     = 6 * time.Hour
)

// readGap is one pair's state from the silence since its last read against
// its median interval between reads.
func readGap(p ReadPair, now time.Time) State {
	if len(p.Reads) == 0 {
		return OK
	}
	median := assumedReadInterval
	if len(p.Reads)-1 >= minReadIntervals {
		gaps := make([]time.Duration, 0, len(p.Reads)-1)
		for i := 1; i < len(p.Reads); i++ {
			gaps = append(gaps, p.Reads[i].Sub(p.Reads[i-1]))
		}
		slices.Sort(gaps)
		median = gaps[len(gaps)/2]
		if len(gaps)%2 == 0 {
			median = (gaps[len(gaps)/2-1] + median) / 2
		}
	}
	silence := now.Sub(p.Reads[len(p.Reads)-1])
	switch {
	case silence >= max(gapFailingFactor*median, gapFailingFloor):
		return Failing
	case silence >= max(gapDegradedFactor*median, gapDegradedFloor):
		return Degraded
	default:
		return OK
	}
}

// ProwlarrFacts are one Prowlarr scope's facts as its calls left them:
// LastClass is the last call's failure class, "" when it succeeded;
// LastError its text (indexer.ScopeFacts owns its redaction); Failures counts the failed calls by class;
// HarvestLatch names the latch the last harvest run set on the scope, ""
// for none. The key's state is the scope's gate's (GateReads).
type ProwlarrFacts struct {
	LastAt       time.Time
	Failures     map[string]int
	LastClass    string
	LastError    string
	HarvestLatch string
	Successes    int
	Latency      time.Duration
	Configured   bool
	Observed     bool
}

// Prowlarr is a Prowlarr scope's rule.
func Prowlarr(f ProwlarrFacts) Verdict { //nolint:gocritic // every rule takes its facts by value, so one table runner serves them all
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
	Corrupt      []string
	BackupFailed bool
}

// Store is the store's rule.
func Store(f StoreFacts) Verdict {
	switch {
	case len(f.Corrupt) > 0:
		return Verdict{State: Failing, Reason: "store_corrupt"}
	case f.BackupFailed:
		return Verdict{State: Degraded, Reason: "backup_failed"}
	default:
		return Verdict{State: OK}
	}
}

// CredentialsFacts are the refused feed requests of the last 24 hours,
// whether the second factor is off, and the account signed in from outside
// the LAN while it is.
type CredentialsFacts struct {
	OutsideSignIn   string
	FeedRejected24h int
	SecondFactorOff bool
}

// Credentials is the credentials component's rule over its stored facts;
// GateReads.Judge adds its outbound keys' verdicts.
func Credentials(f CredentialsFacts) Verdict {
	switch {
	case f.SecondFactorOff && f.OutsideSignIn != "":
		return Verdict{State: Degraded, Reason: "second_factor_off_public"}
	case f.FeedRejected24h > 0:
		return Verdict{State: Degraded, Reason: "feed_key_rejected"}
	case f.SecondFactorOff:
		return Verdict{State: Degraded, Reason: "second_factor_off"}
	default:
		return Verdict{State: OK}
	}
}

// HostSettingRefused is Credentials' verdict v with refused allowed host
// entries, which start ignored and hold in memory until a restart: an OK or
// Unknown v turns Degraded host_setting_refused, httpserver's condition name,
// and any other verdict keeps its own reason, since each says what the owner
// can act on before a restart.
func HostSettingRefused(v Verdict, refused int) Verdict {
	if refused > 0 && (v.State == OK || v.State == Unknown) {
		return Verdict{State: Degraded, Reason: "host_setting_refused"}
	}
	return v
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
// the component whose gate gives the verdict.
type KeyRead struct {
	At       time.Time
	Until    time.Time
	Upstream string
	Code     callgate.StateCode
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
	case KindScout, KindArr, KindArrWatch, KindMapping, KindIndexer, KindStore:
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

// keysVerdict is v with the worst key verdict: a key turned off outranks
// every stored reason, a waiting one every Degraded one.
func (g *GateReads) keysVerdict(v Verdict) Verdict {
	waiting := false
	for _, k := range g.Keys {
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

// KeysOff names the outbound keys a gate has turned off, by setting name in
// name order.
func (g *GateReads) KeysOff() []string {
	if g == nil {
		return nil
	}
	var out []string
	for name, k := range g.Keys {
		if k.Code == callgate.StateCredentialDisabled {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}
