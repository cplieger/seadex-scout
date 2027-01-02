package passes

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/go/core/slogx"
	"github.com/cplieger/go/scheduler/v3/trigger"
	"github.com/cplieger/seadex-scout/internal/store"
)

// QueueCapacity is how many requests may wait behind the running pass.
const QueueCapacity = 16

// cancelledReason is the result reason of a request cancelled while queued.
const cancelledReason = "cancelled"

// coveredReason is the run row reason of a request a full check covered.
const coveredReason = "covered"

// Outcome is one pass's result. OK means the pass finished, degraded or not;
// Reason names what went wrong or the caveat on an OK pass. Reevaluate asks
// for a re-evaluate after the pass: the executor queues one from the pass's
// source before it answers, unless a re-evaluate no full check covers is
// queued already. Missing is what it could not read.
type Outcome struct {
	Reason     string
	Missing    []Missing
	OK         bool
	Reevaluate bool
}

// Clock is the executor's time: every stamp its run rows store.
type Clock interface {
	Now() time.Time
}

// WallClock is the Clock of package time.
type WallClock struct{}

// Now is time.Now.
func (WallClock) Now() time.Time { return time.Now() }

// RunFunc runs one pass. It must return once ctx is done.
type RunFunc func(ctx context.Context, req Request) Outcome

// Ticket is an accepted request, whose one result it receives.
type Ticket struct {
	job *trigger.Job[Request]
}

// Result receives the request's one outcome.
func (t *Ticket) Result() <-chan trigger.Result {
	return t.job.Result()
}

// Executor runs one pass at a time from a bounded queue. It holds in memory
// the queued requests, the running pass's phase and step, the run id counter and runs_latest for Deadline, and
// writes a pass's run row when it starts and at its finish. A pass's outcome
// is its submitter's answer and never container health: an upstream that
// fails a pass is not a fault a restart fixes.
type Executor struct {
	// started is when the executor was made, or since when passes are held back no more.
	started  time.Time
	run      RunFunc
	queue    *trigger.Queue[Request]
	db       *store.Store
	runs     *Tables
	onFinish FinishHook
	progress func()
	beat     func()
	// onHold is called as passes begin or cease to be held back.
	onHold  func()
	fullDue func() (due, repeat bool)
	clock   Clock
	// notBegun tells of passes whose start could not be saved, and skipped of those of the timer
	// that did not run for it, once an hour each.
	notBegun, skipped *slogx.Limited

	// current is the running pass; its ref is nil while none runs.
	current Request
	latest  Latest
	// resumed is since when passes are held back no more, zero in a process that held none.
	resumed time.Time
	// pending are the requests queued and not yet dequeued, in queue order.
	pending []Request
	// lastID is the newest run id given out, seeded from the runs table.
	lastID uint64
	// unbegun says that the start of the last pass was not saved, and held that something which has
	// an alert of its own holds passes back.
	unbegun, held bool
	// mu guards started, every field from current to held and every runRef's fields.
	// No holder of mu waits on a store write, so a write's body may take it.
	mu sync.Mutex

	active atomic.Bool
}

// Option configures an Executor at NewExecutor.
type Option func(*Executor)

// WithClock sets the executor's clock, the wall clock by default.
func WithClock(c Clock) Option { return func(e *Executor) { e.clock = c } }

// WithProgress sets the hook called, outside the executor's lock, after each
// change of what Work answers: a request queued, dequeued or cancelled, a
// pass started or ended, and each phase mark and step.
func WithProgress(f func()) Option { return func(e *Executor) { e.progress = f } }

// WithBeat sets the hook called after each stored finish, the executor's
// health beat; a pass cut short never calls it.
func WithBeat(f func()) Option { return func(e *Executor) { e.beat = f } }

// WithHold sets the hook called, outside the executor's lock, as passes begin or cease to be held
// back by something with an alert of its own, which the deadline goes by.
func WithHold(f func()) Option { return func(e *Executor) { e.onHold = f } }

