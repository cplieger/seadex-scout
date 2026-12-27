package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrcmd"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
	"go.etcd.io/bbolt"
)

// The crash child is this test binary re-executed with these set: TestMain
// runs runCrashChild instead of the tests.
const (
	crashPointEnv = "SEADEX_SCOUT_TEST_CRASH_POINT"
	crashPathEnv  = "SEADEX_SCOUT_TEST_CRASH_PATH"
)

const (
	crashOpenStarted = "crash child: open started"
	crashOpened      = "crash child: opened"
	crashLine        = "crash child: the committed write's line"
)

// The crash points.
const (
	pointCommit    = "commit"
	pointLines     = "lines"
	pointOpenReset = "open-reset"
	pointStart     = "start"
	pointPrune     = "prune"
	pointRestored  = "restored-start"
	// pointCorruptOpen kills the child after an Open that reset a corrupt
	// derived namespace, before its start transaction.
	pointCorruptOpen = "corrupt-open"
	// The publish points kill a composed daemon inside a full check's
	// publish, before its commit or between the commit and its lines.
	pointPublish      = "publish"
	pointPublishLines = "publish-lines"
	// The grab points kill the child at the commit of a grab's answer: a
	// lone attempt's, or the second copy's of a three-copy batch.
	pointGrab  = "grab-answer"
	pointBatch = "batch"
	// The seed points kill a composed daemon's first start at the commit of
	// its v2 seed, or between that commit and its lines.
	pointSeed      = "seed"
	pointSeedLines = "seed-lines"
)

var opGrabAnswer = store.Op{Name: "test.grab.answer", Kind: store.KindAction}

// crashSession is the durable test row that stands for a session record:
// the restore steps of the crash child and of TestRestore delete it.
const crashSession = 7

// deleteSession is a RestoreSteps.DeleteSessions over crashSession.
func deleteSession(h *harness) func(tx *store.Tx) error {
	return func(tx *store.Tx) error {
		_, err := h.durable.Delete(tx.Tx, crashSession)
		return err
	}
}

// crashRows is how many derived rows the fixture holds: a reset over a
// 2,000-copy library.
const crashRows = 2000

func killSelf() {
	_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	time.Sleep(time.Hour)
}

// runCrashChild opens the harness store at path and runs to point, where it
// is killed with SIGKILL, by itself or by the parent.
func runCrashChild(point, path string) int {
	ctx := context.Background()
	var o harnessOptions
	switch point {
	case pointPublish, pointPublishLines:
		return runPublishCrashChild(point, path)
	case pointGrab, pointBatch:
		return runGrabCrashChild(point, path)
	case pointSeed, pointSeedLines:
		return runSeedCrashChild(point, path)
	case pointCommit:
		o.commitFault = killAtOp(opTestPublish.Name)
	case pointLines:
		o.beforeLines = func(ctx context.Context) {
			if op, _ := store.OpOf(ctx); op == opTestPublish.Name {
				killSelf()
			}
		}
	case pointOpenReset:
		o.derivedVersion = 2
		o.openStarted = func() { fmt.Println(crashOpenStarted) }
	case pointStart:
		o.derivedVersion = 2
		o.commitFault = killAtOp(store.OpStartClose.Name)
	case pointRestored:
		o.commitFault = killAtOp(store.OpStartClose.Name)
	case pointCorruptOpen:
	case pointPrune:
		o.pruneDerived = true
		o.commitFault = killAtOp(store.OpCarePrune.Name)
	default:
		fmt.Fprintln(os.Stderr, "unknown crash point", point)
		return 2
	}
	h, err := tryOpenHarness(path, o)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open:", err)
		return 1
	}
	if point == pointOpenReset {
		fmt.Println(crashOpened)
		time.Sleep(time.Hour)
	}
	if point == pointCorruptOpen {
		killSelf()
	}
	switch point {
	case pointStart:
		err := h.st.Start(ctx, store.RestoreSteps{})
		fmt.Fprintln(os.Stderr, "the start transaction committed:", err)
		return 1
	case pointRestored:
		err := h.st.Start(ctx, store.RestoreSteps{DeleteSessions: deleteSession(h)})
		fmt.Fprintln(os.Stderr, "the start transaction committed:", err)
		return 1
	case pointPrune:
		h.st.RunCare(ctx, store.Hourly, time.Now(), func() {})
		fmt.Fprintln(os.Stderr, "the prune committed")
		return 1
	}
	err = h.st.Write(ctx, opTestPublish, func(tx *store.Tx) error {
		seq, err := tx.Seq()
		if err != nil {
			return err
		}
		tx.Line(slog.LevelInfo, crashLine)
		for k := uint64(1); k <= crashRows; k++ {
			if err := h.derived.Put(tx.Tx, k, &harnessRow{Seq: seq, N: int(k)}); err != nil {
				return err
			}
		}
		return nil
	})
	fmt.Fprintln(os.Stderr, "the crash point was never reached:", err)
	return 1
}

// killAtOp is a CommitFault that kills the child at a commit of op.
func killAtOp(op string) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		if got, _ := store.OpOf(ctx); got == op {
			killSelf()
		}
		return nil
	}
}

