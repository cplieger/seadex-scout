package passes

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/store"
)

// OpRunStart is the op of a run row's start write.
var OpRunStart = store.Op{Name: "runs.start"}

// OpRunFinish is the op of a finish the publish did not carry.
var OpRunFinish = store.Op{Name: "runs.finish"}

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

// ReasonStoreCorrupt fails a run whose publish met a damaged store.
const ReasonStoreCorrupt = "store_corrupt"

// ReasonSettingsChanged skips a pass whose publish found a settings save
// committed since the pass read its policy: it published nothing, and the
// executor queues a re-evaluate.
const ReasonSettingsChanged = "settings_changed"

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
	Arr     string             `json:"arr"`
	Reason  string             `json:"reason"`
	Failure arrwalk.ArrFailure `json:"failure,omitzero"`
}

// Counts are a run's counts of what it judged and changed.
type Counts struct {
	Judged   int `json:"judged,omitempty"`
	Changed  int `json:"changed,omitempty"`
	States   int `json:"states,omitempty"`
	Findings int `json:"findings,omitempty"`
	Items    int `json:"items,omitempty"`
	Specials int `json:"specials,omitempty"`
	Removed  int `json:"removed,omitempty"`
}

// FeedCounts are the feed counts of a publish that built or advanced the
// feed; the zero value is a run that did neither.
type FeedCounts struct {
	PerTracker map[string]int `json:"per_tracker,omitempty"`
	New        int            `json:"new,omitempty"`
	HeldAB     int            `json:"held_ab,omitempty"`
}

// Finish is a run's end. Reasons are most severe first; CancelledBy is the
// actor who cancelled a cancelled run.
type Finish struct {
	At          time.Time               `json:"-"`
	FetchAt     time.Time               `json:"fetch_at,omitzero"`
	Partial     map[string]int          `json:"partial,omitempty"`
	Durations   map[Phase]time.Duration `json:"durations_ns,omitempty"`
	Result      Result                  `json:"-"`
	Class       string                  `json:"class,omitempty"`
	CancelledBy string                  `json:"cancelled_by,omitempty"`
	Reasons     []string                `json:"reasons,omitempty"`
	Skipped     []Skip                  `json:"skipped,omitempty"`
	Feed        FeedCounts              `json:"feed,omitzero"`
	Counts      Counts                  `json:"counts,omitzero"`
	Compared    bool                    `json:"compared,omitempty"`
	Baseline    bool                    `json:"baseline,omitempty"`
	// Missing is what the check could not read.
	Missing []Missing `json:"missing,omitempty"`
	// Standing is for the line of a check that ran to its end, nil before the first library was
	// compared, and Stood how many entries have the titles of the arrs in Skipped, which the check
	// could not read either. No row keeps them.
	Standing *Standing `json:"-"`
	Stood    int       `json:"-"`
}

// Standing is what there is to do in the whole library once a check is saved, without what
// the owner dismissed or ignored: Findings are the three others together.
type Standing struct{ Findings, ManualReview, Upgrades, OptionalUpgrades int }

// Record is one stored run. Finish.At is zero while the run is open;
// Skipped is in arr order.
type Record struct {
	Queued  time.Time `json:"queued"`
	Started time.Time `json:"-"`
	Kind    Kind      `json:"-"`
	Trigger Source    `json:"trigger"`
	Phase   Phase     `json:"phase,omitempty"`
	Finish  `json:"finish"`
	Step    Step   `json:"step,omitzero"`
	ID      uint64 `json:"-"`
	// Repeat says that it began for what the full check before could not read.
	Repeat bool `json:"repeat,omitempty"`
}

// RanToEnd says that nothing cut r short: neither a person, nor a save, nor the end of the
// process.
func (r *Record) RanToEnd() bool {
	return r.Result == ResultOK || r.Result == ResultDegraded || r.Result == ResultFailed
}

