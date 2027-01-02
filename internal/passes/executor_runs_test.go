package passes_test

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"os"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/scheduler/v3/trigger"
	"github.com/cplieger/go/sqlitestore"
	sqlitetest "github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

func (f *runsFixture) executor(t *testing.T, run passes.RunFunc) *passes.Executor {
	t.Helper()
	ex := passes.NewExecutor(run, f.st, f.runs)
	startExecutor(t, ex)
	return ex
}

// The run ids of a new store start at 1, in queue order.
func TestExecutor_RunRows(t *testing.T) {
	t.Run("a finished pass's row holds its kind, trigger, start and ok finish", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			ex := f.executor(t, func(context.Context, passes.Request) passes.Outcome {
				time.Sleep(time.Minute)
				return passes.Outcome{OK: true}
			})
			queued := time.Now()
			tk := submit(t, ex, passes.KindFull)
			time.Sleep(2 * time.Minute)
			result(t, tk)
			rec := f.record(t, 1)
			if rec.Kind != passes.KindFull || rec.Trigger != passes.SourceUI || !rec.Queued.Equal(queued) {
				t.Errorf("record = %+v, want a full check from the UI queued at %v", rec, queued)
			}
			if !rec.Started.Equal(queued) || !rec.At.Equal(queued.Add(time.Minute)) || rec.Result != passes.ResultOK {
				t.Errorf("record = %+v, want started at once, finished ok a minute later with a seq", rec)
			}
			if got := ex.LastFinished(); !got.Equal(rec.At) {
				t.Errorf("LastFinished = %v, want the row's finish %v", got, rec.At)
			}
		})
	})

	t.Run("each phase the pass reaches moves its Work, and the finish writes the last", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			var during passes.Phase
			var ex *passes.Executor
			ex = f.executor(t, func(_ context.Context, req passes.Request) passes.Outcome {
				time.Sleep(2 * time.Second)
				req.Reached("catalogue_fetched")
				time.Sleep(3 * time.Second)
				req.Reached("arrs_walked")
				during = ex.Work().Running.Phase
				return passes.Outcome{OK: true}
			})
			tk := submit(t, ex, passes.KindFull)
			time.Sleep(time.Minute)
			result(t, tk)
			if during != "arrs_walked" {
				t.Errorf("phase during the pass = %q, want arrs_walked", during)
			}
			rec := f.record(t, 1)
			if rec.Phase != "arrs_walked" {
				t.Errorf("phase = %q, want the last one reached", rec.Phase)
			}
		})
	})

	for name, tc := range map[string]struct {
		run         passes.RunFunc
		wantResult  passes.Result
		wantReasons []string
		wantLevel   slog.Level
	}{
		"a degraded pass": {
			run: func(context.Context, passes.Request) passes.Outcome {
				return passes.Outcome{OK: true, Reason: "anilist_degraded"}
			},
			wantResult: passes.ResultDegraded, wantReasons: []string{"anilist_degraded"}, wantLevel: slog.LevelInfo,
		},
		"a failed pass": {
			run:        func(context.Context, passes.Request) passes.Outcome { return passes.Outcome{Reason: "walk_failed"} },
			wantResult: passes.ResultFailed, wantReasons: []string{"walk_failed"}, wantLevel: slog.LevelError,
		},
		"a panicking pass": {
			run:        func(context.Context, passes.Request) passes.Outcome { panic("boom") },
			wantResult: passes.ResultFailed, wantReasons: []string{"panic"}, wantLevel: slog.LevelError,
		},
	} {
		t.Run(name+" finishes its row so and logs one pass finished line", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rec := capture.Default(t)
				f := openRuns(t)
				ex := f.executor(t, tc.run)
				tk := submit(t, ex, passes.KindQuick)
				synctest.Wait()
				result(t, tk)
				row := f.record(t, 1)
				if row.Result != tc.wantResult || !slices.Equal(row.Reasons, tc.wantReasons) {
					t.Errorf("row = %s %q, want %s %q", row.Result, row.Reasons, tc.wantResult, tc.wantReasons)
				}
				if n := rec.CountLevel(tc.wantLevel, "scan.pass.finished"); n != 1 {
					t.Errorf("%d pass finished lines at %v, want 1: %v", n, tc.wantLevel, rec.Messages())
				}
			})
		})
	}

	t.Run("a covered request's row is skipped, never started, and moves no deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			gate := make(chan struct{})
			first := true
			ex := f.executor(t, func(context.Context, passes.Request) passes.Outcome {
				if first {
					first = false
					<-gate
				}
				return passes.Outcome{OK: true}
			})
			submit(t, ex, passes.KindQuick)
			synctest.Wait()
			submit(t, ex, passes.KindFull)
			covered := submit(t, ex, passes.KindQuick)
			time.Sleep(time.Minute)
			close(gate)
			synctest.Wait()
			result(t, covered)
			row := f.record(t, 3)
			if row.Result != passes.ResultSkipped || !slices.Equal(row.Reasons, []string{"covered"}) || !row.Started.IsZero() {
				t.Errorf("covered row = %+v, want skipped, covered, never started", row)
			}
			if l := f.latest(t); l.FinishedRun != 2 {
				t.Errorf("latest finished run = %d, want the full check 2", l.FinishedRun)
			}
		})
	})

	t.Run("a request cancelled while queued finishes its row cancelled", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			gate := make(chan struct{})
			ex := f.executor(t, func(context.Context, passes.Request) passes.Outcome {
				<-gate
				return passes.Outcome{OK: true}
			})
			submit(t, ex, passes.KindQuick)
			synctest.Wait()
			queued := submit(t, ex, passes.KindFull)
			if _, err := ex.Cancel(ownerCtx(t), passes.RunID(queued)); err != nil {
				t.Fatalf("Cancel(queued) = %v", err)
			}
			close(gate)
			synctest.Wait()
			if row := f.record(t, 2); row.Result != passes.ResultCancelled || row.Phase != passes.PhaseQueued {
				t.Errorf("row = %+v, want cancelled at phase queued", row)
			}
		})
	})

	t.Run("shutdown ends the running and the queued rows interrupted and moves nothing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			ex := passes.NewExecutor(func(ctx context.Context, req passes.Request) passes.Outcome {
				req.Follow(passes.PipelineFull)
				time.Sleep(time.Second)
				req.Reached(passes.PhaseWalkingSonarr)
				<-ctx.Done()
				req.Reached(passes.PhaseWalkingRadarr)
				return passes.Outcome{OK: true}
			}, f.st, f.runs)
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() {
				defer close(done)
				ex.Run(ctx)
			}()
			submit(t, ex, passes.KindFull)
			time.Sleep(3 * time.Second)
			submit(t, ex, passes.KindQuick)
			cancel()
			ex.Close()
			<-done
			for id, phase := range map[uint64]passes.Phase{1: passes.PhaseWalkingSonarr, 2: passes.PhaseQueued} {
				if row := f.record(t, id); row.Result != passes.ResultInterrupted || row.Phase != phase {
					t.Errorf("run %d = %s at %s, want interrupted at %s", id, row.Result, row.Phase, phase)
				}
			}
			want := []passes.PhaseDuration{
				{Phase: passes.PhaseStarted, Duration: time.Second},
				{Phase: passes.PhaseWalkingSonarr, Duration: 2 * time.Second},
			}
			if rec := f.record(t, 1); !slices.Equal(rec.PhaseDurations(), want) {
				t.Errorf("run 1's phase durations = %v, want %v and no phase after the shutdown", rec.PhaseDurations(), want)
			}
			if l := f.latest(t); l != (passes.Latest{}) {
				t.Errorf("latest = %+v, want zero", l)
			}
		})
	})

	t.Run("a publish a shutdown overtook still reaches publishing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			ex := passes.NewExecutor(func(ctx context.Context, req passes.Request) passes.Outcome {
				req.Follow(passes.PipelineFull)
				req.Reached(passes.PhaseWalkingSonarr)
				<-ctx.Done()
				if !req.Publishing() {
					t.Error("Publishing after a shutdown = false, want true: only Cancel stops a publish")
				}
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
			cancel()
			ex.Close()
			<-done
			if row := f.record(t, 1); row.Result != passes.ResultInterrupted || row.Phase != passes.PhasePublishing || row.Step != (passes.Step{N: 8, Of: 8}) {
				t.Errorf("run 1 = %s at %s %v, want interrupted at publishing, step 8 of 8", row.Result, row.Phase, row.Step)
			}
		})
	})

	t.Run("a poll request's row has trigger poll", func(t *testing.T) {
		capture.Default(t)
		f := openRuns(t)
		ex := f.executor(t, func(context.Context, passes.Request) passes.Outcome { return passes.Outcome{OK: true} })
		sock := serve(t, ex)
		if _, err := trigger.Submit(t.Context(), sock, passes.Request{Kind: passes.KindQuick}, nil); err != nil {
			t.Fatalf("trigger.Submit = %v", err)
		}
		if row := f.record(t, 1); row.Trigger != passes.SourcePoll || row.Result != passes.ResultOK {
			t.Errorf("row = %+v, want an ok run with trigger poll", row)
		}
	})
}