// childGORACE is the GORACE entry for a re-exec'd test binary: a race-built
// child that exits 0 sleeps atexit_sleep_ms (1 s by default) first, so it is
// zeroed after the parent's own options
// (https://go.dev/doc/articles/race_detector#Options).
func childGORACE() string {
	return "GORACE=" + strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0")
}

// crashChild starts the child at point over path.
func crashChild(t *testing.T, point, path string) (*exec.Cmd, io.Reader, *bytes.Buffer) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), crashPointEnv+"="+point, crashPathEnv+"="+path, childGORACE())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return cmd, stdout, &stderr
}

func wantKilled(t *testing.T, cmd *exec.Cmd, stderr *bytes.Buffer) {
	t.Helper()
	err := cmd.Wait()
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("crash child exited %v, want SIGKILL; stderr:\n%s", err, stderr)
	}
	if ws, ok := ee.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
		t.Fatalf("crash child ended %v, want SIGKILL; stderr:\n%s", err, stderr)
	}
	awaitChildUnlock(t, cmd)
}

// awaitChildUnlock waits until the killed child's store file is unlocked.
// Reaping does not order the release of a killed writer's flock: on ZFS the
// lock was seen held for up to 90 ms after Wait returned, and the parent's
// try-once Open answered ErrLocked.
func awaitChildUnlock(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	var path string
	for _, e := range cmd.Env {
		if v, ok := strings.CutPrefix(e, crashPathEnv+"="); ok {
			path = v
		}
	}
	if path == "" {
		t.Fatalf("crash child env has no %s", crashPathEnv)
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	deadline := time.Now().Add(10 * time.Second)
	for syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		if time.Now().After(deadline) {
			t.Fatalf("%s is still locked 10 s after its child was killed", path)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
}

// fillCrashFixture writes crashRows derived rows and one durable row in one
// publish, closes the store, and returns the publish's seq.
func fillCrashFixture(t *testing.T, path string) uint64 {
	t.Helper()
	h, err := tryOpenHarness(path, harnessOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer h.close(t)
	keys := make([]uint64, crashRows)
	for i := range keys {
		keys[i] = uint64(i + 1)
	}
	seqs, err := h.write(t.Context(), opTestPublish, keys...)
	if err != nil {
		t.Fatal(err)
	}
	return seqs[0]
}

// derivedSeqs counts the derived rows by the seq they hold.
func derivedSeqs(t *testing.T, h *harness) map[uint64]int {
	t.Helper()
	out := map[uint64]int{}
	err := h.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		return h.derived.Scan(r, bolttable.Range{}, func(_ uint64, v *harnessRow) (bool, error) {
			out[v.Seq]++
			return true, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCrashPoints(t *testing.T) {
	t.Run("a kill before the commit keeps the previous write whole", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "seadex-scout.db")
		before := fillCrashFixture(t, path)
		cmd, _, stderr := crashChild(t, pointCommit, path)
		wantKilled(t, cmd, stderr)

		h := openHarness(t, path, harnessOptions{})
		if got := derivedSeqs(t, h); len(got) != 1 || got[before] != crashRows {
			t.Errorf("derived rows by seq = %v, want all %d at the previous write's %d", got, crashRows, before)
		}
	})

	t.Run("a kill between a commit and its lines keeps the commit and writes no line", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "seadex-scout.db")
		before := fillCrashFixture(t, path)
		cmd, _, stderr := crashChild(t, pointLines, path)
		wantKilled(t, cmd, stderr)

		h := openHarness(t, path, harnessOptions{})
		got := derivedSeqs(t, h)
		for seq, n := range got {
			if len(got) != 1 || seq <= before || n != crashRows {
				t.Errorf("derived rows by seq = %v, want all %d at one seq above %d", got, crashRows, before)
				break
			}
		}
		if strings.Contains(stderr.String(), crashLine) {
			t.Errorf("the killed child wrote its line:\n%s", stderr)
		}
	})

	t.Run("a kill at a random point of a derived reset in Open", func(t *testing.T) {
		fixture := filepath.Join(t.TempDir(), "fixture.db")
		fillCrashFixture(t, fixture)
		full := openResetDuration(t, fixture)
		for seed := range uint64(12) {
			t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "seadex-scout.db")
				copyFile(t, fixture, path)
				// The reset is the open's first part, so the draw is
				// skewed toward the announcement.
				u := rand.New(rand.NewPCG(seed, 0)).Float64()
				delay := time.Duration(u * u * float64(full))
				cmd, stdout, stderr := crashChild(t, pointOpenReset, path)
				lines := bufio.NewScanner(stdout)
				if !lines.Scan() || lines.Text() != crashOpenStarted {
					t.Fatalf("the child did not announce its open; stderr:\n%s", stderr)
				}
				time.Sleep(delay)
				if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
					t.Fatal(err)
				}
				go func() { _, _ = io.Copy(io.Discard, stdout) }()
				wantKilled(t, cmd, stderr)

				h := openHarness(t, path, harnessOptions{derivedVersion: 2})
				t.Logf("killed %v into a %v open; the reopen reset %d namespaces", delay, full, len(h.st.OpenReport().Reset))
				if r := h.st.OpenReport().Reset; len(r) > 1 || len(r) == 1 && r[0].Name != harnessDerivedNS.Name {
					t.Errorf("the reopen reset %+v, want nothing or the derived namespace alone", r)
				}
				if got := derivedSeqs(t, h); len(got) != 0 {
					t.Errorf("derived rows after the reset = %v, want none", got)
				}
				if _, ok := durableRow(t, h); !ok {
					t.Error("the durable row is gone")
				}
				h.reopen(t, harnessOptions{derivedVersion: 2})
				if r := h.st.OpenReport().Reset; len(r) != 0 {
					t.Errorf("a second reopen still reset %+v", r)
				}
				if olds, _ := filepath.Glob(path + ".*.old"); len(olds) > 2 {
					t.Errorf(".old copies = %v, want at most 2", olds)
				}
			})
		}
	})

	t.Run("a kill inside the start transaction keeps the reset", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "seadex-scout.db")
		fillCrashFixture(t, path)
		cmd, _, stderr := crashChild(t, pointStart, path)
		wantKilled(t, cmd, stderr)

		h := openHarness(t, path, harnessOptions{derivedVersion: 2})
		if r := h.st.OpenReport().Reset; len(r) != 0 {
			t.Errorf("the reopen reset %+v again, want nothing: the killed child's Open completed the reset", r)
		}
		if got := derivedSeqs(t, h); len(got) != 0 {
			t.Errorf("derived rows after the reset = %v, want none", got)
		}
		if _, ok := durableRow(t, h); !ok {
			t.Error("the durable row is gone")
		}
		if olds, _ := filepath.Glob(path + ".*.old"); len(olds) != 1 {
			t.Errorf(".old copies = %v, want the reset's one", olds)
		}
		if err := h.st.Start(t.Context(), store.RestoreSteps{}); err != nil {
			t.Fatalf("Start: %v", err)
		}
	})

	t.Run("a kill between an open's corrupt-row reset and its start leaves the namespace reset and writes nothing", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "seadex-scout.db")
		fillCrashFixture(t, path)
		before := bucketLines(dumpFile(t, path), bucketOf(store.MetaStore))
		corruptLiveRow(t, path, `"n":1999}`)
		cmd, _, stderr := crashChild(t, pointCorruptOpen, path)
		wantKilled(t, cmd, stderr)
		if got := bucketLines(dumpFile(t, path), bucketOf(store.MetaStore)); got != before {
			t.Errorf("meta.store after the killed start = %s, want %s unchanged", got, before)
		}

		rec := capture.Default(t)
		h := openHarness(t, path, harnessOptions{})
		if got := derivedSeqs(t, h); len(got) != 0 {
			t.Errorf("derived rows after the reopen = %v, want none", got)
		}
		if n := rec.Count("store namespace reset after a corrupt row"); n != 0 {
			t.Errorf("corrupt-row resets at the reopen = %d, want none: the killed open already reset it", n)
		}
		if err := h.st.Start(t.Context(), store.RestoreSteps{}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if got := h.st.Corrupt(); len(got) != 0 {
			t.Errorf("Corrupt() after the reopen = %v, want none", got)
		}
		if olds, _ := filepath.Glob(path + ".*.old"); len(olds) != 1 {
			t.Errorf(".old copies = %v, want the killed open's one", olds)
		}
	})

	t.Run("a kill inside a prune keeps the file whole and the next prune completes", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "seadex-scout.db")
		before := fillCrashFixture(t, path)
		cmd, _, stderr := crashChild(t, pointPrune, path)
		wantKilled(t, cmd, stderr)

		h := openHarness(t, path, harnessOptions{pruneDerived: true})
		if err := h.st.Verify(t.Context()); err != nil {
			t.Errorf("Verify after the killed prune: %v", err)
		}
		if got := derivedSeqs(t, h); len(got) != 1 || got[before] != crashRows {
			t.Errorf("derived rows by seq = %v, want all %d at %d: the killed prune committed", got, crashRows, before)
		}
		h.st.RunCare(t.Context(), store.Hourly, time.Now(), func() {})
		if got := derivedSeqs(t, h); len(got) != 0 {
			t.Errorf("derived rows after the next prune = %v, want none", got)
		}
	})

	t.Run("a kill inside the start after a restore keeps the marker for the next start", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "seadex-scout.db")
		backup := crashBackup(t, path, filepath.Join(dir, "backups"))
		if _, err := store.Restore(path, backup, mustHarnessSchema(t), store.Options{}); err != nil {
			t.Fatalf("Restore: %v", err)
		}
		cmd, _, stderr := crashChild(t, pointRestored, path)
		wantKilled(t, cmd, stderr)

		h := openHarness(t, path, harnessOptions{})
		if rec, found := lastRestore(t, h); found {
			t.Errorf("restore record = %+v after the killed start, want none", rec)
		}
		if _, ok := durableKey(t, h, crashSession); !ok {
			t.Error("the session row is gone: the killed start committed")
		}
		if err := h.st.Start(t.Context(), store.RestoreSteps{DeleteSessions: deleteSession(h)}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if rec, found := lastRestore(t, h); !found || rec.Backup != backup {
			t.Errorf("restore record = %+v, %t; want the restore of %s", rec, found, backup)
		}
		if _, ok := durableKey(t, h, crashSession); ok {
			t.Error("the session row survived the start after the restore")
		}
	})

	testPublishCrashPoints(t)
	testGrabCrashPoints(t)
	testSeedCrashPoints(t)
}

