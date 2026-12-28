package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/cplieger/go/sqlitestore"
)

// Reset puts a new, empty store in the place of the one in dir, for `store
// reset`, and returns where the old one's folder lies now, "" when there was
// none. A running daemon gives ErrLocked and changes nothing.
func Reset(ctx context.Context, dir string, o Options) (aside string, err error) { //nolint:gocritic // hugeParam: like Open
	c := config(dir, &o)
	// The open store keeps every other process out while its folder moves.
	set, err := sqlitestore.Open(ctx, c)
	if errors.Is(err, sqlitestore.ErrLocked) {
		return "", err
	}
	if _, serr := os.Stat(c.Dir); serr == nil {
		aside = filepath.Join(dir, "sqlite-live."+o.now().UTC().Format(time.RFC3339)+".old")
		if rerr := os.Rename(c.Dir, aside); rerr != nil {
			return "", errors.Join(fmt.Errorf("store: move the store aside: %w", rerr), closeSet(ctx, set))
		}
	}
	if merr := errors.Join(closeSet(ctx, set), os.MkdirAll(c.Dir, 0o700)); merr != nil {
		return aside, merr
	}
	if set, err = sqlitestore.Create(ctx, c); err != nil {
		return aside, fmt.Errorf("store: make a new store: %w", err)
	}
	return aside, set.Close(ctx)
}

func closeSet(ctx context.Context, set *sqlitestore.Set) error {
	if set == nil {
		return nil
	}
	return set.Close(ctx)
}
