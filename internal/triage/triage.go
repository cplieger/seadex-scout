// Package triage owns the store's user.dismissals and user.seen tables: a
// dismissal hides one copy's finding until SeaDex's recommendation for that
// copy changes, and the seen mark is the change sequence value up to which
// the owner marked things seen.
package triage

import (
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/finding"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// The refusals of Dismiss and UndoSeen.
var (
	ErrNoCopy           = errors.New("triage: no such copy")
	ErrNothingToDismiss = errors.New("triage: the copy holds no finding")
	ErrFindingChanged   = errors.New("triage: the copy's release_key differs")
	ErrStaleVersion     = errors.New("triage: the seen mark moved since")
)

// Dismissal is one copy's dismissal: the release_key it hides against, and
// the action and held groups the copy had when it was dismissed.
type Dismissal struct {
	At         time.Time
	ReleaseKey string
	Action     string
	Groups     []string
}

// Mark is the owner's seen mark.
type Mark struct {
	At  time.Time
	Seq uint64
}

type dismissalRow struct {
	ReleaseKey string       `json:"release_key"`
	Action     string       `json:"action"`
	Groups     []string     `json:"groups,omitempty"`
	At         store.Millis `json:"at"`
}

func (r *dismissalRow) Canonicalize() {
	if len(r.Groups) == 0 {
		r.Groups = nil
		return
	}
	r.Groups = slices.Compact(slices.Sorted(slices.Values(r.Groups)))
}

// seenRow keeps the mark it replaced for one Undo; PrevAt 0 is no mark to
// restore, because every stored mark carries its wall time.
type seenRow struct {
	Seq     uint64       `json:"seq"`
	At      store.Millis `json:"at"`
	PrevSeq uint64       `json:"prev_seq,omitempty"`
	PrevAt  store.Millis `json:"prev_at,omitempty"`
}

func (*seenRow) Canonicalize() {}

// Tables are the triage tables, defined by Declare over the view they
// guard.
type Tables struct {
	dismissals *bolttable.Table[view.Key, dismissalRow]
	seen       *bolttable.Table[[]byte, seenRow]
	view       *view.Tables
	hooks      Hooks
}

// Hooks are the functions a dismissal write calls inside its own
// transaction; the composition root passes them, so this package imports
// no alerting.
type Hooks struct {
	// Gate applies copy k's firing set to the alert ledger at the
	// transaction's time now. It is handed the copy, never the dismissal,
	// since a dismissal never silences an alert. Nil keeps no ledger.
	Gate func(tx *store.Tx, k view.Key, now time.Time) error
}

// Bind sets the hooks every later Dismiss and ShowAgain calls; bind them
// before the first one.
func (t *Tables) Bind(h Hooks) { t.hooks = h }

func (t *Tables) gate(tx *store.Tx, k view.Key, now time.Time) error {
	if t.hooks.Gate == nil {
		return nil
	}
	return t.hooks.Gate(tx, k, now)
}

// Declare defines the triage tables on s.
func Declare(s *store.Schema, v *view.Tables) (*Tables, error) {
	t := &Tables{view: v}
	var err error
	if t.dismissals, err = store.Define[view.Key, dismissalRow](s, store.Dismissals, view.KeyCodec{}, 1); err != nil {
		return nil, err
	}
	if t.seen, err = store.Define[[]byte, seenRow](s, store.Seen, bolttable.BytesKey{}, 1); err != nil {
		return nil, err
	}
	return t, nil
}

// holdsFinding reports whether c has a finding a dismissal can hide.
func holdsFinding(c *view.Copy) bool {
	if c.Shape == view.ShapeHidden {
		return false
	}
	return finding.Holds(c.Judged.Action)
}

// Dismiss writes k's dismissal against releaseKey, keeping an earlier
// dismissal of the same release_key and its time. It refuses with ErrNoCopy,
// ErrNothingToDismiss, or ErrFindingChanged when the copy's release_key is
// not releaseKey.
func (t *Tables) Dismiss(tx *store.Tx, k view.Key, releaseKey string, now time.Time) error {
	c, found, err := t.view.Get(tx.Read(), k)
	switch {
	case err != nil:
		return err
	case !found:
		return ErrNoCopy
	case !holdsFinding(&c):
		return ErrNothingToDismiss
	case c.ReleaseKey() != releaseKey:
		return ErrFindingChanged
	}
	prev, had, err := t.dismissals.Get(tx.Read(), k)
	if err != nil || had && prev.ReleaseKey == releaseKey {
		return err
	}
	row := dismissalRow{
		ReleaseKey: releaseKey, Action: c.Judged.Action,
		Groups: slices.Clone(c.Judged.Holds.Groups), At: store.MillisOf(now),
	}
	if err := t.dismissals.Put(tx.Tx, k, &row); err != nil {
		return err
	}
	return t.gate(tx, k, now)
}

// ShowAgain deletes k's dismissal at now and reports whether it stood; an
// ended row is deleted as unseen.
func (t *Tables) ShowAgain(tx *store.Tx, k view.Key, now time.Time) (bool, error) {
	row, found, err := t.dismissals.Get(tx.Read(), k)
	if err != nil || !found {
		return false, err
	}
	c, exists, err := t.view.Get(tx.Read(), k)
	if err != nil {
		return false, err
	}
	if _, err := t.dismissals.Delete(tx.Tx, k); err != nil || !stands(&row, &c, exists) {
		return false, err
	}
	return true, t.gate(tx, k, now)
}

// stands reports whether row still applies to c: the copy exists, holds a
// finding and carries row's release_key. Every read and the sweep decide
// by it, so no writer of a copy calls into triage.
func stands(row *dismissalRow, c *view.Copy, exists bool) bool {
	return exists && holdsFinding(c) && c.ReleaseKey() == row.ReleaseKey
}

// Sweep deletes every dismissal that no longer stands, but for one whose
// copy is absent while held(its key) is true: the publish had no evidence
// that copy ended. The full check's publish calls it after its copy
// deletes.
func (t *Tables) Sweep(tx *store.Tx, held func(view.Key) bool) error {
	var ended []view.Key
	r := tx.Read()
	err := t.dismissals.Scan(r, bolttable.Range{}, func(k view.Key, row *dismissalRow) (bool, error) {
		c, exists, err := t.view.Get(r, k)
		if err == nil && !stands(row, &c, exists) && (exists || !held(k)) {
			ended = append(ended, k)
		}
		return err == nil, err
	})
	if err != nil {
		return err
	}
	for _, k := range ended {
		if _, err := t.dismissals.Delete(tx.Tx, k); err != nil {
			return err
		}
	}
	if len(ended) > 0 {
		tx.Line(slog.LevelDebug, "dismissals swept", "count", len(ended))
	}
	return nil
}

// Dismissal reads k's dismissal while it stands.
func (t *Tables) Dismissal(r *bolttable.ReadTx, k view.Key) (d Dismissal, found bool, err error) {
	row, found, err := t.dismissals.Get(r, k)
	if err != nil || !found {
		return Dismissal{}, false, err
	}
	c, exists, err := t.view.Get(r, k)
	if err != nil || !stands(&row, &c, exists) {
		return Dismissal{}, false, err
	}
	return dismissalOf(&row), true, nil
}

// Dismissals reads every dismissal that stands.
func (t *Tables) Dismissals(r *bolttable.ReadTx) (map[view.Key]Dismissal, error) {
	out := map[view.Key]Dismissal{}
	err := t.dismissals.Scan(r, bolttable.Range{}, func(k view.Key, row *dismissalRow) (bool, error) {
		c, exists, err := t.view.Get(r, k)
		if err != nil {
			return false, err
		}
		if stands(row, &c, exists) {
			out[k] = dismissalOf(row)
		}
		return true, nil
	})
	return out, err
}

func dismissalOf(row *dismissalRow) Dismissal {
	return Dismissal{At: row.At.Time(), ReleaseKey: row.ReleaseKey, Action: row.Action, Groups: slices.Clone(row.Groups)}
}

// InitSeen sets a new account's mark to the sequence head, in its own write
// after the account's creation. A mark the owner set before that write
// committed stays.
func (t *Tables) InitSeen(tx *store.Tx, userID string, now time.Time) error {
	_, found, err := t.seen.Get(tx.Read(), []byte(userID))
	if err != nil || found {
		return err
	}
	head, err := tx.Head()
	if err != nil {
		return err
	}
	return t.seen.Put(tx.Tx, []byte(userID), &seenRow{Seq: head, At: store.MillisOf(now)})
}

// MarkSeen raises the mark to min(seq, head) when that is above the stored
// mark, keeping the replaced mark for one Undo, and returns the stored mark.
func (t *Tables) MarkSeen(tx *store.Tx, userID string, seq uint64, now time.Time) (Mark, error) {
	row, found, err := t.seen.Get(tx.Read(), []byte(userID))
	if err != nil {
		return Mark{}, err
	}
	head, err := tx.Head()
	if err != nil {
		return Mark{}, err
	}
	if next := min(seq, head); !found || next > row.Seq {
		row = seenRow{Seq: next, At: store.MillisOf(now), PrevSeq: row.Seq, PrevAt: row.At}
		if err := t.seen.Put(tx.Tx, []byte(userID), &row); err != nil {
			return Mark{}, err
		}
	}
	return markOf(&row), nil
}

// UndoSeen restores the replaced mark while the stored mark's seq is
// undoOf, and refuses with ErrStaleVersion otherwise.
func (t *Tables) UndoSeen(tx *store.Tx, userID string, undoOf uint64) (Mark, error) {
	row, found, err := t.seen.Get(tx.Read(), []byte(userID))
	if err != nil {
		return Mark{}, err
	}
	if !found || row.Seq != undoOf || row.PrevAt == 0 {
		return Mark{}, ErrStaleVersion
	}
	row = seenRow{Seq: row.PrevSeq, At: row.PrevAt}
	if err := t.seen.Put(tx.Tx, []byte(userID), &row); err != nil {
		return Mark{}, err
	}
	return markOf(&row), nil
}

// Seen reads the owner's mark.
func (t *Tables) Seen(r *bolttable.ReadTx, userID string) (m Mark, found bool, err error) {
	row, found, err := t.seen.Get(r, []byte(userID))
	if err != nil || !found {
		return Mark{}, false, err
	}
	return markOf(&row), true, nil
}

func markOf(row *seenRow) Mark { return Mark{Seq: row.Seq, At: row.At.Time()} }
