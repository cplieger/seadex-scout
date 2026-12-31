package store_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

func TestCare(t *testing.T) {
	rec := capture.Default(t)
	st := storetest.Open(t)
	storetest.Write(t, st, func(tx *store.Tx) error {
		_, err := tx.Exec(`with recursive n(i) as (select 1 union all select i + 1 from n where i < 2500)
			insert into runs (id, kind, finished_at, body) select i, 'quick', i, '{}' from n`)
		return err
	})
	beats := 0
	st.Retain("broken", func(*store.Tx, time.Time) (bool, error) { return true, errors.New("mine") })
	st.Retain("runs", store.Prune("delete from runs where id in (select id from runs where finished_at > ? and finished_at < ? limit ?)",
		func(_ *store.ReadTx, now time.Time) (from, to time.Time, err error) {
			return time.UnixMilli(10), now, nil
		}))
	st.Retain("nothing", store.Prune("delete from runs where finished_at > ? and finished_at < ? limit ?",
		func(*store.ReadTx, time.Time) (from, to time.Time, err error) { return from, to, nil }))
	st.RunCare(t.Context(), time.UnixMilli(2401), func() { beats++ })
	if n := storetest.Count(t, st, "runs", ""); n != 110 || beats != 1+3+1 {
		t.Errorf("%d runs left after %d writes, want 110 after 5", n, beats)
	}
	if rec.CountLevel(slog.LevelWarn, "store retention failed") != 1 {
		t.Errorf("lines %v", rec.Messages())
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	st.RunCare(ended, time.UnixMilli(5000), func() { t.Error("a write after the end") })
}

func TestCheck(t *testing.T) {
	st := storetest.Open(t)
	if faults, err := st.Check(t.Context()); err != nil || len(faults) != 0 || len(st.Conditions(t.Context())) != 0 {
		t.Errorf("Check of a sound store = %v, %v, conditions %+v", faults, err, st.Conditions(t.Context()))
	}
}