func TestExecutor_FinishInThePublish(t *testing.T) {
	t.Run("the publish's finish is the run's one finish and moves the deadline after its commit", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			lines := capture.Default(t)
			f := openRuns(t)
			var inTx, before time.Time
			var published uint64
			ex := f.executor(t, func(ctx context.Context, req passes.Request) passes.Outcome {
				err := f.st.Write(ctx, opTestPublish, func(tx *store.Tx) error {
					if err := req.FinishIn(tx, &passes.Finish{Result: passes.ResultOK, Counts: passes.Counts{Judged: 7}, Compared: true}); err != nil {
						return err
					}
					inTx = time.Now()
					return nil
				})
				if err != nil {
					t.Errorf("publish: %v", err)
				}
				published = storetest.Rev(t, f.st)
				time.Sleep(time.Second)
				return passes.Outcome{OK: true}
			})
			before = ex.LastFinished()
			tk := submit(t, ex, passes.KindFull)
			time.Sleep(2 * time.Second)
			result(t, tk)
			row := f.record(t, 1)
			if row.Counts.Judged != 7 || !row.Compared || !row.At.Equal(inTx) {
				t.Errorf("row = %+v, want the publish's finish at %v", row, inTx)
			}
			if got := ex.LastFinished(); !got.Equal(inTx) || got.Equal(before) {
				t.Errorf("LastFinished = %v, want the publish's finish %v and not the executor's a second later", got, inTx)
			}
			if got := lines.AttrValuesExact("scan.pass.finished", "stored"); !slices.Equal(got, []string{"true"}) {
				t.Errorf("pass finished lines' stored = %q, want one line, [true]", got)
			}
			if rev := storetest.Rev(t, f.st); rev != published {
				t.Errorf("revision = %d, want the publish's %d: the executor wrote a second finish", rev, published)
			}
		})
	})

	t.Run("a publish that rolls back leaves the executor's own finish", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			capture.Default(t)
			f := openRuns(t)
			refused := errors.New("refused")
			ex := f.executor(t, func(ctx context.Context, req passes.Request) passes.Outcome {
				_ = f.st.Write(ctx, opTestPublish, func(tx *store.Tx) error {
					if err := req.FinishIn(tx, &passes.Finish{Result: passes.ResultOK}); err != nil {
						return err
					}
					return refused
				})
				return passes.Outcome{Reason: "publish-refused"}
			})
			tk := submit(t, ex, passes.KindFull)
			synctest.Wait()
			result(t, tk)
			if row := f.record(t, 1); row.Result != passes.ResultFailed || !slices.Equal(row.Reasons, []string{"publish-refused"}) {
				t.Errorf("row = %+v, want the executor's failed finish", row)
			}
			if ex.LastFullFinished().IsZero() {
				t.Error("LastFullFinished is zero after the executor's finish committed")
			}
		})
	})
}