// crashBackup fills the store at path with the crash fixture and a session
// row, backs it up into dir, and returns the backup's path.
func crashBackup(t *testing.T, path, dir string) string {
	t.Helper()
	fillCrashFixture(t, path)
	h, err := tryOpenHarness(path, harnessOptions{backupDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer h.close(t)
	err = h.st.Write(t.Context(), opTestAction, func(tx *store.Tx) error {
		return h.durable.Put(tx.Tx, crashSession, &harnessRow{N: crashSession})
	})
	if err != nil {
		t.Fatal(err)
	}
	backup, err := h.st.Backup(t.Context(), time.Now())
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	return backup
}

func mustHarnessSchema(t *testing.T) *store.Schema {
	t.Helper()
	s, _, _, err := harnessSchema(1)
	if err != nil {
		t.Fatal(err)
	}
	return s.schema
}

func lastRestore(t *testing.T, h *harness) (store.RestoreRecord, bool) {
	t.Helper()
	var rec store.RestoreRecord
	var found bool
	err := h.st.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		rec, found, err = h.st.LastRestore(r)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return rec, found
}

// resetNamespaces lists the namespaces rec's store namespace reset WARN
// lines name, in log order.
func resetNamespaces(rec *capture.Recorder) []string {
	var out []string
	for _, r := range rec.Records() {
		if r.Level != slog.LevelWarn || !strings.HasPrefix(r.Message, "store namespace reset") {
			continue
		}
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "namespace" {
				out = append(out, a.Value.String())
			}
			return true
		})
	}
	return out
}