// CountAnew lets the deadline count from the executor's start on and not from a finish before it,
// for a process whose store could not be opened until now.
func CountAnew() Option { return func(e *Executor) { e.resumed = e.clock.Now() } }

// WithFullDue sets the rule by which a full check runs in place of a quick one, asked as the
// quick one's turn comes.
func WithFullDue(f func() (due, repeat bool)) Option {
	return func(e *Executor) { e.fullDue = f }
}

// NewExecutor builds an executor running each pass through run and writing
// its run rows to runs on db, with runs_latest and the last run id as db
// holds them. A read failure is logged and the executor starts as on a new
// file. Start it with Run.
func NewExecutor(run RunFunc, db *store.Store, runs *Tables, opts ...Option) *Executor {
	e := &Executor{
		run:     run,
		queue:   trigger.NewQueue[Request](QueueCapacity),
		db:      db,
		runs:    runs,
		clock:   WallClock{},
		fullDue: func() (due, repeat bool) { return false, false },

		notBegun: slogx.NewLimited(time.Hour, 1),
		skipped:  slogx.NewLimited(time.Hour, 2),
	}
	for _, o := range opts {
		o(e)
	}
	e.started = e.clock.Now()
	err := db.View(context.Background(), func(r *store.ReadTx) error {
		var err error
		if e.latest, err = runs.Latest(r); err != nil {
			return err
		}
		e.lastID, err = runs.lastID(r)
		return err
	})
	if err != nil {
		slog.Warn("scan.runs.unread", "detail", "the deadlines count from this start", "error", err)
	}
	return e
}

// FinishHook runs inside the transaction that stores a run's finish f,
// with l the runs_latest that transaction leaves; its error rolls the finish
// back. It may set f.Standing for the line, and nothing else of f.
type FinishHook func(tx *store.Tx, l *Latest, f *Finish) error

// OnFinish sets the hook every stored finish runs; call it before Run.
func (e *Executor) OnFinish(h FinishHook) { e.onFinish = h }

// finished runs the finish hook, if any.
func (e *Executor) finished(tx *store.Tx, l *Latest, f *Finish) error {
	if e.onFinish == nil {
		return nil
	}
	return e.onFinish(tx, l, f)
}

// changed calls the progress hook, if any. The caller does not hold e.mu.
func (e *Executor) changed() {
	if e.progress != nil {
		e.progress()
	}
}

// Running is the pass the executor runs: its run id, kind, the phase and
// step it reached, and when it started.
type Running struct {
	Started time.Time
	Kind    Kind
	Phase   Phase
	Step    Step
	ID      uint64
}

// Queued is a request waiting behind the running pass.
type Queued struct {
	Kind Kind
	ID   uint64
}

// Work is the executor's in-memory state: the running pass, nil while none
// runs, and the queued requests in queue order.
type Work struct {
	Running *Running
	Queued  []Queued
}

func runningOf(req *Request) *Running {
	ref := req.ref
	return &Running{Started: ref.started, Kind: req.Kind, Phase: ref.phase, Step: ref.step, ID: ref.id}
}

// Work answers what runs and what waits now.
func (e *Executor) Work() Work {
	e.mu.Lock()
	defer e.mu.Unlock()
	var w Work
	if ref := e.current.ref; ref != nil {
		w.Running = runningOf(&e.current)
	}
	for _, p := range e.pending {
		w.Queued = append(w.Queued, Queued{Kind: p.Kind, ID: p.ref.id})
	}
	return w
}

// Submit queues req, refusing at once with trigger.ErrFull or
// trigger.ErrClosed. An accepted request gets exactly one result.
func (e *Executor) Submit(req Request) (*Ticket, error) {
	req = e.fresh(req)
	job := trigger.NewJob(string(req.Source), req)
	e.mu.Lock()
	err := e.enqueue(job)
	e.mu.Unlock()
	if err != nil {
		return nil, err
	}
	e.changed()
	return &Ticket{job: job}, nil
}

