package passes

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/store"
)

// OpRunStart is the op of a run row's start write.
var OpRunStart = store.Op{Name: "runs.start", Kind: store.KindProgress}

// OpRunFinish is the op of a finish the publish did not carry.
var OpRunFinish = store.Op{Name: "runs.finish", Kind: store.KindProgress}

// Result is how a run ended; the empty Result is a run not yet finished.
type Result string

// The run results.
const (
	ResultOK          Result = "ok"
	ResultDegraded    Result = "degraded"
	ResultFailed      Result = "failed"
	ResultCancelled   Result = "cancelled"
	ResultSkipped     Result = "skipped"
	ResultInterrupted Result = "interrupted"
)

// moves reports whether a finish with r moves runs_latest. A cancelled or
// interrupted pass did not finish its work, so a deadline keeps counting
// from the pass before it.
func (r Result) moves() bool {
	return r != ResultCancelled && r != ResultInterrupted
}

// completed reports whether a full check ending r is a completed one.
func (r Result) completed() bool { return r == ResultOK || r == ResultDegraded }

// ReasonStoreCorrupt fails a run whose publish met a row that does not
// decode.
const ReasonStoreCorrupt = "store-corrupt"

// ReasonSettingsChanged skips a pass whose publish found a settings save
// committed since the pass read its policy: it published nothing, and the
// executor queues a re-evaluate.
const ReasonSettingsChanged = "settings-changed"

// Phase is how far a run got. The executor names PhaseQueued for a request
// that never started and PhaseStarted; a pass names its own phases after
// those, and reaches PhasePublishing through
// Request.Publishing as its publish begins.
type Phase string

// The executor's phases.
const (
	PhaseQueued  Phase = "queued"
	PhaseStarted Phase = "started"
	// PhasePublishing is a pass's publish step, which Cancel does not stop.
	PhasePublishing Phase = "publishing"
)

// Skip is one arr a full check skipped; Failure is set for a failed walk.
type Skip struct {
	Arr     string
	Reason  string
	Failure arrwalk.ArrFailure
}

// Counts are a run's counts of what it judged and changed.
type Counts struct {
	Judged   int
	Changed  int
	States   int
	Findings int
	Items    int
	Specials int
	Removed  int
}

// FeedCounts are the feed counts of a publish that built or advanced the
// feed; the zero value is a run that did neither.
type FeedCounts struct {
	PerTracker map[string]int
	New        int
	HeldAB     int
}

// Finish is a run's end. Reasons are most severe first; CancelledBy is the
// actor who cancelled a cancelled run.
type Finish struct {
	At          time.Time
	FetchAt     time.Time
	Partial     map[string]int
	Durations   map[Phase]time.Duration
	Result      Result
	Class       string
	CancelledBy string
	Reasons     []string
	Skipped     []Skip
	Feed        FeedCounts
	Counts      Counts
	Compared    bool
	Baseline    bool
}

// Record is one stored run. Finish.At is zero while the run is open;
// Skipped is in arr order.
type Record struct {
	Queued  time.Time
	Started time.Time
	Kind    Kind
	Trigger Source
	Phase   Phase
	Finish
	Step Step
	ID   uint64
	Seq  uint64
}

// Latest is runs_latest: the last finished pass of any kind, the last
// finished full check whatever its result, and the last completed (ok or
// degraded) full check.
type Latest struct {
	Finished         time.Time
	Full             time.Time
	CompletedFull    time.Time
	FinishedRun      uint64
	FullRun          uint64
	CompletedFullRun uint64
}

var latestKinds = []Kind{KindQuick, KindFull, KindReevaluate, KindEntry}

// Tables are the runs namespace's tables, defined by Declare.
type Tables struct {
	runs       *bolttable.Table[uint64, runRow]
	latest     *bolttable.Table[[]byte, latestRow]
	byFinished *bolttable.Index[uint64, runRow]
	bySeq      *bolttable.Index[uint64, runRow]

	// now is the daemon's clock, which stamps CloseInterrupted's finishes.
	now func() time.Time
	// redact is the arr text rule a skipped arr's failure goes through.
	redact arrwalk.Redact
}

