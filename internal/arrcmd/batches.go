// Package arrcmd keeps the scout's Grab selected batches in arr.grab_batches.
package arrcmd

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// BatchState is how far a grab batch got.
type BatchState string

// The batch states.
const (
	BatchRunning         BatchState = "running"
	BatchDone            BatchState = "done"
	BatchCancelled       BatchState = "cancelled"
	BatchCredentialEnded BatchState = "credential_ended" //nolint:gosec // G101: a state name, not a credential
	BatchInterrupted     BatchState = "interrupted"
)

// BatchStates lists every BatchState.
func BatchStates() []BatchState {
	return []BatchState{BatchRunning, BatchDone, BatchCancelled, BatchCredentialEnded, BatchInterrupted}
}

// LineState is how far one copy of a batch got.
type LineState string

// The line states. Queued and searching are not run yet; the others are
// final.
const (
	LineQueued    LineState = "queued"
	LineSearching LineState = "searching"
	LineGrabbed   LineState = "grabbed"
	LineReview    LineState = "review"
	LineSkipped   LineState = "skipped"
)

func (s LineState) final() bool { return s != LineQueued && s != LineSearching }

// The review and skip reasons of a line.
const (
	ReasonArrRejected        = "arr_rejected"
	ReasonNotReturned        = "not_returned"
	ReasonNothingFound       = "nothing_found"
	ReasonElsewhere          = "elsewhere"
	ReasonSeveralRecommended = "several_recommended"
	ReasonSearchFailed       = "search_failed"
	ReasonGrabAnswer         = "grab_answer"
	ReasonCopyChanged        = "copy_changed"
	ReasonGrabInProgress     = "grab_in_progress"
	ReasonCancelled          = "cancelled"
	ReasonInterrupted        = "interrupted"
	ReasonCredentialEnded    = "credential_ended" //nolint:gosec // G101: a reason name, not a credential
	ReasonNoGrabScope        = "no_grab_scope"
)

// CredentialKind names what started a batch.
type CredentialKind string

// The credential kinds.
const (
	CredentialSession CredentialKind = "session"
	CredentialKey     CredentialKind = "key"
)

// Credential is the session (by its SessionID) or the operate API key (by
// its KeyID) a batch acts for.
type Credential struct {
	Kind CredentialKind
	ID   string
}

// Offered is the display fields of the release the arr offered for a line.
type Offered struct {
	Title      string
	Indexer    string
	Verdict    string
	Rejections []string
}

// Line is one copy of a batch. Code is the failure class of a
// search_failed line and the grab answer of a grab_answer line. OfferID is
// empty when the line holds no live offer; OfferIndex is the release's
// index in it.
type Line struct {
	Copy       view.Key
	State      LineState
	Reason     string
	Code       string
	OfferID    string
	Offered    Offered
	OfferIndex int
}

// Batch is one stored grab batch; Ended is zero while it runs. Lines are in
// the selection's order.
type Batch struct {
	Started    time.Time
	Ended      time.Time
	Credential Credential
	State      BatchState
	Lines      []Line
	ID         uint64
}

// BatchesKept is how long an ended batch is kept.
const BatchesKept = 7 * 24 * time.Hour

const pruneBatch = 1000

// Tables is arr.grab_batches, defined by Declare.
type Tables struct {
	batches   *bolttable.Table[uint64, batchRow]
	byRunning *bolttable.Index[uint64, batchRow]
	byEnded   *bolttable.Index[uint64, batchRow]
	log       *grablog.Tables

	// now is the daemon's clock, which stamps each batch's times.
	now func() time.Time
	// redact is the arr text rule a line's rejections go through.
	redact arrwalk.Redact
}

// Declare defines arr.grab_batches on s; log is the grab log
// CloseInterrupted reads each copy's record from, now the clock that stamps
// each batch's times, and redact the arr text rule a line's rejections go
// through.
func Declare(s *store.Schema, log *grablog.Tables, now func() time.Time, redact arrwalk.Redact) (*Tables, error) {
	if redact == nil {
		return nil, errors.New("arrcmd: nil arr text rule")
	}
	t := &Tables{log: log, now: now, redact: redact}
	var err error
	if t.batches, err = store.Define[uint64, batchRow](s, store.GrabBatches, bolttable.Uint64Key{}, 1); err != nil {
		return nil, err
	}
	if t.byRunning, err = bolttable.DefineIndex(t.batches, "grab_batches.by_running", bolttable.IndexOptions{Version: 1}, runningEntries); err != nil {
		return nil, err
	}
	if t.byEnded, err = bolttable.DefineIndex(t.batches, "grab_batches.by_ended", bolttable.IndexOptions{Version: 1}, endedEntries); err != nil {
		return nil, err
	}
	return t, nil
}

