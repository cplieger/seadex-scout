// Package triage owns the store's dismissals and seen tables: a
// dismissal hides one copy's finding until SeaDex's recommendation for that
// copy changes, and the seen mark is the change sequence value up to which
// the owner marked things seen.
package triage

import (
	"errors"
	"log/slog"
	"slices"
	"time"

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

// Hooks are the functions a dismissal write calls inside its own
// transaction; the composition root passes them, so this package imports
// no alerting.
type Hooks struct {
	// Gate applies copy k's firing set to the alert ledger at the
	// transaction's time now. It is handed the copy, never the dismissal,
	// since a dismissal never silences an alert. Nil keeps no ledger.
	Gate func(tx *store.Tx, k view.Key, now time.Time) error
}

// Tables is the one writer of the dismissals and the seen marks, over the
// copies they guard.
type Tables struct {
	view  *view.Tables
	hooks Hooks
}

// New returns the writer over v's copies.
func New(v *view.Tables) *Tables { return &Tables{view: v} }

// Bind sets the hooks every later Dismiss and ShowAgain calls; bind them
// before the first one.
func (t *Tables) Bind(h Hooks) { t.hooks = h }

func (t *Tables) gate(tx *store.Tx, k view.Key, now time.Time) error {
	if t.hooks.Gate == nil {
		return nil
	}
	return t.hooks.Gate(tx, k, now)
}

// holdsFinding reports whether c has a finding a dismissal can hide.
func holdsFinding(c *view.Copy) bool {
	if c.Shape == view.ShapeHidden {
		return false
	}
	return finding.Holds(c.Judged.Action)
}

const selectDismissals = "select al_id, arr, release_key, action, held_groups, at from dismissals "

type row struct {
	key view.Key
	Dismissal
}

func scanRow(scan store.Scan) (r row, err error) {
	var at store.Millis
	err = scan(&r.key.AniListID, &r.key.Arr, &r.ReleaseKey, &r.Action, store.JSON(&r.Groups), &at)
	r.At = at.Time()
	return r, err
}

// one reads k's dismissal, whether it stands or not.
func (*Tables) one(r *store.ReadTx, k view.Key) (row, bool, error) {
	return store.One(r, scanRow, selectDismissals+"where al_id = ? and arr = ?", k.AniListID, k.Arr)
}

func remove(tx *store.Tx, k view.Key) error {
	_, err := tx.ExecFor([]string{store.TopicDismissal}, "delete from dismissals where al_id = ? and arr = ?", k.AniListID, k.Arr)
	return err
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
	groups := slices.Compact(slices.Sorted(slices.Values(c.Judged.Holds.Groups)))
	n, err := tx.ExecFor([]string{store.TopicDismissal}, `insert into dismissals (al_id, arr, release_key, action, held_groups, at) values (?, ?, ?, ?, ?, ?)
		on conflict (al_id, arr) do update set release_key = excluded.release_key, action = excluded.action, held_groups = excluded.held_groups, at = excluded.at
		where release_key <> excluded.release_key`,
		k.AniListID, k.Arr, releaseKey, c.Judged.Action, store.JSON(groups), store.MillisOf(now))
	if err != nil || n == 0 {
		return err
	}
	return t.gate(tx, k, now)
}

// ShowAgain deletes k's dismissal at now and reports whether it stood; an
// ended row is deleted as unseen.
func (t *Tables) ShowAgain(tx *store.Tx, k view.Key, now time.Time) (bool, error) {
	d, found, err := t.one(tx.Read(), k)
	if err != nil || !found {
		return false, err
	}
	c, exists, err := t.view.Get(tx.Read(), k)
	if err != nil {
		return false, err
	}
	if err := remove(tx, k); err != nil || !stands(&d.Dismissal, &c, exists) {
		return false, err
	}
	return true, t.gate(tx, k, now)
}

// stands reports whether d still applies to c: the copy exists, holds a
// finding and carries d's release_key. Every read and the sweep decide by
// it, so no writer of a copy calls into triage.
func stands(d *Dismissal, c *view.Copy, exists bool) bool {
	return exists && holdsFinding(c) && c.ReleaseKey() == d.ReleaseKey
}

// each calls fn for every dismissal with its copy, exists false for none.
func (t *Tables) each(r *store.ReadTx, fn func(d *row, c *view.Copy, exists bool)) error {
	all, err := store.All(r, scanRow, selectDismissals+"order by al_id, arr")
	if err != nil {
		return err
	}
	for i := range all {
		c, exists, err := t.view.Get(r, all[i].key)
		if err != nil {
			return err
		}
		fn(&all[i], &c, exists)
	}
	return nil
}

// Sweep deletes every dismissal that no longer stands, but for one whose
// copy is absent while held(its key) is true: the publish had no evidence
// that copy ended. The full check's publish calls it after its copy
// deletes.
func (t *Tables) Sweep(tx *store.Tx, held func(view.Key) bool) error {
	var ended []view.Key
	err := t.each(tx.Read(), func(d *row, c *view.Copy, exists bool) {
		if !stands(&d.Dismissal, c, exists) && (exists || !held(d.key)) {
			ended = append(ended, d.key)
		}
	})
	if err != nil {
		return err
	}
	for _, k := range ended {
		if err := remove(tx, k); err != nil {
			return err
		}
	}
	if len(ended) > 0 {
		tx.Line(slog.LevelDebug, "dismissals swept", "count", len(ended))
	}
	return nil
}

// Dismissal reads k's dismissal while it stands.
func (t *Tables) Dismissal(r *store.ReadTx, k view.Key) (Dismissal, bool, error) {
	d, found, err := t.one(r, k)
	if err != nil || !found {
		return Dismissal{}, false, err
	}
	c, exists, err := t.view.Get(r, k)
	if err != nil || !stands(&d.Dismissal, &c, exists) {
		return Dismissal{}, false, err
	}
	return d.Dismissal, true, nil
}

// Dismissals reads every dismissal that stands.
func (t *Tables) Dismissals(r *store.ReadTx) (map[view.Key]Dismissal, error) {
	out := map[view.Key]Dismissal{}
	err := t.each(r, func(d *row, c *view.Copy, exists bool) {
		if stands(&d.Dismissal, c, exists) {
			out[d.key] = d.Dismissal
		}
	})
	return out, err
}

func scanMark(scan store.Scan) (m Mark, err error) {
	var at store.Millis
	err = scan(&m.Seq, &at)
	m.At = at.Time()
	return m, err
}

// Visitor is a person as their last visit knows them: who, and since when.
type Visitor struct {
	Since time.Time
	ID    string
}

// Visit is v's mark: the stored one, or before the first where the change
// sequence stood when v was made, so what came since reads as new.
func (t *Tables) Visit(r *store.ReadTx, v Visitor) (Mark, error) {
	m, found, err := t.Seen(r, v.ID)
	if err != nil || found {
		return m, err
	}
	m.At = v.Since
	m.Seq, err = t.view.SeqAt(r, v.Since)
	return m, err
}

// MarkSeen raises v's mark to min(seq, head) when that is above it, keeping
// the replaced mark for one Undo, and returns the mark.
func (t *Tables) MarkSeen(tx *store.Tx, v Visitor, seq uint64, now time.Time) (Mark, error) {
	head, err := tx.Head()
	if err != nil {
		return Mark{}, err
	}
	old, err := t.Visit(tx.Read(), v)
	if err != nil || min(seq, head) <= old.Seq {
		return old, err
	}
	next := Mark{Seq: min(seq, head), At: now}
	_, err = tx.Exec(`insert into seen (user_id, seq, at, prev_seq, prev_at) values (?, ?, ?, ?, ?)
		on conflict (user_id) do update set prev_seq = excluded.prev_seq, prev_at = excluded.prev_at, seq = excluded.seq, at = excluded.at`,
		v.ID, next.Seq, store.MillisOf(next.At), old.Seq, store.MillisOf(old.At))
	tx.ChangedOf(store.TopicLastSeen, v.ID)
	next.At = store.MillisOf(next.At).Time()
	return next, err
}

// UndoSeen restores the replaced mark while the stored mark's seq is
// undoOf, and refuses with ErrStaleVersion otherwise.
func (t *Tables) UndoSeen(tx *store.Tx, userID string, undoOf uint64) (Mark, error) {
	n, err := tx.Exec("update seen set seq = prev_seq, at = prev_at, prev_seq = 0, prev_at = 0 where user_id = ? and seq = ? and prev_at > 0", userID, undoOf)
	if err != nil {
		return Mark{}, err
	}
	if n == 0 {
		return Mark{}, ErrStaleVersion
	}
	tx.ChangedOf(store.TopicLastSeen, userID)
	m, _, err := t.Seen(tx.Read(), userID)
	return m, err
}

// Seen reads the owner's mark.
func (*Tables) Seen(r *store.ReadTx, userID string) (m Mark, found bool, err error) {
	return store.One(r, scanMark, "select seq, at from seen where user_id = ?", userID)
}