// fresh is req as the executor holds it: a fresh run queued now, its ids
// sorted and unique.
func (e *Executor) fresh(req Request) Request {
	req.ref = &runRef{queued: e.clock.Now()}
	if req.AniListIDs != nil {
		req.AniListIDs = slices.Compact(slices.Sorted(slices.Values(req.AniListIDs)))
	}
	return req
}

// enqueue queues job, giving its request the next run id. The caller holds
// e.mu.
func (e *Executor) enqueue(job *trigger.Job[Request]) error {
	if err := e.queue.Submit(job); err != nil {
		return err
	}
	req := job.Payload
	req.ref.job = job
	e.assign(req.ref)
	e.pending = append(e.pending, req)
	return nil
}

// assign gives ref the next run id unless it has one. The caller holds e.mu.
func (e *Executor) assign(ref *runRef) {
	if ref.id == 0 {
		e.lastID++
		ref.id = e.lastID
	}
}

// track records a request the trigger socket queued, unless dispatch has
// already taken it.
func (e *Executor) track(req Request) {
	e.mu.Lock()
	ref := req.ref
	if !ref.dequeued {
		if ref.queued.IsZero() {
			ref.queued = e.clock.Now()
		}
		e.assign(ref)
		e.pending = append(e.pending, req)
	}
	e.mu.Unlock()
	e.changed()
}

// Started answers a route's start: ID is the pass's run id, and Position
// counts the requests queued ahead of it.
type Started struct {
	ID       uint64
	Position int
}

// Start queues req as a route asks. It refuses with ErrJobRunning while a
// request of req's kind, and for KindEntry of its AniList ids, or a full
// check, which covers every kind, is queued or running; a pass whose
// publish committed its finish no longer is. A queue refusing with trigger.ErrFull or trigger.ErrClosed
// refuses req too. A refused req never runs and writes nothing. Submit
// keeps no such refusal.
func (e *Executor) Start(req Request) (Started, error) {
	req = e.fresh(req)
	e.mu.Lock()
	if e.blocks(&req) {
		e.mu.Unlock()
		return Started{}, ErrJobRunning
	}
	err := e.enqueue(trigger.NewJob(string(req.Source), req))
	s := Started{ID: req.ref.id, Position: len(e.pending) - 1}
	e.mu.Unlock()
	if err != nil {
		return Started{}, err
	}
	e.changed()
	return s, nil
}

// blocks reports whether a queued or running request refuses req's start.
// The caller holds e.mu.
func (e *Executor) blocks(req *Request) bool {
	covers := func(p *Request) bool { return p.Kind == KindFull || sameRequest(p, req) }
	if ref := e.current.ref; ref != nil && !ref.stored && covers(&e.current) {
		return true
	}
	return slices.ContainsFunc(e.pending, func(p Request) bool { return covers(&p) })
}

// sameRequest reports whether a and b ask for the same pass: one kind and,
// for KindEntry, the same AniList ids.
func sameRequest(a, b *Request) bool {
	return a.Kind == b.Kind && slices.Equal(a.AniListIDs, b.AniListIDs)
}

// Cancel cancels pass id, its run id, for the actor ctx names, who the
// cancelled row records. A queued request finishes cancelled without
// running: stopping false. A running pass is stopped and finishes cancelled
// at the phase it reached: stopping true, and so for a repeat. A pass
// publishing refuses with ErrPassPublishing; any other id with
// ErrPassNotFound. Cancel never waits on the pass.
func (e *Executor) Cancel(ctx context.Context, id uint64) (stopping bool, err error) {
	by, _ := store.ActorOf(ctx)
	e.mu.Lock()
	if ref := e.current.ref; ref != nil && ref.id == id {
		defer e.mu.Unlock()
		if ref.publishing {
			return false, ErrPassPublishing
		}
		if !ref.cancelled {
			ref.cancelled, ref.cancelledBy = true, by
			ref.stop()
		}
		return true, nil
	}
	i := slices.IndexFunc(e.pending, func(p Request) bool { return p.ref.id == id })
	if i < 0 {
		e.mu.Unlock()
		return false, ErrPassNotFound
	}
	req := e.pending[i]
	e.pending = slices.Delete(e.pending, i, i+1)
	ref := req.ref
	ref.cancelled, ref.cancelledBy = true, by
	job := ref.job
	ref.answered = job != nil
	e.mu.Unlock()
	e.changed()
	e.finish(req, &Finish{Result: ResultCancelled})
	if job != nil {
		job.Finish(trigger.Result{Reason: cancelledReason})
	}
	return false, nil
}

