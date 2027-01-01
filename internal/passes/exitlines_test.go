package passes_test

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/sqlitestore"
	sqlitetest "github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// runExit is the scan.pass.finished line a run's end must write: its outcome,
// its reasons, and stored ("" where the line's writer names none).
type runExit struct {
	outcome passes.Result
	stored  string
	reasons []string
}

// exitLevel is the level of a run's end line: WARN when interrupted,
// ERROR when failed, INFO for every other outcome, a degraded one included.
func exitLevel(r passes.Result) slog.Level {
	switch r {
	case passes.ResultInterrupted:
		return slog.LevelWarn
	case passes.ResultFailed:
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// wantOneExitLine fails t unless each run in want wrote exactly one pass
// finished line, as want says, and no other run wrote one.
func wantOneExitLine(t *testing.T, rec *capture.Recorder, want map[uint64]runExit) {
	t.Helper()
	lines := map[uint64][]slog.Record{}
	for _, r := range rec.Records() {
		if r.Message != "scan.pass.finished" {
			continue
		}
		attrs := map[string]string{}
		r.Attrs(func(a slog.Attr) bool {
			attrs[a.Key] = a.Value.String()
			return true
		})
		id, err := strconv.ParseUint(attrs["run_id"], 10, 64)
		if err != nil {
			t.Errorf("pass finished %v names no run_id", attrs)
			continue
		}
		lines[id] = append(lines[id], r)
	}
	for id := range lines {
		if _, ok := want[id]; !ok {
			t.Errorf("run %d wrote %d pass finished lines, want none", id, len(lines[id]))
		}
	}
	for id, w := range want {
		if len(lines[id]) != 1 {
			t.Errorf("run %d wrote %d pass finished lines, want exactly 1", id, len(lines[id]))
			continue
		}
		r := lines[id][0]
		attrs := map[string]string{}
		r.Attrs(func(a slog.Attr) bool {
			attrs[a.Key] = a.Value.String()
			return true
		})
		if attrs["outcome"] != string(w.outcome) || r.Level != exitLevel(w.outcome) {
			t.Errorf("run %d's line = %v outcome %q, want %v outcome %q", id, r.Level, attrs["outcome"], exitLevel(w.outcome), w.outcome)
		}
		if w.stored != "" && attrs["stored"] != w.stored {
			t.Errorf("run %d's line stored = %q, want %q", id, attrs["stored"], w.stored)
		}
		if got, want := attrs["reasons"], reasonsAttr(w.reasons); got != want {
			t.Errorf("run %d's line reasons = %q, want %q", id, got, want)
		}
	}
}

// reasonsAttr is a reasons attribute as the recorder renders it, "" for none.
func reasonsAttr(rs []string) string {
	if len(rs) == 0 {
		return ""
	}
	return slog.AnyValue(rs).String()
}

// quickRun scripts one quick check through run.
func quickRun(run passes.RunFunc) func(t *testing.T) *capture.Recorder {
	return func(t *testing.T) *capture.Recorder {
		rec := capture.Default(t)
		ex := openRuns(t).executor(t, run)
		tk := submit(t, ex, passes.KindQuick)
		synctest.Wait()
		result(t, tk)
		return rec
	}
}

// TestEveryLoopExitLogs scripts each way a run can end and
// checks that every one writes exactly one scan.pass.finished line at its
// outcome's level, stored=false when its finish could not commit.
func TestEveryLoopExitLogs(t *testing.T) {
	ok, stored := runExit{outcome: passes.ResultOK, stored: "true"}, "true"
	for name, tc := range map[string]struct {
		script func(t *testing.T) *capture.Recorder
		want   map[uint64]runExit
	}{
		"an ok pass": {
			script: quickRun(func(context.Context, passes.Request) passes.Outcome { return passes.Outcome{OK: true} }),
			want:   map[uint64]runExit{1: ok},
		},
		"a degraded pass": {
			script: quickRun(func(context.Context, passes.Request) passes.Outcome {
				return passes.Outcome{OK: true, Reason: "anilist_degraded"}
			}),
			want: map[uint64]runExit{1: {outcome: passes.ResultDegraded, stored: stored, reasons: []string{"anilist_degraded"}}},
		},
		"a failed pass": {
			script: quickRun(func(context.Context, passes.Request) passes.Outcome { return passes.Outcome{Reason: "walk_failed"} }),
			want:   map[uint64]runExit{1: {outcome: passes.ResultFailed, stored: stored, reasons: []string{"walk_failed"}}},
		},
		"a panicking pass": {
			script: quickRun(func(context.Context, passes.Request) passes.Outcome { panic("boom") }),
			want:   map[uint64]runExit{1: {outcome: passes.ResultFailed, stored: stored, reasons: []string{"panic"}}},
		},
		"a pass whose publish stores its finish": {
			script: func(t *testing.T) *capture.Recorder {
				rec := capture.Default(t)
				f := openRuns(t)
				ex := f.executor(t, func(ctx context.Context, req passes.Request) passes.Outcome {
					err := f.st.Write(ctx, opTestPublish, func(tx *store.Tx) error {
						return req.FinishIn(tx, &passes.Finish{Result: passes.ResultOK, Compared: true})
					})
					if err != nil {
						t.Errorf("publish: %v", err)
					}
					return passes.Outcome{OK: true}
				})
				tk := submit(t, ex, passes.KindFull)
				synctest.Wait()
				result(t, tk)
				return rec
			},
			want: map[uint64]runExit{1: ok},
		},
		"a finish whose commit fails": {
			script: func(t *testing.T) *capture.Recorder {
				rec := capture.Default(t)
				var db *sqlitestore.DB
				ex := openRuns(t, storetest.File(&db)).executor(t, func(context.Context, passes.Request) passes.Outcome {
					sqlitetest.RefuseSaves(t, db, errors.New("disk full"))
					return passes.Outcome{OK: true}
				})
				tk := submit(t, ex, passes.KindQuick)
				synctest.Wait()
				result(t, tk)
				return rec
			},
			want: map[uint64]runExit{1: {outcome: passes.ResultOK, stored: "false"}},
		},
		"a pass cancelled while it runs": {
			script: func(t *testing.T) *capture.Recorder {
				rec := capture.Default(t)
				ex := openRuns(t).executor(t, func(ctx context.Context, _ passes.Request) passes.Outcome {
					<-ctx.Done()
					return passes.Outcome{OK: true}
				})
				tk := submit(t, ex, passes.KindFull)
				synctest.Wait()
				if _, err := ex.Cancel(ownerCtx(t), passes.RunID(tk)); err != nil {
					t.Fatalf("Cancel = %v", err)
				}
				synctest.Wait()
				result(t, tk)
				return rec
			},
			want: map[uint64]runExit{1: {outcome: passes.ResultCancelled, stored: stored}},
		},
		"a request cancelled while queued": {
			script: func(t *testing.T) *capture.Recorder {
				rec := capture.Default(t)
				gate := make(chan struct{})
				var log runLog
				ex := openRuns(t).executor(t, gated(&log, gate))
				submit(t, ex, passes.KindQuick)
				synctest.Wait()
				queued := submit(t, ex, passes.KindFull)
				if _, err := ex.Cancel(ownerCtx(t), passes.RunID(queued)); err != nil {
					t.Fatalf("Cancel = %v", err)
				}
				close(gate)
				synctest.Wait()
				return rec
			},
			want: map[uint64]runExit{1: ok, 2: {outcome: passes.ResultCancelled, stored: stored}},
		},
		"a request a full check covers": {
			script: func(t *testing.T) *capture.Recorder {
				rec := capture.Default(t)
				gate := make(chan struct{})
				first := true
				ex := openRuns(t).executor(t, func(context.Context, passes.Request) passes.Outcome {
					if first {
						first = false
						<-gate
					}
					return passes.Outcome{OK: true}
				})
				submit(t, ex, passes.KindQuick)
				synctest.Wait()
				submit(t, ex, passes.KindFull)
				submit(t, ex, passes.KindQuick)
				close(gate)
				synctest.Wait()
				return rec
			},
			want: map[uint64]runExit{1: ok, 2: ok, 3: {outcome: passes.ResultSkipped, stored: stored, reasons: []string{"covered"}}},
		},
		"a shutdown during a pass with another queued": {
			script: func(t *testing.T) *capture.Recorder {
				rec := capture.Default(t)
				f := openRuns(t)
				ex := passes.NewExecutor(func(ctx context.Context, _ passes.Request) passes.Outcome {
					<-ctx.Done()
					return passes.Outcome{OK: true}
				}, f.st, f.runs)
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() {
					defer close(done)
					ex.Run(ctx)
				}()
				submit(t, ex, passes.KindFull)
				synctest.Wait()
				submit(t, ex, passes.KindQuick)
				cancel()
				ex.Close()
				<-done
				return rec
			},
			want: map[uint64]runExit{
				1: {outcome: passes.ResultInterrupted, stored: stored},
				2: {outcome: passes.ResultInterrupted, stored: stored},
			},
		},
		"a run the last process left open, closed by the next start": {
			script: func(t *testing.T) *capture.Recorder {
				f := openRuns(t)
				f.open(t, passes.KindFull, time.Now(), time.Now())
				rec := capture.Default(t)
				f.write(t, f.runs.CloseInterrupted)
				return rec
			},
			want: map[uint64]runExit{1: {outcome: passes.ResultInterrupted}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rec := tc.script(t)
				wantOneExitLine(t, rec, tc.want)
			})
		})
	}
}