// openResetDuration runs the reset child to completion once on a copy of
// fixture and returns the time from its announcement to its open.
func openResetDuration(t *testing.T, fixture string) time.Duration {
	t.Helper()
	path := filepath.Join(t.TempDir(), "seadex-scout.db")
	copyFile(t, fixture, path)
	cmd, stdout, stderr := crashChild(t, pointOpenReset, path)
	lines := bufio.NewScanner(stdout)
	if !lines.Scan() || lines.Text() != crashOpenStarted {
		t.Fatalf("the child did not announce its open; stderr:\n%s", stderr)
	}
	start := time.Now()
	if !lines.Scan() || lines.Text() != crashOpened {
		t.Fatalf("the child did not open; stderr:\n%s", stderr)
	}
	full := time.Since(start)
	_ = cmd.Process.Signal(syscall.SIGKILL)
	_ = cmd.Wait()
	return full
}

func durableRow(t *testing.T, h *harness) (harnessRow, bool) {
	t.Helper()
	return durableKey(t, h, 1)
}

func durableKey(t *testing.T, h *harness, k uint64) (harnessRow, bool) {
	t.Helper()
	var row harnessRow
	var ok bool
	err := h.st.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		row, ok, err = h.durable.Get(r, k)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return row, ok
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// crashT is a crash child's harnessT: a failure ends the child with status
// 1, which the parent reads as a child that was not killed.
type crashT struct{}

func (crashT) Helper()                  {}
func (crashT) Cleanup(func())           {}
func (crashT) Context() context.Context { return context.Background() }

func (crashT) Fatal(args ...any) {
	fmt.Fprintln(os.Stderr, args...)
	os.Exit(1)
}

func (crashT) Fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

func (c crashT) Errorf(format string, args ...any) { c.Fatalf(format, args...) }

// The libraries of the publish crash points: the parent publishes
// crashLibraryBefore, and the child is killed inside the full check that
// publishes crashLibraryAfter over it. Between the two a copy gains a
// finding, a copy goes and a copy arrives.
func crashLibraryBefore() libraryFixture {
	return libraryFixture{
		copies:  []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}, {ID: 2, Group: otherGroup, Size: gib}, {ID: 1001, Group: bestGroup, Size: gib}},
		entries: map[int]int64{1: gib, 2: gib, 3: gib, 1001: gib},
	}
}

func crashLibraryAfter() libraryFixture {
	return libraryFixture{
		copies:  []fixtureCopy{{ID: 1, Group: otherGroup, Size: gib}, {ID: 3, Group: otherGroup, Size: gib}, {ID: 1001, Group: bestGroup, Size: gib}},
		entries: map[int]int64{1: gib, 2: gib, 3: gib, 1001: gib},
	}
}

// runPublishCrashChild composes the daemon over the store at path, serves
// crashLibraryAfter and runs a full check, killed at point inside it. The
// kill is armed only once the pass starts, so a publish compose commits
// cannot take it.
func runPublishCrashChild(point, path string) int {
	var t crashT
	var armed atomic.Bool
	atPublish := func(ctx context.Context) bool {
		op, _ := store.OpOf(ctx)
		return armed.Load() && op == scout.OpPublish.Name
	}
	var o harnessOptions
	if point == pointPublish {
		o.commitFault = func(ctx context.Context) error {
			if atPublish(ctx) {
				killSelf()
			}
			return nil
		}
	} else {
		o.beforeLines = func(ctx context.Context) {
			if atPublish(ctx) {
				killSelf()
			}
		}
	}
	up := newUpstreamFakes(t)
	after := crashLibraryAfter()
	p := openPassHarness(t, filepath.Dir(path), up, o)
	after.serve(t, up, p.clock.now())
	armed.Store(true)
	ex := newPassExecutor(&p.c, passes.NewCadenceSource(passes.Scheduled(time.Hour), time.Time{}), nil)
	go ex.Run(context.Background())
	ticket, err := ex.Submit(passes.Request{Kind: passes.KindFull, Source: passes.SourceUI})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Submit: %v\n", err)
		return 1
	}
	res := <-ticket.Result()
	fmt.Fprintf(os.Stderr, "the crash point was never reached: %+v\n", res)
	return 1
}