// Close stops admission; Run then drains the queue and returns.
func (e *Executor) Close() {
	e.queue.Close()
}

// Serve answers trigger socket requests on ln until ctx is done, then closes
// ln and returns once every accepted request has its final event on the wire.
// An accepted request waits for its pass, so close the executor and let Run
// return before waiting on Serve.
func (e *Executor) Serve(ctx context.Context, ln net.Listener) error {
	srv := &trigger.Server[Request]{
		Queue: e.queue,
		OnAccepted: func(req Request) {
			slog.Info("poll.request.queued", "kind", req.Kind)
			e.track(req)
		},
		OnRejected: func(req Request, err error) {
			slog.Warn("poll.request.refused", "kind", req.Kind, "error", err)
		},
	}
	return srv.Serve(ctx, ln)
}

// LastCompletedFull is when the last full check that compared something
// finished; zero before the first.
func (e *Executor) LastCompletedFull() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.latest.CompletedFull
}

// Deadline is the time by which the next guaranteed pass on src's live cadence
// must have finished (deadline owns the rule). It counts from the later of the
// last finished pass (or full check), the end of the last hold and src's last
// change, so a change to a shorter cadence never finds the deadline already
// passed. A pass (or full check) that has never finished takes NewExecutor as
// that pass time, and the deadline is still the later of it and src's last
// change.
func (e *Executor) Deadline(src *CadenceSource) time.Time {
	e.mu.Lock()
	l := e.latest
	e.mu.Unlock()
	return e.DeadlineAt(&l, src)
}

// DeadlineAt is Deadline as it stands once runs_latest is l. It is zero, for none, while passes are
// held back by something that has an alert of its own, such as a full disk or data that is gone.
func (e *Executor) DeadlineAt(l *Latest, src *CadenceSource) time.Time {
	e.mu.Lock()
	started, resumed, held := e.started, e.resumed, e.held
	e.mu.Unlock()
	if held || e.db.Lost() {
		return time.Time{}
	}
	from := func(finished time.Time) time.Time {
		if finished = latest(finished, resumed); finished.IsZero() {
			return started
		}
		return finished
	}
	c, changed, _ := src.watch()
	return deadline(c, latest(from(l.Finished), changed), latest(from(l.Full), changed))
}

// Due is the deadline stored, as the store has it, at this moment: the store cannot have that passes
// are held back, nor since when they no longer are.
func (e *Executor) Due(stored time.Time, src *CadenceSource) time.Time {
	now := e.Deadline(src)
	if now.IsZero() {
		return now
	}
	return latest(stored, now)
}

// FullSince is last, the end of the last full check as the store has it, or the end of the last hold
// when that is later: from then on a full check counts as late.
func (e *Executor) FullSince(last time.Time) time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return latest(last, e.resumed)
}

// Overdue reports that no pass has finished by its deadline at now. A start counts it anew,
// since the server can have been off.
func (e *Executor) Overdue(src *CadenceSource, now time.Time) bool {
	e.mu.Lock()
	l := e.latest
	l.Finished, l.Full = latest(l.Finished, e.started), latest(l.Full, e.started)
	e.mu.Unlock()
	end := e.DeadlineAt(&l, src)
	return !end.IsZero() && now.After(end)
}

// Weigh looks whether what kept the last pass from beginning has an alert of its own by now, or has it
// no more, since the next pass can be far off.
func (e *Executor) Weigh(ctx context.Context) {
	e.mu.Lock()
	unbegun := e.unbegun
	e.mu.Unlock()
	if !unbegun {
		return
	}
	rings := e.rings(ctx)
	e.mu.Lock()
	moved := e.unbegun && e.hold(rings)
	e.mu.Unlock()
	e.moveHold(moved)
}