// passFinished is the one scan.pass.finished line's value for each key, "" for a
// key the line does not carry.
func passFinished(t *testing.T, rec *capture.Recorder, keys ...string) map[string]string {
	t.Helper()
	if n := rec.CountExact("scan.pass.finished"); n != 1 {
		t.Fatalf("%d pass finished lines, want 1: %v", n, rec.Messages())
	}
	got := map[string]string{}
	for _, k := range keys {
		v, _ := rec.AttrValueExact("scan.pass.finished", capture.AttrName(k))
		got[k] = v
	}
	return got
}

var countKeys = []string{"judged", "changed", "states", "items", "failed_items", "specials", "removed", "findings", "upgrades", "optional_upgrades", "manual_review"}

func TestExecutor_PassFinishedLine(t *testing.T) {
	keys := append([]string{"outcome", "result", "reasons", "duration_ms", "skipped_arrs"}, countKeys...)

	t.Run("a published finish names its outcome, duration, skipped arrs and counts", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			rec := capture.Default(t)
			f := openRuns(t)
			ex := f.executor(t, func(ctx context.Context, req passes.Request) passes.Outcome {
				time.Sleep(30 * time.Second)
				req.Reached("catalogue_fetched")
				time.Sleep(time.Minute)
				err := f.st.Write(ctx, opTestPublish, func(tx *store.Tx) error {
					return req.FinishIn(tx, &passes.Finish{
						Result: passes.ResultDegraded, Reasons: []string{"arr-skipped"},
						Skipped:  []passes.Skip{{Arr: "sonarr-anime", Reason: "unreachable"}, {Arr: "radarr", Reason: "unreachable"}},
						Counts:   passes.Counts{Judged: 7, Changed: 2, States: 3, Findings: 4, Items: 9, Specials: 1, Removed: 5},
						Partial:  map[string]int{"sonarr": 2, "radarr": 1},
						Standing: &passes.Standing{Findings: 6, ManualReview: 1, Upgrades: 3, OptionalUpgrades: 2},
						Compared: true,
					})
				})
				if err != nil {
					t.Errorf("publish: %v", err)
				}
				return passes.Outcome{OK: true, Reason: "arr-skipped"}
			})
			tk := submit(t, ex, passes.KindFull)
			time.Sleep(2 * time.Minute)
			result(t, tk)
			want := map[string]string{
				"outcome": "degraded", "result": "", "reasons": "[arr-skipped]", "duration_ms": "90000",
				"skipped_arrs": "[sonarr-anime radarr]",
				"judged":       "7", "changed": "2", "states": "3", "items": "9", "failed_items": "3", "specials": "1", "removed": "5",
				"findings": "6", "upgrades": "3", "optional_upgrades": "2", "manual_review": "1",
			}
			if got := passFinished(t, rec, keys...); !maps.Equal(got, want) {
				t.Errorf("pass finished = %v, want %v", got, want)
			}
		})
	})

	t.Run("a pass that compared nothing names no counts and no skipped arrs", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			rec := capture.Default(t)
			f := openRuns(t)
			ex := f.executor(t, func(context.Context, passes.Request) passes.Outcome {
				time.Sleep(time.Minute)
				return passes.Outcome{OK: true}
			})
			tk := submit(t, ex, passes.KindQuick)
			time.Sleep(2 * time.Minute)
			result(t, tk)
			want := map[string]string{"outcome": "ok", "duration_ms": "60000"}
			for _, k := range keys {
				if _, ok := want[k]; !ok {
					want[k] = ""
				}
			}
			if got := passFinished(t, rec, keys...); !maps.Equal(got, want) {
				t.Errorf("pass finished = %v, want %v", got, want)
			}
		})
	})

	t.Run("a request dropped before it started names no duration", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			rec := capture.Default(t)
			f := openRuns(t)
			gate := make(chan struct{})
			var log runLog
			ex := f.executor(t, gated(&log, gate))
			running := submit(t, ex, passes.KindQuick)
			synctest.Wait()
			queued := submit(t, ex, passes.KindFull)
			if _, err := ex.Cancel(ownerCtx(t), passes.RunID(queued)); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Minute)
			close(gate)
			synctest.Wait()
			result(t, running)
			result(t, queued)
			if got := rec.AttrValuesExact("scan.pass.finished", "outcome"); !slices.Equal(got, []string{"cancelled", "ok"}) {
				t.Errorf("pass finished outcomes = %q, want the dropped request's cancelled at its cancel, then the running pass's ok", got)
			}
			if got := rec.AttrValuesExact("scan.pass.finished", "duration_ms"); !slices.Equal(got, []string{"60000"}) {
				t.Errorf("pass finished durations = %q, want only the running pass's minute", got)
			}
		})
	})
}

