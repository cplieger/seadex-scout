package storetest

import (
	"context"
	"testing"

	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Save saves v as section s over whatever st holds, with the secrets given as name and
// text in turn, and nothing that follows from it.
func Save[T any](t testing.TB, st *store.Store, s *settings.Section[T], v T, secrets ...string) (saved settings.Stored[T]) {
	t.Helper()
	Write(t, st, func(tx *store.Tx) (err error) {
		ctx, q := tx.Read().SQL()
		saved, err = SaveIn(ctx, q, s, v, secrets...)
		return err
	})
	return saved
}

// SaveIn is Save in a save that runs already.
func SaveIn[T any](ctx context.Context, tx *sqlitestore.Tx, s *settings.Section[T], v T, secrets ...string) (settings.Stored[T], error) {
	old, err := s.Stored(ctx, tx)
	if err != nil {
		return old, err
	}
	in := settings.Input[T]{Tag: old.Tag, Value: v, Secrets: map[string]settings.SecretChange{}}
	for i := 0; i+1 < len(secrets); i += 2 {
		in.Secrets[secrets[i]] = settings.Replace(masked.NewSecret(secrets[i+1]))
	}
	return s.Set(ctx, tx, "test", in)
}