// grabRows reads every stored grab record, in sequence order.
func (p *passHarness) grabRows(t *testing.T) []grablog.Record {
	t.Helper()
	var out []grablog.Record
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		return p.deps.schema.grabs.BySeq(r, &bolttable.Range{}, func(rec *grablog.Record) (bool, error) {
			out = append(out, *rec)
			return true, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// runRows reads every stored run row, by id from 1.
func (p *passHarness) runRows(t *testing.T) []passes.Record {
	t.Helper()
	var out []passes.Record
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		for id := uint64(1); ; id++ {
			rec, found, err := p.c.db.runs.Run(r, id)
			if err != nil || !found {
				return err
			}
			out = append(out, rec)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// publishState is what a publish leaves: the copy rows and both arrs'
// library rows.
type publishState struct {
	copies         map[view.Key]view.Copy
	sonarr, radarr map[int]library.Item
}

func readPublishState(t *testing.T, p *passHarness) publishState {
	t.Helper()
	return publishState{copies: p.copies(t), sonarr: p.libraryItems(t, library.ArrSonarr), radarr: p.libraryItems(t, library.ArrRadarr)}
}

// publishFrom composes the daemon over the store in dir, serves f, runs a
// full check that must judge every copy f lists, and closes the daemon.
func publishFrom(t *testing.T, dir string, f libraryFixture) publishState {
	t.Helper()
	p := openPassHarness(t, dir, newUpstreamFakes(t), harnessOptions{})
	defer p.close(t)
	firstFullCheck(t, p, &f)
	return readPublishState(t, p)
}

// reopenedState composes the daemon over the store in dir and reads it,
// running no pass.
func reopenedState(t *testing.T, dir string) publishState {
	t.Helper()
	p := openPassHarness(t, dir, newUpstreamFakes(t), harnessOptions{})
	defer p.close(t)
	return readPublishState(t, p)
}

// wantPublishState fails unless got is want whole, both arrs' library rows
// included.
func wantPublishState(t *testing.T, got, want publishState, which string) {
	t.Helper()
	if !reflect.DeepEqual(got.copies, want.copies) {
		t.Errorf("copies after the kill = %v\nwant %s publish's %v", got.copies, which, want.copies)
	}
	if !reflect.DeepEqual(got.sonarr, want.sonarr) || !reflect.DeepEqual(got.radarr, want.radarr) {
		t.Errorf("library rows after the kill = %v, %v\nwant %s publish's %v, %v", got.sonarr, got.radarr, which, want.sonarr, want.radarr)
	}
}

func testPublishCrashPoints(t *testing.T) {
	t.Run("a kill inside a publish keeps the previous publish whole", func(t *testing.T) {
		dir := t.TempDir()
		before := publishFrom(t, dir, crashLibraryBefore())
		cmd, _, stderr := crashChild(t, pointPublish, filepath.Join(dir, "seadex-scout.db"))
		wantKilled(t, cmd, stderr)

		p := openPassHarness(t, dir, newUpstreamFakes(t), harnessOptions{})
		defer p.close(t)
		wantPublishState(t, readPublishState(t, p), before, "the previous")
		runs := p.runRows(t)
		if len(runs) != 1 || runs[0].Kind != passes.KindFull || runs[0].Result != passes.ResultInterrupted || runs[0].Phase != passes.PhaseStarted || runs[0].At.IsZero() {
			t.Errorf("run rows after the restart = %+v, want the killed full check's start row closed interrupted", runs)
		}
		p.close(t)
		for _, r := range alertRows(t, dumpFile(t, filepath.Join(dir, "seadex-scout.db"))) {
			if !r.Forfeited {
				t.Errorf("ledger.alerts row of %s/%d after the kill = %+v, want only the previous publish's baseline forfeits", r.Arr, r.AniListID, r)
			}
		}
	})

	t.Run("a kill after a publish commits keeps the new publish whole", func(t *testing.T) {
		dir := t.TempDir()
		before := publishFrom(t, dir, crashLibraryBefore())
		cmd, _, stderr := crashChild(t, pointPublishLines, filepath.Join(dir, "seadex-scout.db"))
		wantKilled(t, cmd, stderr)

		got := reopenedState(t, dir)
		after := crashLibraryAfter()
		want := map[view.Key]bool{}
		for _, c := range after.copies {
			want[c.key()] = true
		}
		if !maps.Equal(keySet(got.copies), want) {
			t.Fatalf("copies after the kill = %v, want the new publish's %v", keySet(got.copies), want)
		}
		if ids := slices.Sorted(maps.Keys(got.sonarr)); !slices.Equal(ids, []int{1, 3}) {
			t.Errorf("Sonarr's library rows after the kill = %v, want the new publish's [1 3]", ids)
		}
		changed, added, kept := got.copies[after.copies[0].key()], got.copies[after.copies[1].key()], after.copies[2].key()
		if changed.LastChange != view.ChangeFound || changed.Judged.Verdict != string(wire.VerdictHaveUnlisted) {
			t.Errorf("series 1 after the kill = %s %s, want the new publish's found have_unlisted", changed.LastChange, changed.Judged.Verdict)
		}
		if added.LastChange != view.ChangeAdded {
			t.Errorf("series 3 after the kill = %s, want the new publish's added", added.LastChange)
		}
		var prior uint64
		for _, c := range before.copies {
			prior = max(prior, c.StateSeq)
		}
		if changed.StateSeq != added.StateSeq || changed.StateSeq <= prior {
			t.Errorf("state_seq after the kill = %d and %d, want one seq above the previous publish's %d", changed.StateSeq, added.StateSeq, prior)
		}
		if !reflect.DeepEqual(got.copies[kept], before.copies[kept]) {
			t.Errorf("the unchanged movie after the kill = %+v, want its row unwritten: %+v", got.copies[kept], before.copies[kept])
		}
		exported := map[string]bool{}
		for _, r := range alertRows(t, dumpFile(t, filepath.Join(dir, "seadex-scout.db"))) {
			if !r.Forfeited {
				exported[fmt.Sprintf("%s/%d", r.Arr, r.AniListID)] = r.AnnouncedAt != 0 && r.ResolvedAt == 0
			}
		}
		if want := map[string]bool{"sonarr/1": true, "sonarr/3": true}; !maps.Equal(exported, want) {
			t.Errorf("exported ledger.alerts rows after the kill (open) = %v, want series 1's and series 3's new findings open, committed with their publish", exported)
		}
		if strings.Contains(stderr.String(), "release finding exported") {
			t.Errorf("the killed child wrote its publish's lines:\n%s", stderr)
		}
	})
}

// crashGrabCopies are the copies the grab child requests, in batch order.
var crashGrabCopies = []view.Key{
	{Arr: library.ArrSonarr, AniListID: 1},
	{Arr: library.ArrSonarr, AniListID: 2},
	{Arr: library.ArrRadarr, AniListID: 1001},
}

// runGrabCrashChild requests a grab and is killed at the commit of its
// answer, as when the arr accepted the grab and the process died before the
// answer's Update returned. At pointBatch it runs a batch over
// crashGrabCopies, writing each line as the batch goroutine does: copy 0's
// grab is answered and its line written, and the kill comes at copy 1's
// answer, so copy 2 is never reached.
func runGrabCrashChild(point, path string) int {
	var t crashT
	kill, answers := 1, 0
	if point == pointBatch {
		kill = 2
	}
	o := harnessOptions{commitFault: func(ctx context.Context) error {
		if op, _ := store.OpOf(ctx); op == opGrabAnswer.Name {
			if answers++; answers == kill {
				killSelf()
			}
		}
		return nil
	}}
	h, err := tryOpenHarness(path, o)
	if err != nil {
		t.Fatal("open:", err)
	}
	g, b := h.app.grabs, h.app.batches
	write := func(fn func(tx *store.Tx) error) {
		if err := h.st.Write(t.Context(), opTestGrab, fn); err != nil {
			t.Fatal(err)
		}
	}
	grab := func(k view.Key, batch uint64) {
		id := applyGrabs(t, h.st, g, grablog.Request{Copy: k, GUID: "guid-" + strconv.Itoa(k.AniListID), Attempt: grablog.Attempt{BatchID: batch}})[0]
		if _, err := tryApplyGrabs(t.Context(), h.st, opGrabAnswer, g, grablog.Answered{ID: id, Answer: grablog.Answer{Code: grablog.AnswerGrabbed}}); err != nil {
			t.Fatal(err)
		}
	}
	if point == pointGrab {
		grab(crashGrabCopies[0], 0)
		t.Fatal("the grab's answer committed")
	}
	var batch uint64
	write(func(tx *store.Tx) (err error) {
		batch, err = b.Begin(tx, arrcmd.Credential{Kind: arrcmd.CredentialSession, ID: "session-1"}, crashGrabCopies)
		return err
	})
	for i, k := range crashGrabCopies {
		write(func(tx *store.Tx) error { return b.SetLine(tx, batch, i, &arrcmd.Line{State: arrcmd.LineSearching}) })
		grab(k, batch)
		write(func(tx *store.Tx) error { return b.SetLine(tx, batch, i, &arrcmd.Line{State: arrcmd.LineGrabbed}) })
	}
	t.Fatal("the batch finished")
	return 1
}

// grabRecords reads every grab record, oldest first.
func grabRecords(t *testing.T, h *harness) []grablog.Record {
	t.Helper()
	var out []grablog.Record
	err := h.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		return h.app.grabs.BySeq(r, &bolttable.Range{}, func(rec *grablog.Record) (bool, error) {
			out = append(out, *rec)
			return true, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(out, func(a, b grablog.Record) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

// emptyGrabOpen deletes every arr.grab_open row and index entry of the
// closed store at path through raw bbolt, leaving the grab log whole.
func emptyGrabOpen(t *testing.T, path string) {
	t.Helper()
	db, err := bbolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = db.Update(func(tx *bbolt.Tx) error {
		arr := tx.Bucket([]byte(store.NSArr.Name))
		if arr == nil {
			return errors.New("the file has no arr namespace")
		}
		n := 0
		err := arr.ForEachBucket(func(name []byte) error {
			if !bytes.Equal(name, []byte{store.GrabOpen.Prefix}) && !bytes.HasPrefix(name, []byte("index:grab_open.")) {
				return nil
			}
			b := arr.Bucket(name)
			var keys [][]byte
			if err := b.ForEach(func(k, _ []byte) error { keys = append(keys, bytes.Clone(k)); n++; return nil }); err != nil {
				return err
			}
			for _, k := range keys {
				if err := b.Delete(k); err != nil {
					return err
				}
			}
			return nil
		})
		if err == nil && n == 0 {
			err = errors.New("arr.grab_open holds no row to delete")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// restartAfterKill opens a copy of the killed child's file and runs the
// daemon's start transaction over it.
func restartAfterKill(t *testing.T, killed string) *harness {
	t.Helper()
	path := filepath.Join(t.TempDir(), "seadex-scout.db")
	copyFile(t, killed, path)
	h := openHarness(t, path, harnessOptions{})
	if err := startTransaction(t.Context(), h.st, &h.app); err != nil {
		t.Fatalf("the start transaction: %v", err)
	}
	return h
}

func testGrabCrashPoints(t *testing.T) {
	t.Run("a kill before a grab's answer commits leaves it unconfirmed for the arr watch", func(t *testing.T) {
		killed := filepath.Join(t.TempDir(), "killed.db")
		cmd, _, stderr := crashChild(t, pointGrab, killed)
		wantKilled(t, cmd, stderr)
		unconfirmed := func(t *testing.T, h *harness) grablog.Record {
			t.Helper()
			recs := grabRecords(t, h)
			if len(recs) != 1 || grablog.StateOf(&recs[0]) != grablog.Unconfirmed || recs[0].Answer.Code != grablog.AnswerInterrupted {
				t.Fatalf("grab records after the restart = %+v, want the one attempt unconfirmed, answered %q", recs, grablog.AnswerInterrupted)
			}
			return recs[0]
		}

		t.Run("the arr's history record joins it", func(t *testing.T) {
			h := restartAfterKill(t, killed)
			rec := unconfirmed(t, h)
			at := time.Now()
			applyGrabs(t, h.st, h.app.grabs, grablog.HistoryGrab{Date: at, TickStart: at, Copy: rec.Copy, Arr: rec.Arr, GUID: rec.GUID, DownloadID: "D1", Episode: 1})
			recs := grabRecords(t, h)
			if len(recs) != 1 || recs[0].ID != rec.ID || grablog.StateOf(&recs[0]) != grablog.Grabbed {
				t.Errorf("grab records after the history read = %+v, want record %d grabbed and no other", recs, rec.ID)
			}
		})

		t.Run("a start over an open set that lost its rows rebuilds it before G5", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "emptied.db")
			copyFile(t, killed, path)
			emptyGrabOpen(t, path)
			h := restartAfterKill(t, path)
			rec := unconfirmed(t, h)
			err := h.st.View(t.Context(), func(r *bolttable.ReadTx) error { return h.app.grabs.Guard(r, rec.Copy) })
			if !errors.Is(err, grablog.ErrInProgress) {
				t.Errorf("Guard(%v) after the start = %v, want the unconfirmed grab in progress", rec.Copy, err)
			}
		})

		t.Run("with no history record it is not seen, and a later one is a new record", func(t *testing.T) {
			h := restartAfterKill(t, killed)
			rec := unconfirmed(t, h)
			applyGrabs(t, h.st, h.app.grabs, grablog.Window{Start: rec.CreatedAt.Add(grablog.CallWindow), Arr: rec.Arr})
			if got, _ := grabRecord(t, h.st, h.app.grabs, rec.ID); grablog.StateOf(&got) != grablog.NotSeen {
				t.Fatalf("the attempt after a history read %v after it = %s, want not_seen", grablog.CallWindow, grablog.StateOf(&got))
			}
			at := rec.CreatedAt.Add(grablog.CallWindow + time.Minute)
			applyGrabs(t, h.st, h.app.grabs, grablog.HistoryGrab{Date: at, TickStart: at, Copy: rec.Copy, Arr: rec.Arr, GUID: rec.GUID, DownloadID: "D2", Episode: 1})
			recs := grabRecords(t, h)
			if len(recs) != 2 || grablog.StateOf(&recs[0]) != grablog.NotSeen || recs[1].Source != grablog.SourceArr || grablog.StateOf(&recs[1]) != grablog.Grabbed {
				t.Errorf("grab records after the late history record = %+v, want the attempt still not_seen and a new arr record grabbed", recs)
			}
		})
	})

	t.Run("a kill between two copies of a batch ends it interrupted", func(t *testing.T) {
		killed := filepath.Join(t.TempDir(), "killed.db")
		cmd, _, stderr := crashChild(t, pointBatch, killed)
		wantKilled(t, cmd, stderr)
		h := restartAfterKill(t, killed)

		recs := grabRecords(t, h)
		if len(recs) != 2 || recs[0].Attempt.BatchID == 0 || recs[1].Attempt.BatchID != recs[0].Attempt.BatchID {
			t.Fatalf("grab records after the restart = %+v, want copy 0's and copy 1's attempts of one batch", recs)
		}
		if grablog.StateOf(&recs[0]) != grablog.Grabbed {
			t.Errorf("copy 0's grab = %s, want grabbed, the answer it committed", grablog.StateOf(&recs[0]))
		}
		if grablog.StateOf(&recs[1]) != grablog.Unconfirmed {
			t.Errorf("copy 1's grab = %s, want unconfirmed: its answer died with the process", grablog.StateOf(&recs[1]))
		}
		id := recs[0].Attempt.BatchID
		batch, found := grabBatch(t, h.st, h.app.batches, id)
		if !found || batch.State != arrcmd.BatchInterrupted || batch.Ended.IsZero() || len(batch.Lines) != len(crashGrabCopies) {
			t.Fatalf("batch %d after the restart = %+v (found %t), want it ended interrupted with %d lines", id, batch, found, len(crashGrabCopies))
		}
		want := []arrcmd.Line{
			{Copy: crashGrabCopies[0], State: arrcmd.LineGrabbed},
			{Copy: crashGrabCopies[1], State: arrcmd.LineReview, Reason: arrcmd.ReasonGrabAnswer, Code: grablog.AnswerInterrupted},
			{Copy: crashGrabCopies[2], State: arrcmd.LineReview, Reason: arrcmd.ReasonInterrupted},
		}
		for i, l := range batch.Lines {
			if !reflect.DeepEqual(l, want[i]) {
				t.Errorf("line %d after the restart = %+v, want %+v", i, l, want[i])
			}
		}
		err := h.st.Write(t.Context(), opTestGrab, func(tx *store.Tx) error {
			_, err := h.app.batches.Begin(tx, arrcmd.Credential{Kind: arrcmd.CredentialSession, ID: "session-2"}, crashGrabCopies[2:])
			return err
		})
		if err != nil {
			t.Errorf("a new Grab selected after the restart = %v, want it accepted", err)
		}
	})
}

// runSeedCrashChild starts the daemon over path, whose directory holds the
// v2 files, killed at point inside the v2 seed's write.
func runSeedCrashChild(point, path string) int {
	var t crashT
	atSeed := func(ctx context.Context) bool {
		op, _ := store.OpOf(ctx)
		return op == store.OpSeed.Name
	}
	var o harnessOptions
	if point == pointSeed {
		o.commitFault = func(ctx context.Context) error {
			if atSeed(ctx) {
				killSelf()
			}
			return nil
		}
	} else {
		o.beforeLines = func(ctx context.Context) {
			if atSeed(ctx) {
				killSelf()
			}
		}
	}
	up := newUpstreamFakes(t)
	startV2(t, filepath.Dir(path), up, map[string]string{"SONARR_URL": up.sonarr.URL}, o)
	fmt.Fprintln(os.Stderr, "the crash point was never reached")
	return 1
}

func testSeedCrashPoints(t *testing.T) {
	t.Run("a kill inside the seed leaves no settings, and the next start seeds", func(t *testing.T) {
		dir, up := t.TempDir(), newUpstreamFakes(t)
		v2Dir(t, dir, up, nil)
		path := filepath.Join(dir, "seadex-scout.db")
		cmd, _, stderr := crashChild(t, pointSeed, path)
		wantKilled(t, cmd, stderr)

		s := storedV2State(t, path)
		if !s.unwritten() || len(s.overrides) != 0 {
			t.Errorf("after the killed seed: part versions %v, overrides %+v; want neither", s.versions, s.overrides)
		}
		v := startV2(t, dir, up, map[string]string{"SONARR_URL": up.sonarr.URL}, harnessOptions{})
		defer v.close(t)
		next := v.state(t)
		wantSeeded(t, &next, up.sonarr.URL)
	})

	t.Run("a kill between the seed's commit and its lines keeps the seed, and the next start does not seed again", func(t *testing.T) {
		dir, up := t.TempDir(), newUpstreamFakes(t)
		v2Dir(t, dir, up, nil)
		path := filepath.Join(dir, "seadex-scout.db")
		cmd, _, stderr := crashChild(t, pointSeedLines, path)
		wantKilled(t, cmd, stderr)
		if strings.Contains(stderr.String(), "v2 seed applied") {
			t.Errorf("the killed child wrote the seed's line:\n%s", stderr)
		}

		killed := storedV2State(t, path)
		if !killed.seeded() || len(killed.overrides) != 1 {
			t.Fatalf("after the kill: part versions %v, %d overrides; want the committed seed", killed.versions, len(killed.overrides))
		}
		rec := capture.Default(t)
		v := startV2(t, dir, up, map[string]string{"SONARR_URL": up.sonarr.URL}, harnessOptions{})
		defer v.close(t)
		if rec.Contains("v2 seed") {
			t.Errorf("the next start seeded again: %q", rec.Messages())
		}
		// The killed start never reached the secrets seed, so the next start
		// writes the parts whose secret variables are set, once each.
		want := maps.Clone(killed.versions)
		want[settings.PartConnections]++
		want[settings.PartIndexer]++
		if got := v.state(t); !reflect.DeepEqual(got.versions, want) {
			t.Errorf("after the next start: versions %v, want the killed start's beside the secrets seed's writes, %v", got.versions, want)
		}
	})
}
