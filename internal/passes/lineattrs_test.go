package passes_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/sqlitestore"
	sqlitetest "github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

var opTestWork = store.Op{Name: "test.work"}

func TestPassLinesNameScoutAndTheirRun(t *testing.T) {
	t.Run("a write on the pass's context names scout and the pass's run", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			rec := capture.Default(t)
			f := openRuns(t)
			ex := f.executor(t, func(ctx context.Context, _ passes.Request) passes.Outcome {
				err := f.st.Write(ctx, opTestWork, func(tx *store.Tx) error {
					tx.Log().Info("pass work")
					return nil
				})
				return passes.Outcome{OK: err == nil}
			})
			tk := submit(t, ex, passes.KindFull)
			synctest.Wait()
			result(t, tk)
			if got, _ := rec.AttrValueExact("pass work", "actor"); got != "scout" {
				t.Errorf("actor = %q, want scout", got)
			}
			if got, _ := rec.AttrValueExact("pass work", "run_id"); got != "1" {
				t.Errorf("run_id = %q, want 1", got)
			}
		})
	})

	t.Run("the executor's pass finished names scout and its run once", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			rec := capture.Default(t)
			f := openRuns(t)
			ex := f.executor(t, func(context.Context, passes.Request) passes.Outcome { return passes.Outcome{OK: true} })
			tk := submit(t, ex, passes.KindQuick)
			synctest.Wait()
			result(t, tk)
			tk = submit(t, ex, passes.KindQuick)
			synctest.Wait()
			result(t, tk)
			if got := rec.AttrValuesExact("scan.pass.finished", "run_id"); !slices.Equal(got, []string{"1", "2"}) {
				t.Errorf("run_id = %q, want [1 2]", got)
			}
			if got := rec.AttrValuesExact("scan.pass.finished", "actor"); !slices.Equal(got, []string{"scout", "scout"}) {
				t.Errorf("actor = %q, want scout on each", got)
			}
			if got := rec.AttrValuesExact("scan.pass.finished", "run"); len(got) != 0 {
				t.Errorf("run = %q, want no second run attribute", got)
			}
		})
	})

	t.Run("a publish's own pass finished names its run", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			rec := capture.Default(t)
			f := openRuns(t)
			ex := f.executor(t, func(ctx context.Context, req passes.Request) passes.Outcome {
				err := f.st.Write(ctx, opTestWork, func(tx *store.Tx) error {
					return req.FinishIn(tx, &passes.Finish{Result: passes.ResultOK})
				})
				return passes.Outcome{OK: err == nil}
			})
			tk := submit(t, ex, passes.KindFull)
			synctest.Wait()
			result(t, tk)
			if got := rec.AttrValuesExact("scan.pass.finished", "run_id"); !slices.Equal(got, []string{"1"}) {
				t.Errorf("run_id = %q, want [1]", got)
			}
		})
	})

	t.Run("a pass finished the store could not hold still names scout and its run", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			rec := capture.Default(t)
			var db *sqlitestore.DB
			ex := openRuns(t, storetest.File(&db)).executor(t, func(context.Context, passes.Request) passes.Outcome {
				sqlitetest.RefuseSaves(t, db, errors.New("disk full"))
				return passes.Outcome{OK: true}
			})
			tk := submit(t, ex, passes.KindQuick)
			synctest.Wait()
			result(t, tk)
			if got := rec.AttrValuesExact("scan.pass.finished", "stored"); !slices.Equal(got, []string{"false"}) {
				t.Fatalf("stored = %q, want one unstored line", got)
			}
			if got, _ := rec.AttrValueExact("scan.pass.finished", "run_id"); got != "1" {
				t.Errorf("run_id = %q, want 1", got)
			}
			if got, _ := rec.AttrValueExact("scan.pass.finished", "actor"); got != "scout" {
				t.Errorf("actor = %q, want scout", got)
			}
		})
	})
}
