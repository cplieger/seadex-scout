// Package wire holds the types and enums the HTTP API and the event stream
// send, which internal/wirespec registers for code generation. Store rows are
// not wire types: each read endpoint projects its rows onto these.
package wire

import (
	"reflect"
	"time"
)

// Version is bumped on any breaking wire change. A client compiled against
// another version stops writing and asks for a reload.
const Version = 1

// Envelope is the head of every full GET's answer; each answer type embeds it
// beside its data field. Seq is the change sequence's head the answer was read
// at, up to which a person can mark everything seen.
type Envelope struct {
	Build string   `json:"build"`
	Seq   StoreSeq `json:"seq"`
	Wire  SafeInt  `json:"wire"`
}

// NewEnvelope returns the envelope of an answer read at the change sequence's
// head seq by the build named build, at this package's [Version].
func NewEnvelope(seq uint64, build string) Envelope {
	return Envelope{Seq: FromStore[StoreSeq](seq), Wire: Version, Build: build}
}

// ArrFailure is one failed arr call's class with the fields that class
// carries; wirespec declares it a union on Code, so a field of another class
// is refused by the decoders. MayHaveRun is set only on a command's
// arr_status that may have reached the arr. Detail is the arr's own message, or
// the scheme and host a redirect leads to. Sentence says why the call failed in one
// fixed sentence for a person, absent for a failure that is not of the call itself.
// Until is when an arr_not_sent
// refusal ends, absent when the gate named no end.
type ArrFailure struct {
	Until      time.Time        `json:"until,omitzero"`
	Code       ArrFailureCode   `json:"code"`
	Reason     ArrFailureReason `json:"reason,omitzero"`
	App        string           `json:"app,omitzero"`
	Version    string           `json:"version,omitzero"`
	Current    string           `json:"current,omitzero"`
	Cause      UnreachableCause `json:"cause,omitzero"`
	Sentence   string           `json:"sentence,omitzero"`
	Detail     string           `json:"detail,omitzero"`
	DeadlineMS Millis           `json:"deadline_ms,omitzero"`
	Status     SafeInt          `json:"status,omitzero"`
	Failed     Count            `json:"failed,omitzero"`
	Kept       Count            `json:"kept,omitzero"`
	Transient  bool             `json:"transient,omitzero"`
	MayHaveRun bool             `json:"may_have_run,omitzero"`
}

// CallFailure is why the last call to a service failed: one fixed sentence for a person,
// beside the name of its cause where one is known.
type CallFailure struct {
	Cause    CallCause `json:"cause,omitzero"`
	Sentence string    `json:"sentence"`
}

// The members each ArrFailure class carries besides its code.
type (
	arrUnsupportedCase struct {
		Reason  ArrFailureReason `json:"reason,omitzero"`
		App     string           `json:"app,omitzero"`
		Version string           `json:"version,omitzero"`
		Current string           `json:"current,omitzero"`
	}
	arrUnauthorizedCase struct {
		Sentence string  `json:"sentence,omitzero"`
		Detail   string  `json:"detail,omitzero"`
		Status   SafeInt `json:"status,omitzero"`
	}
	arrStatusCase struct {
		Sentence   string  `json:"sentence,omitzero"`
		Detail     string  `json:"detail,omitzero"`
		Status     SafeInt `json:"status,omitzero"`
		Transient  bool    `json:"transient,omitzero"`
		MayHaveRun bool    `json:"may_have_run,omitzero"`
	}
	arrBadAnswerCase struct {
		Sentence string `json:"sentence,omitzero"`
	}
	arrTimeoutCase struct {
		Sentence   string `json:"sentence,omitzero"`
		DeadlineMS Millis `json:"deadline_ms,omitzero"`
	}
	arrUnreachableCase struct {
		Cause    UnreachableCause `json:"cause,omitzero"`
		Sentence string           `json:"sentence,omitzero"`
		Detail   string           `json:"detail,omitzero"`
	}
	arrEpisodesFailedCase struct {
		Failed Count `json:"failed,omitzero"`
		Kept   Count `json:"kept,omitzero"`
	}
	arrNotSentCase struct {
		Until  time.Time        `json:"until,omitzero"`
		Reason ArrFailureReason `json:"reason,omitzero"`
	}
)

// Cases names each ArrFailure class's members, keyed by code.
func (ArrFailure) Cases() (tag string, cases map[string]reflect.Type) {
	return "code", map[string]reflect.Type{
		string(ArrChanged):        reflect.TypeFor[struct{}](),
		string(ArrUnsupported):    reflect.TypeFor[arrUnsupportedCase](),
		string(ArrUnauthorized):   reflect.TypeFor[arrUnauthorizedCase](),
		string(ArrStatus):         reflect.TypeFor[arrStatusCase](),
		string(ArrBadAnswer):      reflect.TypeFor[arrBadAnswerCase](),
		string(ArrTimeout):        reflect.TypeFor[arrTimeoutCase](),
		string(ArrUnreachable):    reflect.TypeFor[arrUnreachableCase](),
		string(ArrEpisodesFailed): reflect.TypeFor[arrEpisodesFailedCase](),
		string(ArrNotSent):        reflect.TypeFor[arrNotSentCase](),
	}
}