// Declare defines the runs tables on s; now is the daemon's clock, which
// stamps the finishes CloseInterrupted writes, and redact the arr text rule
// every stored failure goes through.
func Declare(s *store.Schema, now func() time.Time, redact arrwalk.Redact) (*Tables, error) {
	if redact == nil {
		return nil, errors.New("passes: nil arr text rule")
	}
	t := &Tables{now: now, redact: redact}
	var err error
	if t.runs, err = store.Define[uint64, runRow](s, store.Runs, bolttable.Uint64Key{}, 2); err != nil {
		return nil, err
	}
	if t.latest, err = store.Define[[]byte, latestRow](s, store.RunsLatest, bolttable.BytesKey{}, 2); err != nil {
		return nil, err
	}
	if t.byFinished, err = bolttable.DefineIndex(t.runs, "runs.by_finished", bolttable.IndexOptions{Version: 1}, finishedEntries); err != nil {
		return nil, err
	}
	if t.bySeq, err = bolttable.DefineIndex(t.runs, "runs.by_seq", bolttable.IndexOptions{Unique: true, Version: 1}, seqEntries); err != nil {
		return nil, err
	}
	return t, nil
}

func finishedEntries(_ uint64, v *runRow) []bolttable.Entry {
	if v.Finished == 0 {
		return nil
	}
	return []bolttable.Entry{{Key: be64(uint64(v.Finished))}} //nolint:gosec // a stored time is after the epoch
}

func seqEntries(id uint64, v *runRow) []bolttable.Entry {
	if v.Finished == 0 {
		return nil
	}
	return []bolttable.Entry{{Key: store.SeqKey(store.SeqPos{Seq: v.Seq, ID: id})}}
}

// errMissingRun is a by_seq entry naming no runs.runs row. Its text carries
// bolttable's ": table <name>," shape, which store.View reads to mark
// runs.runs corrupt (store corruptTable).
var errMissingRun = fmt.Errorf("%w: table %s.%s, an index entry names no row", bolttable.ErrCorrupt, store.Runs.Namespace.Name, store.Runs.Name)

// BySeq calls fn for each finished run in rg, a store.SeqRange, in its
// order, until fn returns false. An index entry whose row is gone fails
// the scan with bolttable.ErrCorrupt naming runs.runs.
func (t *Tables) BySeq(r *bolttable.ReadTx, rg *bolttable.Range, fn func(*Record) (bool, error)) error {
	return t.bySeq.Scan(r, *rg, func(_ []byte, id uint64, _ []byte) (bool, error) {
		rec, found, err := t.Run(r, id)
		if err != nil {
			return false, err
		}
		if !found {
			return false, errMissingRun
		}
		return fn(&rec)
	})
}

func be64(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }

// lastID is the highest run id runs holds, 0 for none. An id given to a
// request still queued when the process was killed hard wrote no row, so the
// next boot may hand it out again.
func (t *Tables) lastID(r *bolttable.ReadTx) (uint64, error) {
	var last uint64
	err := t.runs.Scan(r, bolttable.Range{Reverse: true}, func(id uint64, _ *runRow) (bool, error) {
		last = id
		return false, nil
	})
	return last, err
}

// Begin writes rec's row open, as its pass starts; rec's finish is not
// written. It refuses an id that already has a row.
func (t *Tables) Begin(tx *store.Tx, rec *Record) error {
	_, found, err := t.runs.Get(tx.Read(), rec.ID)
	if err != nil {
		return err
	}
	if found {
		return fmt.Errorf("passes: run %d already has a row", rec.ID)
	}
	open := *rec
	open.Finish = Finish{}
	row := rowOf(&open, t.redact)
	return t.runs.Put(tx.Tx, rec.ID, &row)
}

// errFinished refuses a write to a run that already has its finish.
var errFinished = errors.New("passes: the run is already finished")