func TestExecutor_AFinishThatCannotCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := capture.Default(t)
		var db *sqlitestore.DB
		f := openRuns(t, storetest.File(&db))
		full := false
		ex := f.executor(t, func(context.Context, passes.Request) passes.Outcome {
			if full {
				sqlitetest.RefuseSaves(t, db, errors.New("disk full"))
			}
			return passes.Outcome{OK: true}
		})
		tk := submit(t, ex, passes.KindFull)
		synctest.Wait()
		result(t, tk)
		first := ex.LastFinished()

		full = true
		time.Sleep(time.Hour)
		tk = submit(t, ex, passes.KindFull)
		synctest.Wait()
		result(t, tk)

		if got := ex.LastFinished(); !got.Equal(first) {
			t.Errorf("LastFinished = %v, want %v: a finish the store does not hold moves no deadline", got, first)
		}
		if got := ex.LastFullFinished(); !got.Equal(first) {
			t.Errorf("LastFullFinished = %v, want %v", got, first)
		}
		if got := rec.AttrValuesExact("scan.pass.finished", "stored"); !slices.Equal(got, []string{"true", "false"}) {
			t.Errorf("pass finished lines' stored = %q, want [true false]", got)
		}
		if row := f.record(t, 2); !row.At.IsZero() {
			t.Errorf("run 2 = %+v, want it still open for the next start to close", row)
		}
	})
}

