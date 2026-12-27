package triage

import (
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The triage writes: a dismissal write and a seen mark are small, and
// concurrent dismissal writes share one commit.
var (
	OpDismissals = store.Op{Name: "triage.dismissals", Kind: store.KindAction, Batch: true}
	OpSeen       = store.Op{Name: "triage.seen", Kind: store.KindAction}
)

// Owner maps a dismissal's and an Undo of the seen mark's refusals to the
// error codes their routes answer; a mark itself refuses nothing.
var Owner = &httpwire.Owner{
	Name: "triage",
	Sentinels: map[string]error{
		"ErrNoCopy": ErrNoCopy, "ErrNothingToDismiss": ErrNothingToDismiss,
		"ErrFindingChanged": ErrFindingChanged, "ErrStaleVersion": ErrStaleVersion,
	},
	Codes: []httpwire.OwnerCode{
		{Err: ErrNoCopy, Code: "not_found"},
		{Err: ErrNothingToDismiss, Code: "nothing_to_dismiss"},
		{Err: ErrFindingChanged, Code: "finding_changed"},
		{Err: ErrStaleVersion, Code: "stale_version"},
	},
}