// Finish writes rec's row with its finish, stamped with tx's seq, and moves
// runs_latest in the same transaction when the run started and its result
// is neither cancelled nor interrupted: a request that never started
// (covered, or cancelled while queued) did no work. It returns runs_latest
// as tx leaves it; the caller publishes that value only after tx commits.
// It refuses a run already finished.
func (t *Tables) Finish(tx *store.Tx, rec *Record) (Latest, error) {
	seq, err := tx.Seq()
	if err != nil {
		return Latest{}, err
	}
	old, found, err := t.runs.Get(tx.Read(), rec.ID)
	if err != nil {
		return Latest{}, err
	}
	if found && old.Finished != 0 {
		return Latest{}, fmt.Errorf("%w: run %d", errFinished, rec.ID)
	}
	row := rowOf(rec, t.redact)
	row.Seq = seq
	if err := t.runs.Put(tx.Tx, rec.ID, &row); err != nil {
		return Latest{}, err
	}
	if rec.movesLatest() {
		if err := t.moveLatest(tx, rec.Kind, rec.ID, &rec.Finish); err != nil {
			return Latest{}, err
		}
	}
	return t.Latest(tx.Read())
}

// movesLatest reports whether rec's finish moves runs_latest: a pass that
// started and did not end cut short.
func (rec *Record) movesLatest() bool {
	return !rec.Started.IsZero() && rec.Result.moves()
}

// rowOf is rec as runs keeps it, each arr failure's text through redact;
// its seq is the finishing write's.
func rowOf(rec *Record, redact arrwalk.Redact) runRow {
	row := runRow{
		Kind: string(rec.Kind), Trigger: string(rec.Trigger), Phase: string(rec.Phase),
		Queued: store.MillisOf(rec.Queued), Started: millisOrZero(rec.Started), Step: rec.Step.N, Steps: rec.Step.Of,
	}
	finishRow(&row, &rec.Finish, redact)
	return row
}

func finishRow(row *runRow, f *Finish, redact arrwalk.Redact) {
	row.Finished, row.Result, row.Class, row.CancelledBy = millisOrZero(f.At), string(f.Result), f.Class, f.CancelledBy
	for i, r := range f.Reasons {
		if row.Reasons == nil {
			row.Reasons = map[string]int{}
		}
		row.Reasons[r] = i
	}
	for i := range f.Skipped {
		s := &f.Skipped[i]
		if row.Skipped == nil {
			row.Skipped = map[string]skipRow{}
		}
		row.Skipped[s.Arr] = skipRow{Reason: s.Reason, Failure: failureRowOf(&s.Failure, redact)}
	}
	row.Partial = nonEmpty(f.Partial)
	for p, d := range f.Durations {
		if row.DurationsMS == nil {
			row.DurationsMS = map[string]int64{}
		}
		row.DurationsMS[string(p)] = d.Milliseconds()
	}
	row.Counts = countsRow(f.Counts)
	row.FeedNew, row.FeedHeldAB, row.FeedTrackers = f.Feed.New, f.Feed.HeldAB, nonEmpty(f.Feed.PerTracker)
	row.FetchAt = millisOrZero(f.FetchAt)
	row.Compared, row.Baseline = f.Compared, f.Baseline
}

func nonEmpty(m map[string]int) map[string]int {
	if len(m) == 0 {
		return nil
	}
	return maps.Clone(m)
}

func (t *Tables) moveLatest(tx *store.Tx, kind Kind, id uint64, f *Finish) error {
	key := []byte(kind)
	row, _, err := t.latest.Get(tx.Read(), key)
	if err != nil {
		return err
	}
	row.Run, row.At = id, store.MillisOf(f.At)
	if kind == KindFull && f.Result.completed() {
		row.Completed, row.CompletedAt = id, row.At
	}
	return t.latest.Put(tx.Tx, key, &row)
}

// Latest reads runs_latest.
func (t *Tables) Latest(r *bolttable.ReadTx) (Latest, error) {
	var l Latest
	for _, kind := range latestKinds {
		row, found, err := t.latest.Get(r, []byte(kind))
		if err != nil {
			return Latest{}, err
		}
		if !found {
			continue
		}
		at := row.At.Time()
		if l.FinishedRun == 0 || at.After(l.Finished) || at.Equal(l.Finished) && row.Run > l.FinishedRun {
			l.Finished, l.FinishedRun = at, row.Run
		}
		if kind == KindFull {
			l.Full, l.FullRun = at, row.Run
			if row.Completed != 0 {
				l.CompletedFull, l.CompletedFullRun = row.CompletedAt.Time(), row.Completed
			}
		}
	}
	return l, nil
}