// rings reports that something which has an alert of its own can keep a pass from beginning.
func (e *Executor) rings(ctx context.Context) bool { return e.db.Lost() || e.db.SavesHeld(ctx) }

// hold notes whether passes are held back, and reports whether that is new. The deadline counts anew
// from the end of it. The caller holds e.mu, and then calls moveHold.
func (e *Executor) hold(is bool) (moved bool) {
	if e.held == is {
		return false
	}
	if e.held = is; !is {
		e.started = e.clock.Now()
		e.resumed = e.started
	}
	return true
}

func (e *Executor) moveHold(moved bool) {
	if moved && e.onHold != nil {
		e.onHold()
	}
}

// begun notes that the start of a pass is saved.
func (e *Executor) begun() {
	e.mu.Lock()
	e.unbegun = false
	moved := e.hold(false)
	e.mu.Unlock()
	e.moveHold(moved)
}

func latest(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// moved takes l as runs_latest and beats unless rec was cut short; only a finish's
// after-commit calls it, so neither the deadline nor the beat counts from a
// finish the store does not hold.
func (e *Executor) moved(l *Latest, rec *Record) {
	e.mu.Lock()
	e.latest = *l
	e.mu.Unlock()
	cut := rec.Started.IsZero() || rec.Result == ResultCancelled || rec.Result == ResultInterrupted
	if e.beat != nil && !cut {
		e.beat()
	}
}

// busy reports whether a pass is running or waiting.
func (e *Executor) busy() bool {
	return e.active.Load() || len(e.queue.Jobs()) > 0
}

// coverage is the last full check's answer to the requests that were queued
// when it started.
type coverage struct {
	out       trigger.Result
	remaining int
}

// Run executes queued requests in order until Close drains the queue. A
// request dequeued after ctx is done finishes with trigger.CancelledReason;
// the running pass sees ctx's cancellation itself.
func (e *Executor) Run(ctx context.Context) {
	var cover coverage
	for job := range e.queue.Jobs() {
		cover = e.dispatch(ctx, job, cover)
	}
}

// arm is what dispatch does with a dequeued request.
type arm uint8

const (
	armRun arm = iota
	// armAnswered: Cancel took it off the queue and answered its job.
	armAnswered
	// armCancelled: Cancel took it off the queue, its job unanswered.
	armCancelled
	armInterrupted
	armCovered
)

// dispatch answers one dequeued job and returns the coverage the jobs
// behind it get.
func (e *Executor) dispatch(ctx context.Context, job *trigger.Job[Request], cover coverage) coverage {
	req := job.Payload
	covered := cover.remaining > 0
	if covered {
		cover.remaining--
	} else if req.Kind == KindQuick {
		if due, repeat := e.fullDue(); due {
			req.Kind, req.Repeat = KindFull, repeat // not in job, which its submitter may still read
		}
	}
	pass, stop := context.WithCancel(ctx)
	defer stop()
	a := e.claim(pass, stop, req, covered)
	e.changed()
	switch {
	case a == armAnswered:
	case a == armCancelled:
		job.Finish(trigger.Result{Reason: cancelledReason})
	case a == armInterrupted:
		e.finish(req, &Finish{Result: ResultInterrupted})
		job.Finish(trigger.Result{Reason: trigger.CancelledReason})
	case a == armCovered:
		e.finish(req, &Finish{Result: ResultSkipped, Reasons: []string{coveredReason}})
		job.Finish(cover.out)
	case req.Kind == KindFull:
		// Every job in the channel now was queued before this full check
		// started, so its result answers them too, unless a save overtook
		// it and it published nothing, or it did not run.
		waiting := len(e.queue.Jobs())
		out := e.runOne(ctx, job, req)
		cover = coverage{}
		if !out.reevaluate && !out.notRun {
			cover = coverage{remaining: waiting, out: trigger.Result{
				OK:     out.OK,
				Reason: "covered by the full check at " + out.started.Format("15:04"),
			}}
		}
		job.Finish(out.Result)
	default:
		job.Finish(e.runOne(ctx, job, req).Result)
	}
	return cover
}

// claim takes req off the queue and decides under e.mu what dispatch does
// with it; armRun makes it the running pass on pass, which stop cancels. pass
// is done here only when the executor's context is.
func (e *Executor) claim(pass context.Context, stop context.CancelFunc, req Request, covered bool) arm {
	ref := req.ref
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pending = slices.DeleteFunc(e.pending, func(p Request) bool { return p.ref == ref })
	ref.dequeued = true
	if ref.queued.IsZero() {
		ref.queued = e.clock.Now()
	}
	e.assign(ref)
	switch {
	case ref.cancelled && ref.answered:
		return armAnswered
	case ref.cancelled:
		ref.answered = true
		return armCancelled
	case pass.Err() != nil:
		return armInterrupted
	case covered:
		return armCovered
	}
	now := e.clock.Now()
	ref.ex, ref.pass, ref.stop = e, pass, stop
	ref.started, ref.phaseAt, ref.phase = now, now, PhaseStarted
	e.current = req
	return armRun
}

type ranOutcome struct {
	started time.Time
	trigger.Result
	// reevaluate: the pass finished asking for a re-evaluate.
	reevaluate bool
	// notRun: nothing ran.
	notRun bool
}

// runOne runs req, the running pass of job, writing its start row first, and
// finishes its run row. A pass shutdown or Cancel cut short did not finish,
// whatever it returned: it answers trigger.CancelledReason or cancelledReason, its row ends
// interrupted or cancelled and it moves no deadline. A pass whose publish
// stored its finish answers its own outcome.
func (e *Executor) runOne(ctx context.Context, job *trigger.Job[Request], req Request) ranOutcome {
	e.active.Store(true)
	defer e.active.Store(false)
	ref := req.ref
	job.Start()
	ran := time.Now()
	e.mu.Lock()
	rec, pass := e.record(req, nil), ref.pass
	e.mu.Unlock()
	if e.db.Lost() { // a check of nothing would look as if all were well, and begin the feed anew
		return e.notRun(ctx, req, rec.Started, LostStore)
	}
	err := e.write(rec.ID, OpRunStart, func(tx *store.Tx) error { return e.runs.Begin(tx, &rec) })
	if errors.Is(err, store.ErrStopping) && (ctx.Err() != nil || !e.rings(ctx)) {
		// The process is exiting after an unknown commit: the pass would fetch
		// only to have its publish refused, so it ends as a shutdown ends it. One that
		// waits with its exit for the key file holds its passes back below.
		e.ended(ctx, req)
		e.changed()
		e.finish(req, &Finish{At: e.clock.Now(), Result: ResultInterrupted})
		return ranOutcome{started: rec.Started, Reason: trigger.CancelledReason}
	}
	if err != nil {
		if !store.NoSaves(err) {
			e.notBegun.Log(ctx, slog.Default(), slog.LevelWarn, "", "scan.pass.not_begun", "detail", "no check begins while its start cannot be saved", "kind", req.Kind, "error", err)
		}
		return e.notRun(ctx, req, rec.Started, NotSaving)
	}
	e.begun()
	out := guarded(req.Kind, func() Outcome { return e.run(runContext(pass, rec.ID), req) })
	finished, took := e.clock.Now(), time.Since(ran)
	end := e.ended(ctx, req)
	e.changed()
	switch end {
	case endInterrupted:
		out = Outcome{Reason: trigger.CancelledReason}
		e.finish(req, &Finish{At: finished, Result: ResultInterrupted})
	case endCancelled:
		out = Outcome{Reason: cancelledReason}
		e.finish(req, &Finish{At: finished, Result: ResultCancelled})
	case endFinished:
		e.finish(req, finishOf(out, finished))
		if out.Reevaluate {
			e.QueueReevaluate(req.Source)
		}
	}
	return ranOutcome{started: rec.Started, OK: out.OK, Reason: out.Reason, Duration: took, reevaluate: end == endFinished && out.Reevaluate}
}

// Why a pass that was asked for did not run: the store takes no saves, or it is in the place of
// one that is gone and nobody has chosen yet how to go on.
const (
	NotSaving = "store_not_saving"
	LostStore = "store_lost"
)

// notRun ends req, whose pass would be for nothing. Where what keeps it from running has an alert of
// its own, its line is the sign of life that alerts/logql.yaml reads, and no deadline runs. Else there
// is neither line nor beat, and the deadline runs on, so that the alerts on the silence ring for it.
func (e *Executor) notRun(ctx context.Context, req Request, started time.Time, why string) ranOutcome {
	e.ended(ctx, req)
	rings := e.rings(ctx)
	e.mu.Lock()
	req.ref.closed = true
	e.unbegun = true
	moved := e.hold(rings)
	rec := e.record(req, &Finish{At: e.clock.Now(), Result: ResultSkipped, Reasons: []string{why}})
	e.mu.Unlock()
	e.moveHold(moved)
	if rings {
		if level, args := finishLine(&rec, false); req.Source == SourceTimer { // which asks again each minute
			e.skipped.Log(ctx, slog.Default(), level, why, "scan.pass.finished", args...)
		} else {
			slog.Log(ctx, level, "scan.pass.finished", args...)
		}
		if e.beat != nil {
			e.beat()
		}
	}
	e.changed()
	return ranOutcome{started: started, notRun: true, Reason: why}
}

// QueueReevaluate queues a re-evaluate from source unless one is queued.
func (e *Executor) QueueReevaluate(source Source) {
	req := e.fresh(Request{Kind: KindReevaluate, Source: source})
	e.mu.Lock()
	queued := slices.ContainsFunc(e.pending, func(p Request) bool { return p.Kind == KindReevaluate })
	var err error
	if !queued {
		err = e.enqueue(trigger.NewJob(string(source), req))
	}
	e.mu.Unlock()
	switch {
	case err != nil && !errors.Is(err, trigger.ErrClosed):
		slog.Warn("scan.pass.unqueued", "kind", KindReevaluate, "error", err)
	case err == nil && !queued:
		e.changed()
	}
}

// ending is how runOne ends a pass that returned.
type ending uint8

const (
	endFinished ending = iota
	endInterrupted
	endCancelled
)

// ended decides under e.mu how runOne ends req's pass and ends it as the
// running pass, so a cancel after it answers from that end.
func (e *Executor) ended(ctx context.Context, req Request) ending {
	ref := req.ref
	e.mu.Lock()
	defer e.mu.Unlock()
	e.current = Request{}
	switch {
	case ref.cancelled && !ref.stored:
		return endCancelled
	case ctx.Err() != nil && !ref.stored:
		return endInterrupted
	}
	return endFinished
}

func finishOf(out Outcome, at time.Time) *Finish {
	f := &Finish{At: at, Result: resultOf(out), Missing: out.Missing}
	if out.Reason != "" {
		f.Reasons = []string{out.Reason}
	}
	return f
}

func resultOf(out Outcome) Result {
	switch {
	case !out.OK:
		return ResultFailed
	case out.Reason != "":
		return ResultDegraded
	default:
		return ResultOK
	}
}

// guarded runs a pass of kind, turning a panic into a
// failed outcome so one bad pass cannot stop the daemon. The line carries the
// panic's type and frames (slogx.PanicAttrs), never its value.
func guarded(kind Kind, run func() Outcome) (out Outcome) {
	defer func() {
		if v := recover(); v != nil {
			slog.LogAttrs(context.Background(), slog.LevelError, "scan.pass.panicked",
				append([]slog.Attr{slog.Any("kind", kind)}, slogx.PanicAttrs(v)...)...)
			out = Outcome{Reason: "panic"}
		}
	}()
	return run()
}

// runContext is ctx naming scout as the actor of its writes, whatever
// triggered the pass, and run as the run they belong to.
func runContext(ctx context.Context, run uint64) context.Context {
	return store.WithRun(store.WithActor(ctx, store.ActorScout), run)
}

// write runs fn as one write of run's row, on no request's context, so a
// pass shutdown interrupted still ends with its row.
func (e *Executor) write(run uint64, op store.Op, fn func(tx *store.Tx) error) error {
	return e.db.Write(runContext(context.Background(), run), op, fn)
}

// record is req's run row as it stands, finishing with f unless f is nil.
// The caller holds the executor's mu.
func (*Executor) record(req Request, f *Finish) Record {
	ref := req.ref
	rec := Record{
		Queued: ref.queued, Started: ref.started, Kind: req.Kind, Trigger: req.Source,
		Phase: ref.phase, Step: ref.step, ID: ref.id, Repeat: req.Repeat,
	}
	if rec.Phase == "" {
		rec.Phase = PhaseQueued
	}
	if f != nil {
		rec.Finish = *f
		if f.Result == ResultCancelled {
			rec.CancelledBy = ref.cancelledBy
		}
	}
	return rec
}

// finish writes req's finish in its own transaction unless the publish
// stored it or another finish of req ran, and logs the scan.pass.finished line
// after the commit, or with stored=false when the finish could not be
// stored.
func (e *Executor) finish(req Request, f *Finish) {
	ref := req.ref
	e.mu.Lock()
	if ref.stored || ref.closed {
		e.mu.Unlock()
		return
	}
	ref.closed = true
	ref.complete(f, e.clock.Now())
	rec := e.record(req, f)
	e.mu.Unlock()
	err := e.write(rec.ID, OpRunFinish, func(tx *store.Tx) error {
		l, err := e.runs.Finish(tx, &rec)
		if err != nil {
			return err
		}
		if err := e.finished(tx, &l, &rec.Finish); err != nil {
			return err
		}
		level, args := finishLine(&rec, true)
		tx.Log().Log(context.Background(), level, "scan.pass.finished", args...)
		tx.AfterCommit(func() { e.moved(&l, &rec) })
		return nil
	})
	if err != nil {
		ctx := runContext(context.Background(), rec.ID)
		level, args := finishLine(&rec, false)
		slog.Log(ctx, level, "scan.pass.finished", append(append(store.LineAttrs(ctx), args...), "error", err)...)
	}
}

// finishLine is the scan.pass.finished line's level and fields. A degraded pass
// is INFO: its problem's line already carries the WARN or ERROR. A
// request that never started has no duration, and a pass that compared
// nothing has no counts of its own, only what there is to do in all.
func finishLine(rec *Record, stored bool) (level slog.Level, args []any) {
	level = slog.LevelInfo
	switch rec.Result {
	case ResultInterrupted:
		level = slog.LevelWarn
	case ResultFailed:
		level = slog.LevelError
	case ResultOK, ResultDegraded, ResultCancelled, ResultSkipped:
	}
	args = []any{"kind", rec.Kind, "trigger", rec.Trigger, "outcome", rec.Result}
	if len(rec.Reasons) > 0 {
		args = append(args, "reasons", rec.Reasons)
	}
	if !rec.Started.IsZero() {
		args = append(args, "duration_ms", rec.At.Sub(rec.Started).Milliseconds())
	}
	if len(rec.Skipped) > 0 {
		arrs := make([]string, len(rec.Skipped))
		for i := range rec.Skipped {
			arrs[i] = rec.Skipped[i].Arr
		}
		args = append(args, "skipped_arrs", arrs)
	}
	if rec.Compared {
		c := rec.Counts
		failed := rec.Stood
		for _, n := range rec.Partial {
			failed += n
		}
		args = append(args, "judged", c.Judged, "changed", c.Changed, "states", c.States,
			"items", c.Items, "failed_items", failed, "specials", c.Specials, "removed", c.Removed)
	}
	if s := rec.Standing; s != nil {
		args = append(args, "findings", s.Findings, "upgrades", s.Upgrades, "optional_upgrades", s.OptionalUpgrades, "manual_review", s.ManualReview)
	}
	return level, append(args, "stored", stored)
}
