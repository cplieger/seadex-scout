package passes

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"github.com/cplieger/go/scheduler/v3/trigger"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Kind is what a pass does.
type Kind string

// The pass kinds a request can name.
const (
	// KindQuick is a quick check over SeaDex's recent-changes window.
	KindQuick Kind = "quick"
	// KindFull is a full check: the whole catalogue and every arr's list. It
	// covers every request queued before it started.
	KindFull Kind = "full"
	// KindReevaluate re-judges every copy.
	KindReevaluate Kind = "reevaluate"
	// KindEntry re-checks the entries a request's AniListIDs name. Only a
	// route starts one: the trigger socket refuses it.
	KindEntry Kind = "entry"
)

// onSocket reports whether the trigger socket runs k.
func (k Kind) onSocket() bool {
	switch k {
	case KindQuick, KindFull, KindReevaluate:
		return true
	default:
		return false
	}
}

// Source is who asked for a pass.
type Source string

// The sources a request records.
const (
	SourceTimer Source = "timer"
	SourceUI    Source = "ui"
	SourcePoll  Source = "poll"
)

// Request is one queued pass request. Its JSON form is the trigger socket's
// frame, {"kind": ...}; a decoded request has Source SourcePoll, and decoding
// refuses a kind the socket does not run. AniListIDs are a KindEntry
// request's entries, in ascending order once the executor holds it.
type Request struct {
	ref        *runRef
	Kind       Kind   `json:"kind"`
	Source     Source `json:"-"`
	AniListIDs []int  `json:"-"`
}

// UnmarshalJSON decodes a trigger socket frame.
func (r *Request) UnmarshalJSON(b []byte) error {
	var frame struct {
		Kind Kind `json:"kind"`
	}
	if err := json.Unmarshal(b, &frame); err != nil {
		return err
	}
	if !frame.Kind.onSocket() {
		return fmt.Errorf("unknown pass kind %q", frame.Kind)
	}
	*r = Request{Kind: frame.Kind, Source: SourcePoll, ref: &runRef{}}
	return nil
}

// runRef is a request's run, shared by every copy of the request: the
// trigger socket's accept callback and the executor each hold one.
// Executor.mu guards every field.
type runRef struct {
	queued  time.Time
	started time.Time
	phaseAt time.Time
	// ex is the executor running the request, set as its pass starts; nil
	// for a request no executor ran.
	ex        *Executor
	durations map[Phase]time.Duration
	pass      context.Context
	stop      context.CancelFunc
	// job is nil for a trigger socket request until dispatch takes it.
	job         *trigger.Job[Request]
	phase       Phase
	pipeline    Pipeline
	cancelledBy string
	step        Step
	id          uint64
	// cancelled: dropped while queued or held, or stopping while running.
	cancelled bool
	// answered: its job has its one result.
	answered   bool
	publishing bool
	dequeued   bool
	// stored: a publish committed its finish.
	stored bool
	// closed: the executor wrote, or failed to write, its finish.
	closed bool
}

// runs is the kind of check r is: a quick check can run a full one in its place,
// and is recorded as that.
func (r Request) runs() Kind {
	if r.ref != nil && r.ref.pipeline == PipelineFull {
		return KindFull
	}
	return r.Kind
}

// Follow names the pipeline whose steps the pass runs, so each phase it
// reaches gets its step and a phase in it its duration. A pass calls it
// once, before its first Reached. A request the executor did not run
// records nothing.
func (r Request) Follow(p Pipeline) {
	ref := r.ref
	if ref == nil || ref.ex == nil {
		return
	}
	ex := ref.ex
	ex.mu.Lock()
	ref.pipeline = p
	ref.step = p.step(ref.phase)
	ex.mu.Unlock()
	ex.changed()
}

// Reached records that the pass began phase: its phase and step move, and
// the phase it leaves has lasted since its own start. Once Cancel or a
// shutdown stopped the pass it records nothing, so the run keeps the phase
// the stop arrived in. A request the executor did not run records nothing.
func (r Request) Reached(phase Phase) {
	ref := r.ref
	if ref == nil || ref.ex == nil {
		return
	}
	ex := ref.ex
	ex.mu.Lock()
	stopped := ref.cancelled || ref.pass.Err() != nil
	if !stopped {
		ref.reach(phase, ex.clock.Now())
	}
	ex.mu.Unlock()
	if !stopped {
		ex.changed()
	}
}

// reach closes the open phase at now and opens phase. Only a phase of the
// followed pipeline is timed: the executor's queue and retry waits are no
// step's work. The caller holds Executor.mu.
func (ref *runRef) reach(phase Phase, now time.Time) {
	ref.closePhase(now)
	ref.phaseAt, ref.phase = now, phase
	ref.step = ref.pipeline.step(phase)
}

// closePhase adds the open phase's time up to now to its duration. The
// caller holds Executor.mu.
func (ref *runRef) closePhase(now time.Time) {
	if ref.step.N == 0 {
		return
	}
	if ref.durations == nil {
		ref.durations = map[Phase]time.Duration{}
	}
	ref.durations[ref.phase] += now.Sub(ref.phaseAt)
	ref.phaseAt = now
}

// Publishing begins the pass's publish step, which Cancel then refuses with
// ErrPassPublishing, and reaches PhasePublishing, one a shutdown overtook
// included. It reports false, and begins nothing, when Cancel stopped the
// pass first: the pass must then publish nothing, even on a detached
// context. A request the executor did not run may always publish.
func (r Request) Publishing() bool {
	ref := r.ref
	if ref == nil || ref.ex == nil {
		return true
	}
	ex := ref.ex
	ex.mu.Lock()
	ok := !ref.cancelled
	if ok {
		ref.publishing = true
		ref.reach(PhasePublishing, ex.clock.Now())
	}
	ex.mu.Unlock()
	if ok {
		ex.changed()
	}
	return ok
}

// FinishIn writes the run's finish inside tx, the publish's transaction,
// filling f.At and f.Durations; the executor then writes no finish of its
// own, and its deadline times move after tx commits. A request the executor
// did not run writes nothing.
func (r Request) FinishIn(tx *store.Tx, f *Finish) error {
	ref := r.ref
	if ref == nil || ref.ex == nil {
		return nil
	}
	ex := ref.ex
	ex.mu.Lock()
	ref.complete(f, ex.clock.Now())
	rec := ex.record(r, f)
	ex.mu.Unlock()
	l, err := ex.runs.Finish(tx, &rec)
	if err != nil {
		return err
	}
	if err := ex.finished(tx, &l, f); err != nil {
		return err
	}
	level, args := finishLine(&rec, true)
	tx.Line(level, "pass finished", args...)
	tx.AfterCommit(func() {
		ex.moved(&l, &rec)
		ex.mu.Lock()
		ref.stored = true
		ex.mu.Unlock()
	})
	return nil
}

// complete fills f's time, now when unset, and the phase durations, the
// open phase's to f.At. The caller holds Executor.mu.
func (ref *runRef) complete(f *Finish, now time.Time) {
	if f.At.IsZero() {
		f.At = now
	}
	ref.closePhase(f.At)
	if len(ref.durations) > 0 {
		f.Durations = maps.Clone(ref.durations)
	}
}