// ErrBatchRunning matches Begin's refusal.
var ErrBatchRunning = errors.New("arrcmd: a grab batch is running")

// RunningError is Begin's refusal, naming the batch that runs.
type RunningError struct{ ID uint64 }

func (e *RunningError) Error() string { return fmt.Sprintf("%v: batch %d", ErrBatchRunning, e.ID) }

// Is makes errors.Is(err, ErrBatchRunning) match.
func (*RunningError) Is(target error) bool { return target == ErrBatchRunning }

// Owner maps Begin's refusal to the error code a route answers.
var Owner = &httpwire.Owner{
	Name:      "arrcmd",
	Sentinels: map[string]error{"ErrBatchRunning": ErrBatchRunning},
	Types:     map[string]reflect.Type{"RunningError": reflect.TypeFor[*RunningError]()},
	Through:   map[string]string{"RunningError": "it matches ErrBatchRunning, whose code it answers"},
	Codes:     []httpwire.OwnerCode{{Err: ErrBatchRunning, Code: "batch_running"}},
}

// Begin writes a running batch of copies, each queued, for cred and returns
// its id. Whether a batch runs is decided by this read of the stored rows
// in tx alone: while one runs it writes nothing and refuses with a
// *RunningError.
func (t *Tables) Begin(tx *store.Tx, cred Credential, copies []view.Key) (uint64, error) {
	if len(copies) == 0 {
		return 0, errors.New("arrcmd: a batch needs a copy")
	}
	running, err := t.running(tx.Read())
	if err != nil {
		return 0, err
	}
	if len(running) > 0 {
		return 0, &RunningError{ID: running[0]}
	}
	row := batchRow{
		State: string(BatchRunning), CredentialKind: string(cred.Kind), CredentialID: cred.ID,
		Lines: make(map[int]lineRow, len(copies)), Started: store.MillisOf(t.now()),
	}
	for i, k := range copies {
		row.Lines[i] = lineRow{Arr: k.Arr, AniListID: k.AniListID, State: string(LineQueued)}
	}
	return t.putBatch(tx, 0, &row)
}

func (t *Tables) running(r *bolttable.ReadTx) ([]uint64, error) {
	var ids []uint64
	err := t.byRunning.Scan(r, bolttable.Range{}, func(_ []byte, id uint64, _ []byte) (bool, error) {
		ids = append(ids, id)
		return true, nil
	})
	return ids, err
}

// SetLine writes line i of running batch id: its state, reason and offer.
// The line's copy is the one Begin queued.
func (t *Tables) SetLine(tx *store.Tx, id uint64, i int, l *Line) error {
	row, found, err := t.batches.Get(tx.Read(), id)
	if err != nil {
		return err
	}
	if !found || BatchState(row.State) != BatchRunning {
		return fmt.Errorf("arrcmd: batch %d is not running", id)
	}
	cur, ok := row.Lines[i]
	if !ok {
		return fmt.Errorf("arrcmd: batch %d has no line %d", id, i)
	}
	lr := lineRowOf(l)
	lr.Arr, lr.AniListID = cur.Arr, cur.AniListID
	row.Lines[i] = lr
	_, err = t.putBatch(tx, id, &row)
	return err
}

// Batch reads batch id; found is false when it is not stored.
func (t *Tables) Batch(r *bolttable.ReadTx, id uint64) (Batch, bool, error) {
	row, found, err := t.batches.Get(r, id)
	if err != nil || !found {
		return Batch{}, false, err
	}
	b := Batch{
		ID: id, State: BatchState(row.State), Started: row.Started.Time(),
		Credential: Credential{Kind: CredentialKind(row.CredentialKind), ID: row.CredentialID},
		Lines:      make([]Line, len(row.Lines)),
	}
	if row.Ended != 0 {
		b.Ended = row.Ended.Time()
	}
	for i := range row.Lines {
		if i < 0 || i >= len(b.Lines) {
			return Batch{}, false, fmt.Errorf("arrcmd: batch %d holds line %d of %d", id, i, len(row.Lines))
		}
		l := row.Lines[i]
		b.Lines[i] = l.line()
	}
	return b, true, nil
}