// TestExecutor_NoPassWhileNothingCanBeSaved: the folder of the store goes away. No pass
// begins, however often the timer asks for one, and no line says so beside the store's own.
// Once the folder is back, the next one runs.
func TestExecutor_NoPassWhileNothingCanBeSaved(t *testing.T) {
	rec := capture.Default(t)
	dir := t.TempDir()
	st, err := store.Open(t.Context(), dir, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ran := 0
	ex := passes.NewExecutor(func(context.Context, passes.Request) passes.Outcome { ran++; return passes.Outcome{OK: true} },
		st, passes.New(time.Now, func(s string) string { return s }))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); ex.Run(ctx) }()
	defer func() { cancel(); ex.Close(); <-done }()
	ask := func() (ok bool, reason string) {
		t.Helper()
		ticket, err := ex.Submit(passes.Request{Kind: passes.KindFull, Source: passes.SourceTimer})
		if err != nil {
			t.Fatal(err)
		}
		r := <-ticket.Result()
		return r.OK, r.Reason
	}
	away := store.LiveDir(dir) + ".away"
	if err := os.Rename(store.LiveDir(dir), away); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if ok, reason := ask(); ok || reason != "store_not_saving" {
			t.Errorf("a pass while nothing can be saved = %t %q, want it refused", ok, reason)
		}
	}
	if ran != 0 {
		t.Errorf("%d passes ran while nothing could be saved, want none", ran)
	}
	if n := rec.CountLevel(slog.LevelWarn, "") + rec.CountLevel(slog.LevelError, ""); n != 1 {
		t.Errorf("%d WARN and ERROR lines for three passes that did not run, want the store's one: %v", n, rec.Messages())
	}
	if n := rec.CountLevel(slog.LevelInfo, "scan.pass.finished"); n != 1 || !rec.HasAttr("scan.pass.finished", "outcome", "skipped") || !rec.AttrContains("scan.pass.finished", "reasons", "store_not_saving") {
		t.Errorf("%d INFO lines say that passes of the timer were skipped and why, want one an hour: %v", n, rec.Messages())
	}
	var both []*passes.Ticket
	for range 2 {
		ticket, err := ex.Submit(passes.Request{Kind: passes.KindFull, Source: passes.SourcePoll})
		if err != nil {
			t.Fatal(err)
		}
		both = append(both, ticket)
	}
	for i, ticket := range both {
		if r := <-ticket.Result(); r.OK || r.Reason != "store_not_saving" {
			t.Errorf("request %d of two that waited together = %+v, want each refused", i+1, r)
		}
	}
	if n := rec.CountLevel(slog.LevelInfo, "scan.pass.finished"); n != 3 {
		t.Errorf("%d INFO lines after two more that somebody asked for, want one each: %v", n-1, rec.Messages())
	}
	if err := os.Rename(away, store.LiveDir(dir)); err != nil {
		t.Fatal(err)
	}
	if ok, reason := ask(); !ok || ran != 1 {
		t.Errorf("after the folder is back a pass = %t %q, and %d ran; want it to run", ok, reason, ran)
	}
}