// Latest is the last pass of any kind that ended, the last full check that
// ended and the last completed full check, which compared something. A cancelled or
// interrupted pass did not finish its work and one that never started did
// none, so none of those counts: a deadline goes on from the pass before.
type Latest struct {
	Finished      time.Time
	Full          time.Time
	CompletedFull time.Time
	FinishedRun   uint64
}

var latestKinds = []Kind{KindQuick, KindFull, KindReevaluate, KindEntry}

// Tables is the one writer of the runs.
type Tables struct {
	// now is the daemon's clock, which stamps CloseInterrupted's finishes.
	now func() time.Time
	// redact is the arr text rule a skipped arr's failure goes through.
	redact arrwalk.Redact
}

// New returns the runs; now is the daemon's clock, which stamps the finishes
// CloseInterrupted writes, and redact the arr text rule every stored failure
// goes through.
func New(now func() time.Time, redact arrwalk.Redact) *Tables {
	return &Tables{now: now, redact: redact}
}

const selectRuns = "select id, kind, result, started_at, finished_at, body from runs "

func scanRun(scan store.Scan) (rec Record, err error) {
	var started, finished store.Millis
	var id uint64
	var kind Kind
	var result Result
	err = scan(&id, &kind, &result, &started, &finished, store.JSON(&rec))
	rec.ID, rec.Kind, rec.Result, rec.Started, rec.At = id, kind, result, started.TimeOrZero(), finished.TimeOrZero()
	return rec, err
}

// lastID is the highest run id stored, 0 for none. An id given to a
// request still queued when the process was killed hard wrote no row, so the
// next boot may hand it out again.
func (*Tables) lastID(r *store.ReadTx) (uint64, error) {
	return store.Value[uint64](r, "select coalesce(max(id), 0) from runs")
}

// Begin writes rec's row open, as its pass starts; rec's finish is not
// written. It refuses an id that already has a row.
func (t *Tables) Begin(tx *store.Tx, rec *Record) error {
	open := *rec
	open.Finish = Finish{}
	n, err := t.write(tx, &open, "on conflict do nothing")
	if err == nil && n == 0 {
		err = fmt.Errorf("passes: run %d already has a row", rec.ID)
	}
	return err
}

// errFinished refuses a write to a run that already has its finish.
var errFinished = errors.New("passes: the run is already finished")

// Finish writes rec's row with its finish and returns Latest as tx leaves
// it; the caller publishes that value only after tx commits. It refuses a
// run already finished.
func (t *Tables) Finish(tx *store.Tx, rec *Record) (Latest, error) {
	n, err := t.write(tx, rec, `on conflict (id) do update set kind = excluded.kind, result = excluded.result, started_at = excluded.started_at,
		finished_at = excluded.finished_at, body = excluded.body where finished_at = 0`)
	if err == nil && n == 0 {
		err = fmt.Errorf("%w: run %d", errFinished, rec.ID)
	}
	if err != nil {
		return Latest{}, err
	}
	return t.Latest(tx.Read())
}

func (t *Tables) write(tx *store.Tx, rec *Record, onConflict string) (int64, error) {
	kept := *rec
	kept.Skipped = slices.Clone(rec.Skipped)
	for i := range kept.Skipped {
		kept.Skipped[i].Failure = kept.Skipped[i].Failure.Redacted(t.redact)
	}
	slices.SortFunc(kept.Skipped, func(a, b Skip) int { return strings.Compare(a.Arr, b.Arr) })
	return tx.ExecFor([]string{store.TopicRuns}, "insert into runs (id, kind, result, started_at, finished_at, body) values (?, ?, ?, ?, ?, ?) "+onConflict,
		rec.ID, string(rec.Kind), string(rec.Result), store.MillisOrZero(rec.Started), store.MillisOrZero(rec.At), store.JSON(&kept))
}

const (
	lastOfKind = "where kind = ? and finished_at > 0 and started_at > 0 "
	ended      = "and result not in ('cancelled', 'interrupted') "
	completed  = "and result in ('ok', 'degraded') "
	newest     = "order by finished_at desc, id desc limit 1"
)

