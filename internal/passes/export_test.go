package passes

import "time"

// Phases is every phase a run row can name, in the order of a pass.
func Phases() []Phase { return allPhases }

// Phases is p's steps in order.
func (p Pipeline) Phases() []Phase { return pipelinePhases[p] }

// RunID is the run id of tk's request.
func RunID(tk *Ticket) uint64 { return tk.job.Payload.ref.id }

// LastFinished is when the last pass not cut short finished, as e holds it.
func (e *Executor) LastFinished() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.latest.Finished
}

// LastFullFinished is when the last full check not cut short finished,
// whatever its outcome, as runs_latest holds it; zero before the first.
func (e *Executor) LastFullFinished() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.latest.Full
}