// TestExecutor_NoPassWhoseStartCannotBeSaved: whatever keeps the first row from being written,
// the pass would fetch everything for nothing. One line an hour says so, and the next one runs
// once saves work.
func TestExecutor_NoPassWhoseStartCannotBeSaved(t *testing.T) {
	for name, cause := range map[string]error{"damage": sqlitestore.ErrDamaged, "anything else": errors.New("made-up")} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rec, ran := capture.Default(t), 0
				var db *sqlitestore.DB
				ex := openRuns(t, storetest.File(&db)).executor(t, func(context.Context, passes.Request) passes.Outcome {
					ran++
					return passes.Outcome{OK: true}
				})
				undo := sqlitetest.RefuseSaves(t, db, cause)
				for range 3 {
					tk := submit(t, ex, passes.KindFull)
					synctest.Wait()
					if r := result(t, tk); r.OK || r.Reason != "store_not_saving" {
						t.Errorf("a pass whose start cannot be saved = %+v, want it refused", r)
					}
				}
				if n := rec.CountLevel(slog.LevelWarn, ""); ran != 0 || n != 1 {
					t.Errorf("%d passes ran and %d WARN lines, want none and one: %v", ran, n, rec.Messages())
				}
				undo()
				tk := submit(t, ex, passes.KindFull)
				synctest.Wait()
				if r := result(t, tk); !r.OK || ran != 1 {
					t.Errorf("once saves work a pass = %+v, and %d ran; want it to run", r, ran)
				}
			})
		})
	}
}

// TestExecutor_AHoldIsQuietOnlyWhereSomethingElseRings: nobody hears of a pass whose start cannot be
// saved but by the alerts on the silence, so it leaves no line of a finished pass and no beat, and the
// deadline runs on. Once something stands that has an alert of its own, such as a full disk, each has
// both, and there is no deadline. It counts anew once that is over.
func TestExecutor_AHoldIsQuietOnlyWhereSomethingElseRings(t *testing.T) {
	const due = 3 * time.Hour // of a quick check each half hour
	for name, tc := range map[string]struct {
		cause error
		rings bool
	}{
		"a start that takes too long": {context.DeadlineExceeded, false},
		"a full disk":                 {sqlitestore.ErrFull, true},
		"a disk for reading alone":    {sqlitestore.ErrDisk, true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rec := capture.Default(t)
				var db *sqlitestore.DB
				f, beats, told := openRuns(t, storetest.File(&db)), 0, []time.Time{}
				ex := passes.NewExecutor(func(context.Context, passes.Request) passes.Outcome { return passes.Outcome{OK: true} },
					f.st, f.runs, passes.WithBeat(func() { beats++ }), passes.WithHold(func() { told = append(told, time.Now()) }))
				startExecutor(t, ex)
				cadence := passes.NewCadenceSource(passes.Scheduled(30*time.Minute), time.Time{})
				ask := func() {
					t.Helper()
					tk := submit(t, ex, passes.KindQuick)
					synctest.Wait()
					result(t, tk)
				}
				ask()
				last := time.Now()
				undo := sqlitetest.RefuseSaves(t, db, tc.cause)
				time.AfterFunc(73*time.Minute, func() { ex.Weigh(t.Context()) })
				for range 3 {
					time.Sleep(70 * time.Minute)
					ask()
				}
				if tc.rings != (len(told) == 1) || tc.rings && !told[0].Equal(last.Add(73*time.Minute)) {
					t.Errorf("a hold began at %v, want the look 3 minutes after the first start that failed: %t", told, tc.rings)
				}
				lines, want, deadline := rec.CountLevel(slog.LevelInfo, "scan.pass.finished"), 1, last.Add(due)
				if tc.rings {
					want, deadline = 3, time.Time{} // the first comes before the disk counts as full
				}
				if lines != want || beats != want {
					t.Errorf("three starts that could not be saved after one good pass: %d lines and %d beats, want %d of each: %v", lines, beats, want, rec.Messages())
				}
				if got := ex.Deadline(cadence); !got.Equal(deadline) || ex.Overdue(cadence, time.Now()) == tc.rings {
					t.Errorf("the deadline is %v, and overdue %t; want %v and %t", got, ex.Overdue(cadence, time.Now()), deadline, !tc.rings)
				}
				undo()
				time.Sleep(2 * time.Minute) // in which the store tries the disk itself
				ex.Weigh(t.Context())
				if tc.rings {
					deadline = time.Now().Add(due)
				}
				if got := ex.Deadline(cadence); !got.Equal(deadline) || ex.Overdue(cadence, time.Now()) == tc.rings {
					t.Errorf("once saves go through again the deadline is %v, want %v", got, deadline)
				}
				if n := len(told); tc.rings != (n == 2) {
					t.Errorf("%d times the deadline ceased or began to count, want both: %t", n, tc.rings)
				}
				ask()
				if got := ex.Deadline(cadence); !got.Equal(time.Now().Add(due)) {
					t.Errorf("after the next pass the deadline is %v, want it to count from that", got)
				}
			})
		})
	}
}