// Latest reads the last runs that ended.
func (*Tables) Latest(r *store.ReadTx) (Latest, error) {
	var l Latest
	for _, kind := range latestKinds {
		rec, found, err := store.One(r, scanRun, selectRuns+lastOfKind+ended+newest, string(kind))
		if err != nil {
			return Latest{}, err
		}
		if !found {
			continue
		}
		if cmp.Or(rec.At.Compare(l.Finished), cmp.Compare(rec.ID, l.FinishedRun)) > 0 {
			l.Finished, l.FinishedRun = rec.At, rec.ID
		}
	}
	full, err := store.Value[store.Millis](r, "select finished_at from runs "+lastOfKind+ended+"and result <> 'skipped' "+newest, string(KindFull))
	if err != nil {
		return Latest{}, err
	}
	l.Full = full.TimeOrZero()
	at, err := store.Value[store.Millis](r, "select finished_at from runs "+lastOfKind+completed+"and body ->> '$.finish.compared' "+newest, string(KindFull))
	if err != nil {
		return Latest{}, err
	}
	l.CompletedFull = at.TimeOrZero()
	return l, nil
}

// Any reports whether a check has run here, so that there is one to delete.
func (*Tables) Any(r *store.ReadTx) (bool, error) {
	return store.Value[bool](r, "select exists (select 1 from runs)")
}

// Fulls are the last full checks that began and ended, the newest first.
func (*Tables) Fulls(r *store.ReadTx) ([]Record, error) {
	return store.All(r, scanRun, selectRuns+lastOfKind+"order by finished_at desc, id desc limit ?", string(KindFull), fullsRead)
}

// LastWhole is when the last full check ended that could read everything. never says that
// there was none: a zero at alone can mean that its row is gone (Prune).
func (*Tables) LastWhole(r *store.ReadTx) (at time.Time, never bool, err error) {
	at, _, err = store.One(r, func(scan store.Scan) (time.Time, error) {
		var ms store.Millis
		serr := scan(&ms, &never)
		return ms.TimeOrZero(), serr
	}, "select coalesce(max(finished_at) filter (where kind = ? and result = ?), 0), coalesce(min(id), 1) = 1 from runs", string(KindFull), string(ResultOK))
	return at, never && at.IsZero(), err
}

// fullsRead bounds Fulls by about three months of daily full checks.
const fullsRead = 100

// SeaDexAnswered is when a quick check that ended after since last reached SeaDex, zero for
// none.
func (*Tables) SeaDexAnswered(r *store.ReadTx, since time.Time) (time.Time, error) {
	at, err := store.Value[store.Millis](r, "select coalesce(max(finished_at), 0) from runs "+lastOfKind+completed+
		"and finished_at > ? and not exists (select 1 from json_each(body, '$.finish.missing') where value = ?)",
		string(KindQuick), store.MillisOf(since), string(MissingSeaDex))
	return at.TimeOrZero(), err
}

// Run reads run id.
func (*Tables) Run(r *store.ReadTx, id uint64) (rec Record, found bool, err error) {
	return store.One(r, scanRun, selectRuns+"where id = ?", id)
}

// Place is where a finished run stands among them: when it finished, then
// its id.
type Place struct {
	At time.Time
	ID uint64
}

// Below are up to limit finished runs below p, newest first.
func (*Tables) Below(r *store.ReadTx, p Place, limit int) ([]Record, error) {
	return store.All(r, scanRun, selectRuns+"where finished_at > 0 and (finished_at, id) < (?, ?) order by finished_at desc, id desc limit ?",
		store.MillisOf(p.At), int64(min(p.ID, math.MaxInt64)), limit)
}

// Above are up to limit finished runs above p, oldest first.
func (*Tables) Above(r *store.ReadTx, p Place, limit int) ([]Record, error) {
	return store.All(r, scanRun, selectRuns+"where finished_at > 0 and (finished_at, id) > (?, ?) order by finished_at, id limit ?",
		store.MillisOf(p.At), int64(min(p.ID, math.MaxInt64)), limit)
}

