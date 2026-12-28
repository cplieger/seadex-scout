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
	if len(o.Arr.Unread) == 0 {
		o.Arr.Unread = nil
		return
	}
	sortUnread(o.Arr.Unread)
}

// sameFacts reports whether o and p hold the same facts, their times aside.
func (o *observationRow) sameFacts(p *observationRow) bool {
	return o.Scout == p.Scout && o.Arr.equal(&p.Arr) && o.SeaDex == p.SeaDex &&
		o.AniList == p.AniList && o.Mapping == p.Mapping &&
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