// A restart counts from the last finish runs_latest holds, not from the start.
func TestExecutor_LoadsRunsLatest(t *testing.T) {
	f := openRuns(t)
	boot := time.Now().Truncate(time.Millisecond)
	full := f.ran(t, passes.KindFull, passes.ResultOK, boot.Add(-2*time.Hour))
	f.ran(t, passes.KindQuick, passes.ResultOK, boot.Add(-time.Hour))
	ex := passes.NewExecutor(func(context.Context, passes.Request) passes.Outcome { return passes.Outcome{OK: true} }, f.st, f.runs)

	if got := ex.LastCompletedFull(); !got.Equal(boot.Add(-2 * time.Hour)) {
		t.Errorf("LastCompletedFull = %v, want run %d's finish", got, full)
	}
	t.Run("scheduled", func(t *testing.T) {
		got := ex.Deadline(passes.NewCadenceSource(passes.Scheduled(15*time.Minute), time.Time{}))
		if want := boot.Add(-time.Hour + 3*time.Hour); !got.Equal(want) {
			t.Errorf("Deadline = %v, want %v (the stored last finish + the 3-hour floor)", got, want)
		}
	})
	t.Run("trigger-only", func(t *testing.T) {
		got := ex.Deadline(passes.NewCadenceSource(passes.TriggerOnly(), time.Time{}))
		if want := boot.Add(-2*time.Hour + 27*time.Hour); !got.Equal(want) {
			t.Errorf("Deadline = %v, want %v (the stored last full check + 27h)", got, want)
		}
	})
}

func TestRunTimer_FirstPass(t *testing.T) {
	for name, tc := range map[string]struct {
		cadence passes.Cadence
		first   passes.Kind
		want    []passes.Kind
	}{
		"a re-evaluate under TriggerOnly runs":       {passes.TriggerOnly(), passes.KindReevaluate, []passes.Kind{passes.KindReevaluate}},
		"a quick check under TriggerOnly runs none":  {passes.TriggerOnly(), passes.KindQuick, nil},
		"a quick check on a schedule runs":           {passes.Scheduled(time.Hour), passes.KindQuick, []passes.Kind{passes.KindQuick}},
		"a full check runs whatever fullDue answers": {passes.Scheduled(time.Hour), passes.KindFull, []passes.Kind{passes.KindFull}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				capture.Default(t)
				var log runLog
				ex := newExecutor(t, func(_ context.Context, req passes.Request) passes.Outcome {
					log.add(req)
					return passes.Outcome{OK: true}
				})
				startExecutor(t, ex)
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() {
					defer close(done)
					passes.RunTimer(ctx, passes.NewCadenceSource(tc.cadence, time.Time{}), ex, func() (due, repeat bool) { return false, false }, passes.Request{Kind: tc.first, Source: passes.SourceTimer})
				}()
				time.Sleep(time.Minute)
				cancel()
				<-done
				if got := log.kinds(); !slices.Equal(got, tc.want) {
					t.Errorf("the start submitted %v, want %v", got, tc.want)
				}
			})
		})
	}
}
