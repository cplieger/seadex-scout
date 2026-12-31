// Package arrcmd keeps the scout's Grab selected batches.
package arrcmd

import (
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"time"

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
	Kind CredentialKind `json:"kind"`
	ID   string         `json:"id"`
}

// Offered is the display fields of the release the arr offered for a line.
type Offered struct {
	Title      string   `json:"title,omitempty"`
	Indexer    string   `json:"indexer,omitempty"`
	Verdict    string   `json:"verdict,omitempty"`
	Rejections []string `json:"rejections,omitempty"`
}

// Line is one copy of a batch. Code is the failure class of a
// search_failed line and the grab answer of a grab_answer line. OfferID is
// empty when the line holds no live offer; OfferIndex is the release's
// index in it.
type Line struct {
	Copy       view.Key  `json:"copy"`
	State      LineState `json:"state"`
	Reason     string    `json:"reason,omitempty"`
	Code       string    `json:"code,omitempty"`
	OfferID    string    `json:"offer_id,omitempty"`
	Offered    Offered   `json:"offered,omitzero"`
	OfferIndex int       `json:"offer_index,omitempty"`
}

// Batch is one stored grab batch; Ended is zero while it runs. Lines are in
// the selection's order.
type Batch struct {
	Started    time.Time  `json:"-"`
	Ended      time.Time  `json:"-"`
	Credential Credential `json:"credential"`
	State      BatchState `json:"-"`
	Lines      []Line     `json:"lines"`
	ID         uint64     `json:"-"`
}

// batchesKept is how long an ended batch is kept.
const batchesKept = 7 * 24 * time.Hour

// Prune deletes batches that ended batchesKept ago; a running one has no end.
var Prune = store.Prune("delete from grab_batches where id in (select id from grab_batches where ended_at > 0 and ended_at < ? limit ?)", batchesKept, store.TopicGrabBatch)

// Tables is the one writer of the batches.
type Tables struct {
	log *grablog.Log
	// now is the daemon's clock, which stamps each batch's times.
	now func() time.Time
	// redact is the arr text rule a line's rejections go through.
	redact arrwalk.Redact
}

// New returns the batches; log is where CloseInterrupted looks for what
// became of a line, now the clock that stamps each batch's times, and
// redact the arr text rule a line's rejections go through.
func New(log *grablog.Log, now func() time.Time, redact arrwalk.Redact) *Tables {
	return &Tables{log: log, now: now, redact: redact}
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
// its id. While one runs it writes nothing and refuses with a *RunningError.
func (t *Tables) Begin(tx *store.Tx, cred Credential, copies []view.Key) (uint64, error) {
	if len(copies) == 0 {
		return 0, errors.New("arrcmd: a batch needs a copy")
	}
	running, err := store.All(tx.Read(), scanBatch, selectBatches+"where ended_at = 0")
	if err != nil {
		return 0, err
	}
	if len(running) > 0 {
		return 0, &RunningError{ID: running[0].ID}
	}
	b := Batch{Credential: cred, Lines: make([]Line, len(copies))}
	for i, k := range copies {
		b.Lines[i] = Line{Copy: k, State: LineQueued}
	}
	tx.Changed(store.TopicGrabBatch)
	return tx.Insert("insert into grab_batches (state, started_at, body) values (?, ?, ?)", string(BatchRunning), store.MillisOf(t.now()), store.JSON(&b))
}

// SetLine writes line i of running batch id: its state, reason and offer.
// The line's copy is the one Begin queued.
func (t *Tables) SetLine(tx *store.Tx, id uint64, i int, l *Line) error {
	b, found, err := t.Batch(tx.Read(), id)
	switch {
	case err != nil:
		return err
	case !found || b.State != BatchRunning:
		return fmt.Errorf("arrcmd: batch %d is not running", id)
	case i < 0 || i >= len(b.Lines):
		return fmt.Errorf("arrcmd: batch %d has no line %d", id, i)
	}
	next := *l
	next.Copy = b.Lines[i].Copy
	b.Lines[i] = next
	return t.write(tx, &b)
}

const selectBatches = "select id, state, started_at, ended_at, body from grab_batches "

func scanBatch(scan store.Scan) (b Batch, err error) {
	var id uint64
	var state BatchState
	var started, ended store.Millis
	err = scan(&id, &state, &started, &ended, store.JSON(&b))
	b.ID, b.State, b.Started, b.Ended = id, state, started.Time(), ended.TimeOrZero()
	return b, err
}

// write stores b, every line's rejections through the rule held now: a line
// carried along may quote what an earlier write did not know as a secret.
func (t *Tables) write(tx *store.Tx, b *Batch) error {
	for i := range b.Lines {
		b.Lines[i].Offered.Rejections = t.redact.All(b.Lines[i].Offered.Rejections)
	}
	_, err := tx.ExecFor([]string{store.TopicGrabBatch}, "update grab_batches set state = ?, ended_at = ?, body = ? where id = ?",
		string(b.State), store.MillisOrZero(b.Ended), store.JSON(b), b.ID)
	return err
}

// Batch reads batch id; found is false when it is not stored.
func (*Tables) Batch(r *store.ReadTx, id uint64) (Batch, bool, error) {
	return store.One(r, scanBatch, selectBatches+"where id = ?", id)
}

// CloseInterrupted is the batches' part of the start transaction: it ends
// every batch the previous process left running as interrupted. A line not
// run whose copy's newest attempt carries the batch id keeps that attempt's
// answer; every other such line goes to review as interrupted. It runs
// after the attempts' own Interrupt.
func (t *Tables) CloseInterrupted(tx *store.Tx) error {
	running, err := store.All(tx.Read(), scanBatch, selectBatches+"where ended_at = 0")
	if err != nil {
		return err
	}
	for i := range running {
		if err := t.closeInterrupted(tx, &running[i]); err != nil {
			return err
		}
	}
	return nil
}

func (t *Tables) closeInterrupted(tx *store.Tx, b *Batch) error {
	moved := 0
	for i := range b.Lines {
		l := &b.Lines[i]
		if l.State.final() {
			continue
		}
		a, found, err := t.log.LastAttempt(tx.Read(), l.Copy)
		if err != nil {
			return err
		}
		l.State, l.Reason, l.Code = LineReview, ReasonInterrupted, ""
		switch {
		case !found || a.BatchID != b.ID || a.Answer == nil:
			moved++
		case a.Answer.Code == grablog.AnswerGrabbed:
			l.State, l.Reason = LineGrabbed, ""
		default:
			l.Reason, l.Code = ReasonGrabAnswer, a.Answer.Code
		}
	}
	b.State, b.Ended = BatchInterrupted, t.now()
	tx.Line(slog.LevelInfo, "grab batch finished", "batch", b.ID, "state", BatchInterrupted,
		"copies", len(b.Lines), "interrupted", moved)
	return t.write(tx, b)
}