// Tally counts finished runs: all of them, those above and below a place,
// and the copies they removed.
type Tally struct{ Total, Above, Below, Removed int }

// Tally counts the runs finished after since, against p.
func (*Tables) Tally(r *store.ReadTx, since time.Time, p Place) (Tally, error) {
	t, _, err := store.One(r, func(scan store.Scan) (t Tally, err error) {
		err = scan(&t.Total, &t.Above, &t.Below, &t.Removed)
		return t, err
	}, `select count(*), count(*) filter (where (finished_at, id) > (?2, ?3)), count(*) filter (where (finished_at, id) < (?2, ?3)),
		coalesce(sum(body ->> '$.finish.counts.removed'), 0)
		from runs where finished_at > ?1`, store.MillisOrZero(since), store.MillisOf(p.At), int64(min(p.ID, math.MaxInt64)))
	return t, err
}

// LeftOpen is the last run that the previous process began and did not end, before
// CloseInterrupted has closed it.
func (*Tables) LeftOpen(r *store.ReadTx) (run Record, found bool, err error) {
	return store.One(r, scanRun, selectRuns+"where finished_at = 0 order by id desc limit 1")
}

// CloseInterrupted is the runs' part of the start transaction: it finishes
// every run the previous process left open as interrupted, at the phase it
// reached, and queues its scan.pass.finished line for after the commit.
func (t *Tables) CloseInterrupted(tx *store.Tx) error {
	open, err := store.All(tx.Read(), scanRun, selectRuns+"where finished_at = 0 order by id")
	if err != nil {
		return err
	}
	for i := range open {
		rec := &open[i]
		rec.Finish = Finish{At: t.now(), Result: ResultInterrupted}
		if _, err := t.Finish(tx, rec); err != nil {
			return err
		}
		tx.Log().Warn("scan.pass.finished", "run_id", rec.ID, "kind", rec.Kind, "trigger", rec.Trigger,
			"outcome", ResultInterrupted, "phase", rec.Phase)
	}
	return nil
}

// Prune deletes the runs that finished when old says; an open one has no finish.
func Prune(old store.Expired) store.RetainFunc {
	return store.Prune("delete from runs where id in (select id from runs where finished_at > ? and finished_at < ? limit ?)", old, store.TopicRuns)
}

// Old counts what Prune deletes once everything before before is too old, and says when the
// first of them finished.
func Old(ctx context.Context, q sqlitestore.Queryer, before time.Time) (n int, first time.Time, err error) {
	type old struct{ n, first int64 }
	o, _, err := sqlitestore.One(ctx, q, func(r *sql.Rows) (o old, err error) {
		err = r.Scan(&o.n, &o.first)
		return o, err
	}, "select count(*), coalesce(min(finished_at), 0) from runs where finished_at > 0 and finished_at < ?", before.UnixMilli())
	if o.first > 0 {
		first = time.UnixMilli(o.first)
	}
	return int(o.n), first, err
}

// NoteCadence says that a save gave the quick checks other times at at.
func NoteCadence(tx *store.Tx, at time.Time) error {
	_, err := tx.Exec("update meta set cadence_at = ?", store.MillisOf(at))
	return err
}

// NoteArrTags says that a save changed the arr tags at at, which only a full check reads.
func NoteArrTags(tx *store.Tx, at time.Time) error {
	_, err := tx.Exec("update meta set arr_tags_at = ?", store.MillisOf(at))
	return err
}

// ArrTagsAt is when NoteArrTags was called last, zero for never.
func ArrTagsAt(r *store.ReadTx) (time.Time, error) {
	at, err := store.Value[store.Millis](r, "select arr_tags_at from meta")
	return at.TimeOrZero(), err
}

// CadenceAt is when NoteCadence was called last, zero for never.
func CadenceAt(r *store.ReadTx) (time.Time, error) {
	at, err := store.Value[store.Millis](r, "select cadence_at from meta")
	return at.TimeOrZero(), err
}
