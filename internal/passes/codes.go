package passes

import (
	"errors"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/scheduler/v3/trigger"
)

// Errors a route over the executor answers.
var (
	// ErrPassNotFound: no queued or running pass has the id.
	ErrPassNotFound = errors.New("passes: no queued or running pass has that id")
	// ErrPassPublishing: the pass is in its publish step, which a cancel does
	// not stop.
	ErrPassPublishing = errors.New("passes: the pass is publishing")
	// ErrJobRunning: the pass a start asks for (for an entry re-check, of
	// the same AniList ids), or a full check, is queued or running.
	ErrJobRunning = errors.New("passes: that pass is already running or waiting")
	// ErrQueueFull is the queue's refusal of a request past its depth.
	ErrQueueFull = trigger.ErrFull
	// ErrQueueClosed is the queue's refusal once the daemon stops.
	ErrQueueClosed = trigger.ErrClosed
)

// Owner maps the executor's refusals to the error codes a route answers. A
// closed queue answers as a full one: both clear once the daemon can take
// the request again.
var Owner = &httpwire.Owner{
	Name: "passes",
	Sentinels: map[string]error{
		"ErrPassNotFound": ErrPassNotFound, "ErrPassPublishing": ErrPassPublishing, "ErrJobRunning": ErrJobRunning,
		"ErrQueueFull": ErrQueueFull, "ErrQueueClosed": ErrQueueClosed,
	},
	Codes: []httpwire.OwnerCode{
		{Err: ErrQueueFull, Code: "queue_full"},
		{Err: ErrQueueClosed, Code: "queue_full"},
		{Err: ErrJobRunning, Code: "job_running"},
		{Err: ErrPassNotFound, Code: "pass_not_found"},
		{Err: ErrPassPublishing, Code: "pass_publishing"},
	},
}
