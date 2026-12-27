package healthstate

import (
	"cmp"
	"slices"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/store"
)

// failureRow is an arrwalk.ArrFailure as the store keeps it.
type failureRow struct {
	Code       string `json:"code,omitempty"`
	Reason     string `json:"reason,omitempty"`
	App        string `json:"app,omitempty"`
	Version    string `json:"version,omitempty"`
	Current    string `json:"current,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Cause      string `json:"cause,omitempty"`
	Status     int    `json:"status,omitempty"`
	DeadlineMS int64  `json:"deadline_ms,omitempty"`
	Failed     int    `json:"failed,omitempty"`
	Kept       int    `json:"kept,omitempty"`
	Transient  bool   `json:"transient,omitempty"`
}

// failureRowOf is f as the store keeps it, its arr text through redact.
func failureRowOf(failure *arrwalk.ArrFailure, redact arrwalk.Redact) failureRow {
	f := failure.Redacted(redact)
	return failureRow{
		Code: string(f.Code), Reason: f.Reason, App: f.App, Version: f.Version, Current: f.Current,
		Detail: f.Detail, Cause: f.Cause, Status: f.Status, DeadlineMS: f.DeadlineMS, Failed: f.Failed, Kept: f.Kept,
		Transient: f.Transient,
	}
}

// redacted is r with its arr text through redact: a row written again
// carries no text an older rule let through.
func (r *failureRow) redacted(redact arrwalk.Redact) failureRow {
	f := r.failure()
	return failureRowOf(&f, redact)
}

func (r *failureRow) failure() arrwalk.ArrFailure {
	return arrwalk.ArrFailure{
		Code: arrwalk.FailureCode(r.Code), Reason: r.Reason, App: r.App, Version: r.Version, Current: r.Current,
		Detail: r.Detail, Cause: r.Cause, Status: r.Status, DeadlineMS: r.DeadlineMS, Failed: r.Failed, Kept: r.Kept,
		Transient: r.Transient,
	}
}

// class is the failure without its detail: a new message alone is not a
// change of class.
func (r *failureRow) class() failureRow {
	c := *r
	c.Detail = ""
	return c
}

type conditionRow struct {
	State     State        `json:"state"`
	Reason    string       `json:"reason,omitempty"`
	Condition string       `json:"condition,omitempty"`
	Arr       string       `json:"arr,omitempty"`
	Failure   failureRow   `json:"failure,omitzero"`
	Since     store.Millis `json:"since"`
}

func (*conditionRow) Canonicalize() {}

// observationRow holds one component's facts; only its kind's part is set.
// ChangedAt is the time of the write that last changed a fact and OKAt that
// of the last such write that found the component OK; a run row gives the
// latest attempt. Read is the component's last upstream read, which is not
// a fact: a whole read moves its time without moving ChangedAt.
type observationRow struct {
	Indexer     indexerObs     `json:"indexer,omitzero"`
	Read        readObs        `json:"read,omitzero"`
	Scout       scoutObs       `json:"scout,omitzero"`
	Credentials credentialsObs `json:"credentials,omitzero"`
	Prowlarr    prowlarrObs    `json:"prowlarr,omitzero"`
	Arr         arrObs         `json:"arr,omitzero"`
	SeaDex      seadexObs      `json:"seadex,omitzero"`
	AniList     anilistObs     `json:"anilist,omitzero"`
	Mapping     mappingObs     `json:"mapping,omitzero"`
	ChangedAt   store.Millis   `json:"changed_at,omitempty"`
	OKAt        store.Millis   `json:"ok_at,omitempty"`
}

func (o *observationRow) Canonicalize() {
	o.Prowlarr.canonicalize()
	if len(o.Indexer.Callers) == 0 {
		o.Indexer.Callers = nil
	} else {
		o.Indexer.Callers = slices.SortedFunc(slices.Values(o.Indexer.Callers), compareCallers)
	}
	if len(o.Indexer.Pairs) == 0 {
		o.Indexer.Pairs = nil
	} else {
		o.Indexer.Pairs = slices.SortedFunc(slices.Values(o.Indexer.Pairs), comparePairs)
	}
	if len(o.Indexer.Forgotten) == 0 {
		o.Indexer.Forgotten = nil
	} else {
		o.Indexer.Forgotten = slices.SortedFunc(slices.Values(o.Indexer.Forgotten), compareForgotten)
	}
	if len(o.Arr.Unread) == 0 {
		o.Arr.Unread = nil
		return
	}
	sortUnread(o.Arr.Unread)
}

// sameFacts reports whether o and p hold the same facts, their times aside.
func (o *observationRow) sameFacts(p *observationRow) bool {
	return o.Scout == p.Scout && o.Arr.equal(&p.Arr) && o.SeaDex == p.SeaDex &&
		o.AniList == p.AniList && o.Mapping == p.Mapping && slices.Equal(o.Indexer.Callers, p.Indexer.Callers) &&
		slices.Equal(o.Indexer.Pairs, p.Indexer.Pairs) && slices.Equal(o.Indexer.Forgotten, p.Indexer.Forgotten) &&
		o.Credentials == p.Credentials && o.Prowlarr.equal(&p.Prowlarr)
}

type scoutObs struct {
	LastRun           RunResult    `json:"last_run,omitempty"`
	LastCompletedFull store.Millis `json:"last_completed_full,omitempty"`
}

type arrObs struct {
	Walk          WalkOutcome `json:"walk,omitempty"`
	Unread        []unreadRow `json:"unread,omitempty"`
	EmptyStreak   int         `json:"empty_streak,omitempty"`
	PartialStreak int         `json:"partial_streak,omitempty"`
	UnreadMore    int         `json:"unread_more,omitempty"`
	Configured    bool        `json:"configured,omitempty"`
}

// unreadRow is one series the walk could not fetch episodes for, with its
// failure's class.
type unreadRow struct {
	Failure failureRow `json:"failure,omitzero"`
	ArrID   int        `json:"arr_id"`
}

func (o *arrObs) equal(p *arrObs) bool {
	return o.Walk == p.Walk && o.EmptyStreak == p.EmptyStreak && o.PartialStreak == p.PartialStreak &&
		o.UnreadMore == p.UnreadMore && o.Configured == p.Configured && slices.Equal(o.Unread, p.Unread)
}

// arrObsOf is f as the row keeps it: the unread series by item id, the
// first UnreadKept with their failure class, the rest counted.
func arrObsOf(f *ArrFacts, redact arrwalk.Redact) arrObs {
	o := arrObs{
		Walk: f.Walk, EmptyStreak: f.EmptyStreak, PartialStreak: f.PartialStreak,
		UnreadMore: f.UnreadMore, Configured: f.Configured,
	}
	for i := range f.Unread {
		row := failureRowOf(&f.Unread[i].Failure, redact)
		o.Unread = append(o.Unread, unreadRow{ArrID: f.Unread[i].ArrID, Failure: row.class()})
	}
	sortUnread(o.Unread)
	if len(o.Unread) > UnreadKept {
		o.UnreadMore += len(o.Unread) - UnreadKept
		o.Unread = o.Unread[:UnreadKept]
	}
	return o
}

func (o *arrObs) facts() ArrFacts {
	f := ArrFacts{
		Walk: o.Walk, EmptyStreak: o.EmptyStreak, PartialStreak: o.PartialStreak,
		UnreadMore: o.UnreadMore, Configured: o.Configured,
	}
	for i := range o.Unread {
		f.Unread = append(f.Unread, SeriesFailure{ArrID: o.Unread[i].ArrID, Failure: o.Unread[i].Failure.failure()})
	}
	return f
}

// sortUnread orders by item id, then by every failure field, so one set has
// one order.
func sortUnread(rows []unreadRow) {
	slices.SortFunc(rows, func(a, b unreadRow) int { return compareUnread(&a, &b) })
}

func compareUnread(a, b *unreadRow) int {
	x, y := &a.Failure, &b.Failure
	return cmp.Or(
		cmp.Compare(a.ArrID, b.ArrID), cmp.Compare(x.Code, y.Code), cmp.Compare(x.Reason, y.Reason),
		cmp.Compare(x.App, y.App), cmp.Compare(x.Version, y.Version), cmp.Compare(x.Current, y.Current),
		cmp.Compare(x.Detail, y.Detail), cmp.Compare(x.Cause, y.Cause), cmp.Compare(x.Status, y.Status),
		cmp.Compare(x.DeadlineMS, y.DeadlineMS), cmp.Compare(x.Failed, y.Failed), cmp.Compare(x.Kept, y.Kept),
		boolCompare(x.Transient, y.Transient),
	)
}

func boolCompare(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

type seadexObs struct {
	CatalogueFailures    int  `json:"catalogue_failures,omitempty"`
	LastFailed           bool `json:"last_failed,omitempty"`
	Unreachable          bool `json:"unreachable,omitempty"`
	UnreachableEscalated bool `json:"unreachable_escalated,omitempty"`
	Oversize             bool `json:"oversize,omitempty"`
	OversizeEscalated    bool `json:"oversize_escalated,omitempty"`
}

type anilistObs struct {
	DegradedStreak int  `json:"degraded_streak,omitempty"`
	PassDegraded   bool `json:"pass_degraded,omitempty"`
	PenaltyActive  bool `json:"penalty_active,omitempty"`
}

// indexerObs keeps each expected caller's state and the reads that decided
// it, and each pair's newest read, so the states and the read gap outlive
// the request records' retention.
type indexerObs struct {
	Callers   []callerObs `json:"callers,omitempty"`
	Pairs     []pairObs   `json:"pairs,omitempty"`
	Forgotten []forgotObs `json:"forgotten,omitempty"`
}

// forgotObs is a forgotten pair, kept while the request records still hold
// a read of it from At or before, which no longer counts.
type forgotObs struct {
	Class  string       `json:"class"`
	KeyID  uint64       `json:"key_id,omitempty"`
	At     store.Millis `json:"at"`
	EnvKey bool         `json:"env_key,omitempty"`
}

func (g *forgotObs) id() PairID { return PairID{Class: g.Class, KeyID: g.KeyID, EnvKey: g.EnvKey} }

func compareForgotten(a, b forgotObs) int {
	return cmp.Or(
		cmp.Compare(a.Class, b.Class), cmp.Compare(a.KeyID, b.KeyID),
		boolCompare(a.EnvKey, b.EnvKey), cmp.Compare(a.At, b.At),
	)
}

// pairObs is one (feed key, class) pair's newest qualifying read and its
// read-gap state at the observation.
type pairObs struct {
	Class    string       `json:"class"`
	State    State        `json:"state"`
	KeyID    uint64       `json:"key_id,omitempty"`
	LastRead store.Millis `json:"last_read"`
	EnvKey   bool         `json:"env_key,omitempty"`
}

func (p *pairObs) id() PairID { return PairID{Class: p.Class, KeyID: p.KeyID, EnvKey: p.EnvKey} }

func comparePairs(a, b pairObs) int {
	return cmp.Or(
		cmp.Compare(a.Class, b.Class), cmp.Compare(a.KeyID, b.KeyID),
		boolCompare(a.EnvKey, b.EnvKey), cmp.Compare(a.LastRead, b.LastRead), cmp.Compare(a.State, b.State),
	)
}

// callerObs is one expected caller, keyed by its arr and RecordedAt: a new
// recording starts over. Class, KeyID and EnvKey are the pair it reads as,
// which a forget matches. OKRead is the read that made it OK.
type callerObs struct {
	Arr        string       `json:"arr"`
	Class      string       `json:"class"`
	State      CallerState  `json:"state"`
	KeyID      uint64       `json:"key_id,omitempty"`
	RecordedAt store.Millis `json:"recorded_at"`
	FirstRead  store.Millis `json:"first_read,omitempty"`
	OKRead     store.Millis `json:"ok_read,omitempty"`
	LastRead   store.Millis `json:"last_read,omitempty"`
	EnvKey     bool         `json:"env_key,omitempty"`
}

func (c *callerObs) pair() PairID { return PairID{Class: c.Class, KeyID: c.KeyID, EnvKey: c.EnvKey} }

func compareCallers(a, b callerObs) int { //nolint:gocritic // slices.SortedFunc passes its comparator values
	return cmp.Or(
		cmp.Compare(a.Arr, b.Arr), cmp.Compare(a.RecordedAt, b.RecordedAt), cmp.Compare(a.Class, b.Class),
		cmp.Compare(a.KeyID, b.KeyID), boolCompare(a.EnvKey, b.EnvKey), cmp.Compare(a.State, b.State),
		cmp.Compare(a.FirstRead, b.FirstRead), cmp.Compare(a.OKRead, b.OKRead), cmp.Compare(a.LastRead, b.LastRead),
	)
}

type mappingObs struct {
	Refused bool `json:"refused,omitempty"`
}

type problemRow struct {
	Component string       `json:"component"`
	Arr       string       `json:"arr,omitempty"`
	Reason    string       `json:"reason,omitempty"`
	Condition string       `json:"condition,omitempty"`
	Worst     State        `json:"worst"`
	Failure   failureRow   `json:"failure,omitzero"`
	Started   store.Millis `json:"started"`
	Ended     store.Millis `json:"ended,omitempty"`
	Seq       uint64       `json:"seq"`
}

func (*problemRow) Canonicalize() {}