// Run reads run id.
func (t *Tables) Run(r *bolttable.ReadTx, id uint64) (rec Record, found bool, err error) {
	row, found, err := t.runs.Get(r, id)
	if err != nil || !found {
		return Record{}, found, err
	}
	return recordOf(id, &row), true, nil
}

func recordOf(id uint64, row *runRow) Record {
	rec := Record{
		Queued: row.Queued.Time(), Started: timeOrZero(row.Started),
		Kind: Kind(row.Kind), Trigger: Source(row.Trigger), Phase: Phase(row.Phase),
		Step: Step{N: row.Step, Of: row.Steps}, ID: id, Seq: row.Seq,
	}
	f := &rec.Finish
	f.At, f.FetchAt, f.Result, f.Class = timeOrZero(row.Finished), timeOrZero(row.FetchAt), Result(row.Result), row.Class
	f.CancelledBy = row.CancelledBy
	f.Reasons = slices.SortedFunc(maps.Keys(row.Reasons), func(a, b string) int { return row.Reasons[a] - row.Reasons[b] })
	for _, arr := range slices.Sorted(maps.Keys(row.Skipped)) {
		s := row.Skipped[arr]
		f.Skipped = append(f.Skipped, Skip{Arr: arr, Reason: s.Reason, Failure: s.Failure.failure()})
	}
	f.Partial = nonEmpty(row.Partial)
	for p, ms := range row.DurationsMS {
		if f.Durations == nil {
			f.Durations = map[Phase]time.Duration{}
		}
		f.Durations[Phase(p)] = time.Duration(ms) * time.Millisecond
	}
	f.Counts = Counts(row.Counts)
	f.Feed = FeedCounts{New: row.FeedNew, HeldAB: row.FeedHeldAB, PerTracker: nonEmpty(row.FeedTrackers)}
	f.Compared, f.Baseline = row.Compared, row.Baseline
	return rec
}

// CloseInterrupted is the runs closer of the start transaction: it finishes
// every run the previous process left open as interrupted, at the phase it
// reached, and queues its pass finished line for after the commit.
func (t *Tables) CloseInterrupted(tx *store.Tx) error {
	var open []uint64
	err := t.runs.Scan(tx.Read(), bolttable.Range{}, func(id uint64, row *runRow) (bool, error) {
		if row.Finished == 0 {
			open = append(open, id)
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	now := t.now()
	for _, id := range open {
		rec, _, err := t.Run(tx.Read(), id)
		if err != nil {
			return err
		}
		rec.Finish = Finish{At: now, Result: ResultInterrupted}
		if _, err := t.Finish(tx, &rec); err != nil {
			return err
		}
		tx.Line(slog.LevelWarn, "pass finished", "run_id", id, "kind", rec.Kind, "trigger", rec.Trigger,
			"outcome", ResultInterrupted, "phase", rec.Phase)
	}
	return nil
}

// RunsKept is how long a finished run is kept.
const RunsKept = 90 * 24 * time.Hour

// pruneBatch is the most rows one retention call deletes.
const pruneBatch = 1000

// Prune is runs' retention function: it deletes up to pruneBatch runs that
// finished more than RunsKept before now, and never an open one.
func (t *Tables) Prune(tx *store.Tx, now time.Time) (more bool, err error) {
	cutoff := store.MillisOf(now.Add(-RunsKept))
	if cutoff <= 0 {
		return false, nil
	}
	ids := make([]uint64, 0, pruneBatch)
	err = t.byFinished.Scan(tx.Read(), bolttable.Range{To: be64(uint64(cutoff))}, func(_ []byte, id uint64, _ []byte) (bool, error) {
		if len(ids) == pruneBatch {
			more = true
			return false, nil
		}
		ids = append(ids, id)
		return true, nil
	})
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		if _, err := t.runs.Delete(tx.Tx, id); err != nil {
			return false, err
		}
	}
	return more, nil
}

func millisOrZero(t time.Time) store.Millis {
	if t.IsZero() {
		return 0
	}
	return store.MillisOf(t)
}

func timeOrZero(m store.Millis) time.Time {
	if m == 0 {
		return time.Time{}
	}
	return m.Time()
}
