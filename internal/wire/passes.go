package wire

import "github.com/cplieger/go/jsonx"

// StartKind is a pass kind POST /api/v1/passes starts. An entry re-check has
// its own route, so entry is not one.
type StartKind string

// StartKind values.
const (
	StartTick       StartKind = "tick"
	StartReconcile  StartKind = "reconcile"
	StartReevaluate StartKind = "reevaluate"
)

// Values lists the StartKind members in wire order.
func (StartKind) Values() []string {
	return []string{string(StartTick), string(StartReconcile), string(StartReevaluate)}
}

// PassStart is POST /api/v1/passes's body.
type PassStart struct {
	Kind StartKind `json:"kind"`
}

// PassStarted answers a pass start or an entry re-check. PassID is the
// pass's run row id, the id an activity run row carries and
// DELETE /api/v1/passes/{id} takes. Position counts the requests ahead of it in
// the queue, 0 when it runs next.
type PassStarted struct {
	PassID   PassID `json:"pass_id"`
	Position Count  `json:"position"`
}

// PassID is a pass's run row id in a path.
type PassID int64

// Range bounds a PassID for the generated decoder and the server's binder:
// run row ids start at 1.
func (PassID) Range() (lo, hi int64) { return 1, jsonx.MaxSafeInteger }

// PassParams is DELETE /api/v1/passes/{id}'s path.
type PassParams struct {
	ID PassID `json:"id"`
}

// CancelState is what a cancel did to its pass.
type CancelState string

// CancelState values.
const (
	// CancelDropped: the request had not started; it finishes cancelled
	// without running.
	CancelDropped CancelState = "dropped"
	// CancelStopping: the pass was running; it stops at its next cancellation
	// check and publishes nothing.
	CancelStopping CancelState = "stopping"
)

// Values lists the CancelState members in wire order.
func (CancelState) Values() []string { return []string{string(CancelDropped), string(CancelStopping)} }

// PassCancelled answers DELETE /api/v1/passes/{id}. A repeat of the cancel
// answers the same state.
type PassCancelled struct {
	State  CancelState `json:"state"`
	PassID PassID      `json:"pass_id"`
}
