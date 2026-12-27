// Package wire holds the types and enums the HTTP API and the event stream
// send, which internal/wirespec registers for code generation. Store rows are
// not wire types: each read endpoint projects its rows onto these.
package wire

import (
	"encoding/hex"
	"reflect"
	"time"
)

// Version is bumped on any breaking wire change. A client compiled against
// another version stops writing and asks for a reload.
const Version = 1

// Position is the store state a full GET read from: the store's epoch, its
// revision and the change sequence's head, all from one read transaction.
type Position struct {
	Epoch [16]byte
	Rev   uint64
	Seq   uint64
}

// Envelope is the head of every full GET's answer; each answer type embeds it
// beside its data field.
type Envelope struct {
	StoreEpoch string   `json:"store_epoch"`
	Build      string   `json:"build"`
	Rev        StoreSeq `json:"rev"`
	Seq        StoreSeq `json:"seq"`
	Wire       SafeInt  `json:"wire"`
}

// NewEnvelope returns the envelope of an answer read at p by the build named
// build, at this package's [Version].
func NewEnvelope(p Position, build string) Envelope {
	return Envelope{StoreEpoch: StoreEpoch(p.Epoch), Rev: FromStore[StoreSeq](p.Rev), Seq: FromStore[StoreSeq](p.Seq), Wire: Version, Build: build}
}

// StoreEpoch is epoch as the wire carries it, lower-case hex, as a changed
// frame names it.
func StoreEpoch(epoch [16]byte) string { return hex.EncodeToString(epoch[:]) }

// ArrFailure is one failed arr call's class with the fields that class
// carries; wirespec declares it a union on Code, so a field of another class
// is refused by the decoders. MayHaveRun is set only on a command's
// arr_status that may have reached the arr. Until is when an arr_not_sent
// refusal ends, absent when the gate named no end.
type ArrFailure struct {
	Until      time.Time        `json:"until,omitzero"`
	Code       ArrFailureCode   `json:"code"`
	Reason     ArrFailureReason `json:"reason,omitzero"`
	App        string           `json:"app,omitzero"`
	Version    string           `json:"version,omitzero"`
	Current    string           `json:"current,omitzero"`
	Cause      UnreachableCause `json:"cause,omitzero"`
	Detail     string           `json:"detail,omitzero"`
	DeadlineMS Millis           `json:"deadline_ms,omitzero"`
	Status     SafeInt          `json:"status,omitzero"`
	Failed     Count            `json:"failed,omitzero"`
	Kept       Count            `json:"kept,omitzero"`
	Transient  bool             `json:"transient,omitzero"`
	MayHaveRun bool             `json:"may_have_run,omitzero"`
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
		Detail string  `json:"detail,omitzero"`
		Status SafeInt `json:"status,omitzero"`
	}
	arrStatusCase struct {
		Detail     string  `json:"detail,omitzero"`
		Status     SafeInt `json:"status,omitzero"`
		Transient  bool    `json:"transient,omitzero"`
		MayHaveRun bool    `json:"may_have_run,omitzero"`
	}
	arrTimeoutCase struct {
		DeadlineMS Millis `json:"deadline_ms,omitzero"`
	}
	arrUnreachableCase struct {
		Cause UnreachableCause `json:"cause,omitzero"`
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
		string(ArrBadAnswer):      reflect.TypeFor[struct{}](),
		string(ArrTimeout):        reflect.TypeFor[arrTimeoutCase](),
		string(ArrUnreachable):    reflect.TypeFor[arrUnreachableCase](),
		string(ArrEpisodesFailed): reflect.TypeFor[arrEpisodesFailedCase](),
		string(ArrNotSent):        reflect.TypeFor[arrNotSentCase](),
	}
}

// Changed is the data of the stream's one event, changed. Rev is absent only
// on a frame of an in-memory kind, store_health, run_progress or gate_state,
// which follows no commit.
type Changed struct {
	StoreEpoch string       `json:"store_epoch"`
	Kinds      []ChangeKind `json:"kinds"`
	Rev        StoreSeq     `json:"rev,omitzero"`
}