// CloseInterrupted is the batches' closer of the start transaction: it ends
// every batch the previous process left running as interrupted. A line not
// run whose copy's newest grab record carries the batch id keeps that
// record's outcome; every other such line goes to review as interrupted.
// It runs before the grab log's G5, so a grab whose call died with the
// process has no answer yet and takes the one G5 gives it.
func (t *Tables) CloseInterrupted(tx *store.Tx) error {
	ids, err := t.running(tx.Read())
	if err != nil {
		return err
	}
	now := store.MillisOf(t.now())
	for _, id := range ids {
		if err := t.closeInterrupted(tx, id, now); err != nil {
			return err
		}
	}
	return nil
}

func (t *Tables) closeInterrupted(tx *store.Tx, id uint64, now store.Millis) error {
	row, _, err := t.batches.Get(tx.Read(), id)
	if err != nil {
		return err
	}
	moved := 0
	for i := range row.Lines {
		l := row.Lines[i]
		if LineState(l.State).final() {
			continue
		}
		if err := t.outcome(tx.Read(), id, &l); err != nil {
			return err
		}
		if l.Reason == ReasonInterrupted {
			moved++
		}
		row.Lines[i] = l
	}
	row.State, row.Ended = string(BatchInterrupted), now
	if _, err := t.putBatch(tx, id, &row); err != nil {
		return err
	}
	tx.Line(slog.LevelInfo, "grab batch finished", "batch", id, "state", BatchInterrupted,
		"copies", len(row.Lines), "interrupted", moved)
	return nil
}

// outcome sets the end of line l of batch id, which the restart cut. ByCopy
// skips a record that does not decode, so a batch whose attempt is
// unreadable reads as having none.
func (t *Tables) outcome(r *bolttable.ReadTx, id uint64, l *lineRow) error {
	var rec grablog.Record
	var found bool
	err := t.log.ByCopy(r, view.Key{Arr: l.Arr, AniListID: l.AniListID}, func(newest *grablog.Record) (bool, error) {
		rec, found = *newest, true
		return false, nil
	})
	if err != nil {
		return err
	}
	l.State, l.Code = string(LineReview), ""
	switch {
	case !found || rec.Attempt.BatchID != id:
		l.Reason = ReasonInterrupted
	case rec.Answer.Code == grablog.AnswerGrabbed:
		l.State, l.Reason = string(LineGrabbed), ""
	default:
		l.Reason, l.Code = ReasonGrabAnswer, cmp.Or(rec.Answer.Code, grablog.AnswerInterrupted)
	}
	return nil
}

// Prune is arr.grab_batches' retention function: it deletes up to 1,000
// batches that ended BatchesKept or more before now, and never a running
// one.
func (t *Tables) Prune(tx *store.Tx, now time.Time) (more bool, err error) {
	cutoff := store.MillisOf(now.Add(-BatchesKept))
	if cutoff <= 0 {
		return false, nil
	}
	ids := make([]uint64, 0, pruneBatch)
	err = t.byEnded.Scan(tx.Read(), bolttable.Range{To: millisKey(cutoff + 1)}, func(_ []byte, id uint64, _ []byte) (bool, error) {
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
		if _, err := t.putBatch(tx, id, nil); err != nil {
			return false, err
		}
	}
	return more, nil
}

// putBatch is the one encoder of an arr.grab_batches row: it writes row as
// batch id, its arr text through the rule (redactText), taking the table's
// next id when id is 0, and deletes the batch when row is nil.
func (t *Tables) putBatch(tx *store.Tx, id uint64, row *batchRow) (uint64, error) {
	if row == nil {
		_, err := t.batches.Delete(tx.Tx, id)
		return id, err
	}
	row.redactText(t.redact)
	if id == 0 {
		var err error
		if id, err = t.batches.NextID(tx.Tx); err != nil {
			return 0, err
		}
	}
	return id, t.batches.Put(tx.Tx, id, row)
}
