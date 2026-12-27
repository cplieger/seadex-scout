package triage

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// Commands are the triage writes a route makes, each in its own
// transaction.
type Commands struct {
	st  *store.Store
	t   *Tables
	now func() time.Time
}

// Commands writes t through st, stamping each write with now.
func (t *Tables) Commands(st *store.Store, now func() time.Time) *Commands {
	return &Commands{st: st, t: t, now: now}
}

// Dismiss dismisses k's finding against releaseKey and returns the stored
// dismissal; a repeat keeps the first one. It refuses as Tables.Dismiss.
func (c *Commands) Dismiss(ctx context.Context, k view.Key, releaseKey string) (Dismissal, error) {
	var d Dismissal
	err := c.st.Write(ctx, OpDismissals, func(tx *store.Tx) error {
		_, had, err := c.t.Dismissal(tx.Read(), k)
		if err != nil {
			return err
		}
		err = c.t.Dismiss(tx, k, releaseKey, c.now())
		if err != nil {
			return err
		}
		if d, _, err = c.t.Dismissal(tx.Read(), k); err != nil {
			return err
		}
		if !had {
			tx.Line(slog.LevelInfo, "dismissed", "al_id", k.AniListID, "arr", logattr.Text(k.Arr))
		}
		return nil
	})
	return d, err
}

// ShowAgain deletes k's dismissal; none is not an error.
func (c *Commands) ShowAgain(ctx context.Context, k view.Key) error {
	return c.st.Write(ctx, OpDismissals, func(tx *store.Tx) error {
		gone, err := c.t.ShowAgain(tx, k, c.now())
		if gone {
			tx.Line(slog.LevelInfo, "shown again", "al_id", k.AniListID, "arr", logattr.Text(k.Arr))
		}
		return err
	})
}

// BulkItem is one copy of a bulk dismissal.
type BulkItem struct {
	ReleaseKey string
	Key        view.Key
}

// DismissAll dismisses every item in one transaction and returns, in
// items' order, nil for each dismissed copy, a repeat included, or the
// refusal Tables.Dismiss gave it; any other error writes nothing.
func (c *Commands) DismissAll(ctx context.Context, items []BulkItem) ([]error, error) {
	now := c.now()
	return c.bulk(ctx, len(items), "dismissed", func(tx *store.Tx, i int) (bulkStep, error) {
		k := items[i].Key
		_, had, err := c.t.Dismissal(tx.Read(), k)
		if err != nil {
			return bulkStep{}, err
		}
		err = c.t.Dismiss(tx, k, items[i].ReleaseKey, now)
		switch {
		case err == nil:
			return bulkStep{wrote: !had}, nil
		case errors.Is(err, ErrNoCopy), errors.Is(err, ErrNothingToDismiss), errors.Is(err, ErrFindingChanged):
			return bulkStep{refused: err}, nil
		}
		return bulkStep{}, err
	})
}

// ShowAgainAll deletes every key's dismissal in one transaction and
// returns, in keys' order, nil for each deleted one or ErrNoCopy where
// none was stored.
func (c *Commands) ShowAgainAll(ctx context.Context, keys []view.Key) ([]error, error) {
	now := c.now()
	return c.bulk(ctx, len(keys), "shown again", func(tx *store.Tx, i int) (bulkStep, error) {
		gone, err := c.t.ShowAgain(tx, keys[i], now)
		if err != nil || gone {
			return bulkStep{wrote: gone}, err
		}
		return bulkStep{refused: ErrNoCopy}, nil
	})
}

// bulkStep is one item's result: its refusal, or whether it wrote a row.
type bulkStep struct {
	refused error
	wrote   bool
}

// bulk runs apply over n items in one transaction and logs msg with the
// counts once a row was written. Each run builds its outcomes afresh,
// because a grouped commit may run the body more than once.
func (c *Commands) bulk(ctx context.Context, n int, msg string, apply func(tx *store.Tx, i int) (bulkStep, error)) ([]error, error) {
	var out []error
	err := c.st.Write(ctx, OpDismissals, func(tx *store.Tx) error {
		out = make([]error, n)
		wrote, skipped := 0, 0
		for i := range n {
			step, err := apply(tx, i)
			if err != nil {
				return err
			}
			out[i] = step.refused
			if step.refused != nil {
				skipped++
			}
			if step.wrote {
				wrote++
			}
		}
		if wrote > 0 {
			tx.Line(slog.LevelInfo, msg, "copies", wrote, "skipped", skipped)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// MarkSeen is Tables.MarkSeen for userID in its own transaction.
func (c *Commands) MarkSeen(ctx context.Context, userID string, seq uint64) (Mark, error) {
	var m Mark
	err := c.st.Write(ctx, OpSeen, func(tx *store.Tx) (err error) {
		m, err = c.t.MarkSeen(tx, userID, seq, c.now())
		return err
	})
	return m, err
}

// UndoSeen is Tables.UndoSeen for userID in its own transaction.
func (c *Commands) UndoSeen(ctx context.Context, userID string, undoOf uint64) (Mark, error) {
	var m Mark
	err := c.st.Write(ctx, OpSeen, func(tx *store.Tx) (err error) {
		m, err = c.t.UndoSeen(tx, userID, undoOf)
		return err
	})
	return m, err
}
