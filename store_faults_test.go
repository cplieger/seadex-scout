package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/scheduler/trigger"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrcmd"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestUnknownCommitExits: a write whose commit fails answers 502
// outcome_unknown, stops the store and asks the daemon to exit once; every
// later write is refused without a commit.
func TestUnknownCommitExits(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	finding, _, _, keys := triageFixture(t, p)
	owner := p.ownerSession(t, time.Now())
	filters := p.getPart(t, owner, settings.PartFilters)
	p.armed.arm(syscall.ENOSPC)

	w := p.dismiss(t, owner, finding, keys[finding])
	wantRouteError(t, "the dismissal whose commit failed", w, http.StatusBadGateway, wire.CodeOutcomeUnknown)
	var env httpwire.Envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || env.Detail != nil {
		t.Errorf("the outcome_unknown envelope = %s (%v), want no detail", w.Body, err)
	}
	if n := p.armed.unknown.Load(); n != 1 {
		t.Errorf("OnCommitUnknown called %d times, want 1", n)
	}
	wantOneWriteFailed(t, rec, triage.OpDismissals, "ENOSPC")

	f := *filters.Filters
	f.RequireDualAudio = true
	wantRouteError(t, "a save after the unknown commit", p.putVersioned(t, owner, "/api/v1/settings/filters", uint64(filters.Version), partBody(t, settings.PartFilters, f)),
		http.StatusServiceUnavailable, wire.CodeStoreUnavailable)

	p.armed.disarm()
	began, ran := p.armed.commits.Load(), false
	if err := p.c.db.db.Write(t.Context(), settings.OpSave, func(*store.Tx) error { ran = true; return nil }); !errors.Is(err, store.ErrStopping) {
		t.Errorf("a store.Write after the unknown commit = %v, want ErrStopping", err)
	}
	if ran || p.armed.commits.Load() != began {
		t.Error("a store.Write after the unknown commit ran its body or began a commit")
	}
	if n := p.armed.unknown.Load(); n != 1 {
		t.Errorf("OnCommitUnknown called %d times after the refused writes, want 1", n)
	}
	wantOneWriteFailed(t, rec, triage.OpDismissals, "ENOSPC")
}

// wantOneWriteFailed fails t unless rec holds one "store write failed"
// ERROR, naming op, its kind and cause.
func wantOneWriteFailed(t *testing.T, rec *capture.Recorder, op store.Op, cause string) {
	t.Helper()
	if n := rec.CountLevel(slog.LevelError, "store write failed"); n != 1 {
		t.Fatalf("%q logged %d times at ERROR, want 1", "store write failed", n)
	}
	for key, want := range map[capture.AttrName]string{"op": op.Name, "kind": string(op.Kind), "cause": cause} {
		if got, _ := rec.AttrValueExact("store write failed", key); got != want {
			t.Errorf("store write failed %s = %q, want %q", key, got, want)
		}
	}
}

// TestPublishFaultStoresNothing: a full check whose publish commit fails
// stores nothing and stops the store; the next start closes its run as
// interrupted, and the next scheduled pass fetches again and publishes.
func TestPublishFaultStoresNothing(t *testing.T) {
	up := newUpstreamFakes(t)
	o := harnessOptions{}
	p := newPassHarness(t, up, o)
	before := crashLibraryBefore()
	firstFullCheck(t, p, &before)
	stored := readPublishState(t, p)
	wantAPIStore(t, p.c.reads, "before the fault", wire.HealthOK, "")

	ex := p.liveExecutor(t)
	p.armed.armOp(scout.OpPublish.Name, syscall.ENOSPC)
	after := crashLibraryAfter()
	p.clock.advance(time.Hour)
	after.serve(t, up, p.clock.now())
	if out := submit(t, ex, passes.KindFull); out.OK {
		t.Errorf("a full check whose publish failed answered %+v, want not ok", out)
	}
	faulted := p.lastRun(t)
	if faulted.Kind != passes.KindFull || !faulted.At.IsZero() {
		t.Errorf("the full check whose publish failed = %s finished at %v, want a full check left started", faulted.Kind, faulted.At)
	}
	if n := p.armed.unknown.Load(); n != 1 {
		t.Errorf("OnCommitUnknown called %d times, want 1", n)
	}
	wantPublishState(t, readPublishState(t, p), stored, "the previous")

	p.armed.disarm()
	p.reopen(t, o)
	if run := p.runByID(t, faulted.ID); run.Result != passes.ResultInterrupted {
		t.Errorf("the run the fault left started = %q after the next start, want %q", run.Result, passes.ResultInterrupted)
	}
	wantPublishState(t, readPublishState(t, p), stored, "the reopened file's")

	ex = p.liveExecutor(t)
	calls := up.networkCalls()
	p.clock.advance(time.Hour)
	after.serve(t, up, p.clock.now())
	if out := submit(t, ex, passes.KindFull); !out.OK {
		t.Errorf("the next scheduled full check after the restart = %+v, want ok", out)
	}
	if up.networkCalls() == calls {
		t.Error("the next scheduled full check made no upstream call, want it to fetch again")
	}
	wantAfterPublished(t, readPublishState(t, p))
	wantAPIStore(t, p.c.reads, "after the next full check published", wire.HealthOK, "")
	if n := p.armed.unknown.Load(); n != 1 {
		t.Errorf("OnCommitUnknown called %d times in all, want 1", n)
	}
}

// liveExecutor runs an executor over p, as the daemon does, until the test
// ends.
func (p *passHarness) liveExecutor(t *testing.T) *passes.Executor {
	t.Helper()
	ex := newPassExecutor(&p.c, passes.NewCadenceSource(passes.Scheduled(time.Hour), time.Time{}), nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ex.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		ex.Close()
		<-done
	})
	return ex
}

// submit runs one scheduled pass of kind on ex and returns its answer.
func submit(t *testing.T, ex *passes.Executor, kind passes.Kind) trigger.Result {
	t.Helper()
	ticket, err := ex.Submit(passes.Request{Kind: kind, Source: passes.SourceTimer})
	if err != nil {
		t.Fatalf("Submit(%s) = %v", kind, err)
	}
	select {
	case out := <-ticket.Result():
		return out
	case <-time.After(time.Minute):
		t.Fatalf("the %s pass did not answer within a minute", kind)
		return trigger.Result{}
	}
}

// lastRun is the newest run row.
func (p *passHarness) lastRun(t *testing.T) passes.Record {
	t.Helper()
	runs := p.runRows(t)
	if len(runs) == 0 {
		t.Fatal("no run row is stored")
	}
	return runs[len(runs)-1]
}

// runByID reads run id.
func (p *passHarness) runByID(t *testing.T, id uint64) passes.Record {
	t.Helper()
	var rec passes.Record
	var found bool
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		rec, found, err = p.c.db.runs.Run(r, id)
		return err
	})
	if err != nil || !found {
		t.Fatalf("run %d: found %v, error %v", id, found, err)
	}
	return rec
}

// waitFor polls cond until it holds, failing t after a minute.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); !cond(); {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen within a minute", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func within(t *testing.T, reached <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-reached:
	case <-time.After(time.Minute):
		t.Fatal(msg)
	}
}

// wantAfterPublished fails t unless got is crashLibraryAfter's publish: copy
// 2 gone, copy 3 arrived, copy 1 holding a finding, and both arrs' library
// rows as the fixture lists them.
func wantAfterPublished(t *testing.T, got publishState) {
	t.Helper()
	keys := slices.SortedFunc(maps.Keys(got.copies), func(a, b view.Key) int {
		return cmp.Or(cmp.Compare(a.Arr, b.Arr), cmp.Compare(a.AniListID, b.AniListID))
	})
	want := []view.Key{{Arr: library.ArrRadarr, AniListID: 1001}, {Arr: library.ArrSonarr, AniListID: 1}, {Arr: library.ArrSonarr, AniListID: 3}}
	if !slices.Equal(keys, want) {
		t.Errorf("copies = %v, want %v", keys, want)
	}
	if c := got.copies[want[1]]; c.Judged.Finding == "" {
		t.Errorf("copy %v = %+v, want it holding the finding its new file gives", want[1], c)
	}
	if s, r := slices.Sorted(maps.Keys(got.sonarr)), slices.Sorted(maps.Keys(got.radarr)); !slices.Equal(s, []int{1, 3}) || !slices.Equal(r, []int{1001}) {
		t.Errorf("library rows = sonarr %v, radarr %v; want sonarr [1 3], radarr [1001]", s, r)
	}
}

// wantOnlyRunAndHealthRows fails t when a change since rev wrote anything
// but the executor's run rows, the health rows its finish observes and the
// call buckets of the pass's outbound calls.
func wantOnlyRunAndHealthRows(t *testing.T, p *passHarness, rev uint64, what string) {
	t.Helper()
	for _, change := range p.changesSince(t, rev) {
		for _, sub := range change {
			if (sub[0] < store.Conditions.Prefix || sub[0] > store.RunsLatest.Prefix) && sub[0] != store.CallBuckets.Prefix {
				t.Errorf("%s wrote subject %x, want only its run, health and call bucket rows", what, sub)
			}
		}
	}
}

// corruptLiveRow overwrites, in every copy of marker in the open store's
// file, the byte after its last ':' with '!', so the row holding it no
// longer decodes. bbolt reads through a shared mapping of the file
// (https://github.com/etcd-io/bbolt/blob/v1.5.0/bolt_unix.go#L50), so the
// store meets the change at its next read.
func corruptLiveRow(t *testing.T, path, marker string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	at := bytes.LastIndexByte([]byte(marker), ':') + 1
	n := 0
	for off := 0; ; {
		i := bytes.Index(data[off:], []byte(marker))
		if i < 0 {
			break
		}
		if _, err := f.WriteAt([]byte{'!'}, int64(off+i+at)); err != nil {
			t.Fatal(err)
		}
		n++
		off += i + len(marker)
	}
	if n == 0 {
		t.Fatalf("the file holds no %s", marker)
	}
}

func TestCorruptRowIsNotAWriteFault(t *testing.T) {
	rec := capture.Default(t)
	up := newUpstreamFakes(t)
	o := harnessOptions{}
	p := newPassHarness(t, up, o)
	f := skipFixture()
	firstFullCheck(t, p, &f)
	stored := p.copies(t)
	p.close(t)
	meta := bucketLines(dumpFile(t, p.deps.path), bucketOf(store.MetaStore))
	p.reopen(t, o)
	s := p.openStream(t, p.ownerSession(t, time.Now()))

	corruptLiveRow(t, p.deps.path, `"arr":"sonarr","title":"Series 2"`)
	p.clock.advance(time.Hour)
	f.serve(t, up, p.clock.now())
	if run := p.runExecuted(t, passes.KindFull); run.Result != passes.ResultFailed || !slices.Equal(run.Reasons, []string{passes.ReasonStoreCorrupt}) {
		t.Errorf("the full check over the corrupt row = %q %v, want failed store-corrupt", run.Result, run.Reasons)
	}
	p.wantStoreHealth(t, s, "the first pass over the corrupt row")
	// Every pass loads the whole stored library, so a quick check meets the
	// row too and fails until the restart resets inputs.
	rev := p.rev(t)
	p.clock.advance(time.Hour)
	if run := p.runExecuted(t, passes.KindQuick); run.Result != passes.ResultFailed || !slices.Equal(run.Reasons, []string{passes.ReasonStoreCorrupt}) {
		t.Errorf("a quick check over the corrupt row = %q %v, want failed store-corrupt", run.Result, run.Reasons)
	}
	wantOnlyRunAndHealthRows(t, p, rev, "the quick check over the corrupt row")
	s.noStoreHealth(t, "a second pass over the same corrupt row")
	if got, ok := rec.AttrValueExact("store row does not decode", "table"); !ok || got != store.Library.Namespace.Name+"."+store.Library.Name {
		t.Errorf("corrupt row ERROR names table %q (logged %t), want inputs.library", got, ok)
	}
	if got, _ := rec.AttrValueExact("store row does not decode", "fix"); got != "restart: the start-time check resets derived data" {
		t.Errorf("corrupt row ERROR fix = %q, want the restart", got)
	}
	if got := p.copies(t); !maps.EqualFunc(got, stored, func(a, b view.Copy) bool { return reflect.DeepEqual(a, b) }) {
		t.Errorf("copies after the corrupt full check = %v, want the previous publish's %v", got, stored)
	}
	if n := p.armed.unknown.Load(); n != 0 {
		t.Errorf("OnCommitUnknown called %d times over the corrupt row, want 0: a corrupt row is not a write fault", n)
	}
	wantAPIStore(t, p.c.reads, "over the corrupt row", wire.HealthFailing, "store_corrupt", "inputs.library")

	s.cancel()
	p.close(t)
	if got := bucketLines(dumpFile(t, p.deps.path), bucketOf(store.MetaStore)); got != meta {
		t.Errorf("meta.store after the corrupt passes = %s, want %s unchanged", got, meta)
	}
	p.reopen(t, o)
	wantInputsReset(t, rec, p)
}

// TestCorruptRowWhileStopped corrupts an inputs.library row in the closed
// file: the next start resets inputs alone, as a row met while serving.
func TestCorruptRowWhileStopped(t *testing.T) {
	rec := capture.Default(t)
	up := newUpstreamFakes(t)
	o := harnessOptions{}
	p := newPassHarness(t, up, o)
	f := skipFixture()
	firstFullCheck(t, p, &f)
	p.close(t)
	corruptLiveRow(t, p.deps.path, `"arr":"sonarr","title":"Series 2"`)
	p.reopen(t, o)
	wantInputsReset(t, rec, p)
}

// wantInputsReset checks a start that found a corrupt inputs row: one WARN
// naming corrupt and the .old copy, inputs reset alone, and a full check
// first.
func wantInputsReset(t *testing.T, rec *capture.Recorder, p *passHarness) {
	t.Helper()
	const msg = "store namespace reset after a corrupt row"
	if n := rec.CountLevel(slog.LevelWarn, msg); n != 1 {
		t.Errorf("%s WARN lines = %d, want 1", msg, n)
	}
	olds, _ := filepath.Glob(p.deps.path + ".*.old")
	if ns, _ := rec.AttrValueExact(msg, "namespace"); ns != "inputs" {
		t.Errorf("reset WARN names %q, want inputs", ns)
	}
	if r, _ := rec.AttrValueExact(msg, "reason"); r != "corrupt" {
		t.Errorf("reset WARN reason = %q, want corrupt", r)
	}
	if kept, _ := rec.AttrValueExact(msg, "kept"); len(olds) != 1 || kept != olds[0] {
		t.Errorf("reset WARN keeps %q, want the one .old copy %v", kept, olds)
	}
	if got := resetNamespaces(rec); !slices.Equal(got, []string{"inputs"}) {
		t.Errorf("the restart reset %v, want [inputs] alone", got)
	}
	if n := apiHealth(t, p.c.reads).Notices; len(n) != 0 {
		t.Errorf("notices after the restart = %+v, want none: the WARN line is the reset's record", n)
	}
	ex := newPassExecutor(&p.c, passes.NewCadenceSource(passes.Scheduled(time.Hour), time.Time{}), nil)
	if got := passes.FirstPass(startFacts(t.Context(), &p.c.db, p.c.clock.Now(), ex.LastCompletedFull(), p.deps.open.Build)); got != passes.KindFull {
		t.Errorf("first pass after the reset = %q, want full", got)
	}
}

// TestCorruptDurableRow corrupts a stored policy row that changes the
// judgement. While this process holds the row as it last decoded it, every
// pass judges under that copy, and the slice's own reads and every save
// that re-judges answer ErrCorrupt. After a restart nothing decoded remains, so every pass fails
// store-corrupt and writes only its run and health rows: the copies stay
// as the last publish left them, never judged under a guessed policy. A
// corrupt grab record fails only the grab log's reads.
func TestCorruptDurableRow(t *testing.T) {
	t.Run("an override that routes a movie away", func(t *testing.T) {
		testCorruptPolicyRow(t, corruptCase{
			table: "user.overrides",
			save: func(t *testing.T, p *passHarness) {
				p.saveOverride(t, 1001, movieOverride(1001, movedTMDB(1001)))
			},
			marker: fmt.Sprintf(`"tmdb_movies":[%d],"version":1`, movedTMDB(1001)),
			read: func(r *bolttable.ReadTx, p *passHarness) error {
				_, err := p.deps.schema.overrides.List(r)
				return err
			},
			saveOver: func(t *testing.T, p *passHarness) error {
				_, err := p.c.SaveOverride(t.Context(), &overrides.Save{AniListID: 1001, Body: []byte(movieOverride(1001, 10010)), Loaded: 1, Now: p.clock.now()})
				return err
			},
		})
	})
	t.Run("a grab record", testCorruptGrabRecord)
	t.Run("the Filters part", func(t *testing.T) {
		testCorruptPolicyRow(t, corruptCase{
			table: "user.settings",
			save: func(t *testing.T, p *passHarness) {
				p.saveSettings(t, &settings.Filters{RequireDualAudio: true})
			},
			marker: `"require_dual_audio":true`,
			read: func(r *bolttable.ReadTx, p *passHarness) error {
				_, err := p.deps.schema.settings.Filters(r)
				return err
			},
			saveOver: func(t *testing.T, p *passHarness) error {
				_, err := p.c.saveSettings(t.Context(), &settings.Filters{}, settings.SecretEdit{}, 1, &saveBy{})
				return err
			},
		})
	})
}

// corruptCase is one policy row TestCorruptDurableRow corrupts: the save
// that writes it, a marker inside its stored bytes, the slice read and the
// save over it that must answer ErrCorrupt naming table.
type corruptCase struct {
	save     func(t *testing.T, p *passHarness)
	read     func(r *bolttable.ReadTx, p *passHarness) error
	saveOver func(t *testing.T, p *passHarness) error
	table    string
	marker   string
}

func testCorruptPolicyRow(t *testing.T, c corruptCase) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	before := firstFullCheck(t, p, &f)
	c.save(t, p)
	stored := p.copies(t)
	if maps.EqualFunc(before, stored, sameJudgement) {
		t.Fatalf("the %s save left every copy as it was, want one it changes", c.table)
	}
	corruptLiveRow(t, p.deps.path, c.marker)

	wantSlice := func(t *testing.T) {
		t.Helper()
		err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error { return c.read(r, p) })
		wantCorruptNaming(t, "reading the corrupt row", err, c.table)
		wantCorruptNaming(t, "saving over the corrupt row", c.saveOver(t, p), c.table)
		pre := p.copies(t)
		_, err = p.trySaveOverride(t, 1002, movieOverride(1002, movedTMDB(1002)))
		wantCorruptNaming(t, "an override save for another entry, which re-judges", err, c.table)
		if _, found := p.storedOverride(t, 1002); found {
			t.Error("the refused override save for 1002 committed its row")
		}
		if got := p.copies(t); !maps.EqualFunc(got, pre, func(a, b view.Copy) bool { return reflect.DeepEqual(a, b) }) {
			t.Errorf("copies after the refused override save = %v, want them unchanged %v", got, pre)
		}
		p.saveSettings(t, &settings.Display{ShortcutsOff: true})
		if got := healthstate.StoreFactsOf(p.c.db.db.Reader()).Corrupt; !slices.Equal(got, []string{c.table}) {
			t.Errorf("the store component's corrupt tables = %v, want [%s]", got, c.table)
		}
	}
	wantSlice(t)
	for _, kind := range []passes.Kind{passes.KindFull, passes.KindQuick} {
		p.clock.advance(time.Hour)
		f.serve(t, up, p.clock.now())
		if run := p.runExecuted(t, kind); run.Result != passes.ResultOK {
			t.Errorf("a %s pass beside the corrupt row = %q %v, want ok under the copy last decoded", kind, run.Result, run.Reasons)
		}
	}
	if got := p.copies(t); !maps.EqualFunc(got, stored, sameJudgement) {
		t.Errorf("copies beside the corrupt row = %v, want the judgement of %v", got, stored)
	}

	p.close(t)
	o := harnessOptions{noSeed: true}
	rec := capture.Default(t)
	p.reopen(t, o)
	if got := resetNamespaces(rec); slices.Contains(got, "user") {
		t.Errorf("the restart reset %v, want user kept", got)
	}
	wantSlice(t)
	for _, kind := range []passes.Kind{passes.KindFull, passes.KindQuick} {
		p.clock.advance(time.Hour)
		f.serve(t, up, p.clock.now())
		rev := p.rev(t)
		if run := p.runExecuted(t, kind); run.Result != passes.ResultFailed || !slices.Equal(run.Reasons, []string{passes.ReasonStoreCorrupt}) {
			t.Errorf("a %s pass after the restart = %q %v, want failed store-corrupt", kind, run.Result, run.Reasons)
		}
		wantOnlyRunAndHealthRows(t, p, rev, "a "+string(kind)+" pass after the restart")
	}
	if got := p.copies(t); !maps.EqualFunc(got, stored, sameJudgement) {
		t.Errorf("copies after the restart = %v, want the last publish's %v", got, stored)
	}
}

// testCorruptGrabRecord corrupts a grabs.log record: a by-id read of it,
// and the copy's Current and Guard while its row is kept, fail naming the
// table, before and after a restart, and the grab log's lists skip it; the
// passes keep publishing and the restart resets nothing. The restart's
// start transaction skips the record, naming it, and still closes the
// open run, the running batch and the other copy's sending attempt, and
// the daily retention removes every readable record past its 365 days.
func testCorruptGrabRecord(t *testing.T) {
	rec := capture.Default(t)
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	k, other := f.copies[0].key(), f.copies[1].key()
	ids := applyGrabs(t, p.c.db.db, p.deps.schema.grabs, grablog.Request{Copy: k, GUID: "corrupt-guid", Title: "[Group] Corrupt"})
	corruptLiveRow(t, p.deps.path, `"title":"[Group] Corrupt"`)
	newer := applyGrabs(t, p.c.db.db, p.deps.schema.grabs, grablog.Request{Copy: k, GUID: "refused-guid"})[0]
	applyGrabs(t, p.c.db.db, p.deps.schema.grabs, grablog.Answered{ID: newer, Answer: grablog.Answer{Code: "release_unavailable"}})

	wantReads := func(t *testing.T) {
		t.Helper()
		grabs := p.deps.schema.grabs
		reads := []struct {
			name string
			read func(r *bolttable.ReadTx) error
		}{
			{"Record", func(r *bolttable.ReadTx) error { _, _, err := grabs.Record(r, ids[0]); return err }},
			{"Current", func(r *bolttable.ReadTx) error { _, _, err := grabs.Current(r, k); return err }},
			{"Guard", func(r *bolttable.ReadTx) error { return grabs.Guard(r, k) }},
		}
		for _, rd := range reads {
			err := p.c.db.db.View(t.Context(), rd.read)
			wantCorruptNaming(t, rd.name+" over the corrupt record", err, "grabs.log")
		}
		var byCopy, bySeq []uint64
		err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
			err := grabs.ByCopy(r, k, func(rec *grablog.Record) (bool, error) { byCopy = append(byCopy, rec.ID); return true, nil })
			if err != nil {
				return err
			}
			return grabs.BySeq(r, &bolttable.Range{}, func(rec *grablog.Record) (bool, error) { bySeq = append(bySeq, rec.ID); return true, nil })
		})
		if err != nil {
			t.Errorf("listing the grab log beside the corrupt record: %v", err)
		}
		if !slices.Equal(byCopy, []uint64{newer}) {
			t.Errorf("ByCopy lists %v, want only the readable record [%d]", byCopy, newer)
		}
		if slices.Contains(bySeq, ids[0]) || !slices.Contains(bySeq, newer) {
			t.Errorf("BySeq lists %v, want %d and not the corrupt %d", bySeq, newer, ids[0])
		}
	}
	wantErrors := func(when string, n int) {
		t.Helper()
		if got := rec.CountLevel(slog.LevelError, "grab record does not decode"); got != n {
			t.Errorf("%s: %d ERROR lines naming the corrupt grab record, want %d", when, got, n)
		}
	}
	wantPasses := func(t *testing.T) {
		t.Helper()
		for _, kind := range []passes.Kind{passes.KindFull, passes.KindQuick} {
			p.clock.advance(time.Hour)
			f.serve(t, up, p.clock.now())
			if run := p.runExecuted(t, kind); run.Result != passes.ResultOK {
				t.Errorf("a %s pass beside the corrupt grab record = %q %v, want ok", kind, run.Result, run.Reasons)
			}
		}
	}
	wantReads(t)
	wantPasses(t)

	var batch, run uint64
	err := p.c.db.db.Write(t.Context(), opTestGrab, func(tx *store.Tx) (err error) {
		if batch, err = p.deps.schema.batches.Begin(tx, arrcmd.Credential{Kind: arrcmd.CredentialSession, ID: "s"}, []view.Key{k, other}); err != nil {
			return err
		}
		rec := startedRun(passes.KindFull, passes.SourceTimer, p.clock.now())
		run = rec.ID
		return p.deps.schema.runs.Begin(tx, rec)
	})
	if err != nil {
		t.Fatal(err)
	}
	sending := applyGrabs(t, p.c.db.db, p.deps.schema.grabs, grablog.Request{Copy: other, GUID: "other-guid", Attempt: grablog.Attempt{BatchID: batch}})[0]
	wantErrors("before the restart", 1)

	p.reopen(t, harnessOptions{noSeed: true})
	if got := resetNamespaces(rec); slices.Contains(got, store.NSGrabs.Name) {
		t.Errorf("the restart reset %v, want grabs kept", got)
	}
	wantErrors("after the restart", 2)
	if got, ok := rec.AttrValueExact("grab record does not decode", "record"); !ok || got != strconv.FormatUint(ids[0], 10) {
		t.Errorf("the start's corrupt grab record ERROR names record %q (logged %t), want %d", got, ok, ids[0])
	}
	if got, ok := rec.AttrValueExact("grab record does not decode", "table"); !ok || got != "grabs.log" {
		t.Errorf("the start's corrupt grab record ERROR names table %q (logged %t), want grabs.log", got, ok)
	}
	if got := p.runByID(t, run); got.Result != passes.ResultInterrupted {
		t.Errorf("run %d after the restart = %+v, want finished interrupted", run, got)
	}
	b, _ := grabBatch(t, p.c.db.db, p.deps.schema.batches, batch)
	type lineEnd struct {
		key                view.Key
		state              arrcmd.LineState
		reason, answerCode string
	}
	var gotLines []lineEnd
	for _, l := range b.Lines {
		gotLines = append(gotLines, lineEnd{l.Copy, l.State, l.Reason, l.Code})
	}
	wantLines := []lineEnd{
		{k, arrcmd.LineReview, arrcmd.ReasonInterrupted, ""},
		{other, arrcmd.LineReview, arrcmd.ReasonGrabAnswer, string(grablog.AnswerInterrupted)},
	}
	if b.State != arrcmd.BatchInterrupted || !slices.Equal(gotLines, wantLines) {
		t.Errorf("batch after the restart = %s %+v, want interrupted with lines %+v", b.State, gotLines, wantLines)
	}
	grabs := p.deps.schema.grabs
	if got, _ := grabRecord(t, p.c.db.db, grabs, sending); grablog.StateOf(&got) != grablog.Unconfirmed {
		t.Errorf("the other copy's sending attempt after the restart = %s, want unconfirmed", grablog.StateOf(&got))
	}
	wantReads(t)
	wantPasses(t)

	p.c.db.db.RunCare(t.Context(), store.Daily, time.Now().Add(grablog.Kept+time.Hour), func() {})
	if n := rec.CountLevel(slog.LevelError, "store retention failed"); n != 0 {
		t.Errorf("the daily retention beside the corrupt record failed %d times, want 0", n)
	}
	wantErrors("after the reads, the passes and the daily retention", 2)
	for _, id := range []uint64{newer, sending} {
		if _, found := grabRecord(t, p.c.db.db, grabs, id); found {
			t.Errorf("readable grab record %d is kept past its 365 days", id)
		}
	}
	err = p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error { _, _, err := grabs.Record(r, ids[0]); return err })
	wantCorruptNaming(t, "the corrupt record after the daily retention", err, "grabs.log")
}

func sameJudgement(a, b view.Copy) bool {
	return a.Shape == b.Shape && a.Judged.Action == b.Judged.Action
}

func wantCorruptNaming(t *testing.T, what string, err error, table string) {
	t.Helper()
	if !errors.Is(err, bolttable.ErrCorrupt) || !strings.Contains(err.Error(), table) {
		t.Errorf("%s = %v, want ErrCorrupt naming %s", what, err, table)
	}
}

// TestFindingsDuringWriteFault: a finding judged by a full check whose
// publish commit fails is not exported before the exit, the next start
// exports the reopened file's findings, and the finding is announced once,
// by the full check that commits it.
func TestFindingsDuringWriteFault(t *testing.T) {
	up := newUpstreamFakes(t)
	o := harnessOptions{}
	p := newPassHarness(t, up, o)
	ex := p.liveExecutor(t)
	base := crashLibraryBefore()
	firstFullCheck(t, p, &base)
	const movie, series = library.ArrRadarr + "/1001", library.ArrSonarr + "/1"

	standing := crashLibraryBefore()
	standing.copies[2].Group = otherGroup
	p.clock.advance(time.Hour)
	standing.serve(t, up, p.clock.now())
	if out := submit(t, ex, passes.KindFull); !out.OK {
		t.Fatalf("the full check judging the movie's finding = %+v, want ok", out)
	}
	committed := p.scrape(t).releaseFindings()
	if s, ok := committed[movie]; !ok || s.value != 1 || len(committed) != 1 {
		t.Fatalf("release findings after the committed publish = %v, want the movie's alone at 1", committed)
	}
	wantCommitted := func(what string) {
		t.Helper()
		got := p.scrape(t).releaseFindings()
		if s := got[movie]; len(got) != 1 || s.value != 1 || !maps.Equal(s.labels, committed[movie].labels) {
			t.Errorf("%s: release findings = %v, want the committed state's %v", what, got, committed)
		}
	}

	faulted := crashLibraryBefore()
	faulted.copies[0].Group, faulted.copies[2].Group = otherGroup, otherGroup
	p.armed.arm(syscall.ENOSPC)
	p.clock.advance(time.Hour)
	faulted.serve(t, up, p.clock.now())
	if out := submit(t, ex, passes.KindFull); out.OK {
		t.Fatalf("the full check judging series 1's finding answered %+v, want not ok", out)
	}
	if n := p.armed.unknown.Load(); n != 1 {
		t.Errorf("OnCommitUnknown called %d times, want 1", n)
	}
	wantCommitted("after the failed publish, before the exit")

	p.armed.disarm()
	p.reopen(t, o)
	wantCommitted("after the next start")

	ex = p.liveExecutor(t)
	p.clock.advance(time.Hour)
	faulted.serve(t, up, p.clock.now())
	if out := submit(t, ex, passes.KindFull); !out.OK {
		t.Fatalf("the full check after the restart = %+v, want ok", out)
	}
	exportedAt := p.clock.now()
	if got := p.scrape(t).releaseFindings(); len(got) != 2 || got[movie].value != 1 || got[series].value != 1 {
		t.Errorf("release findings after the full check after the restart = %v, want the movie's and series 1's at 1", got)
	}
	p.clock.advance(time.Hour)
	faulted.serve(t, up, p.clock.now())
	if out := submit(t, ex, passes.KindFull); !out.OK {
		t.Fatalf("the second full check after the restart = %+v, want ok", out)
	}
	p.close(t)
	var announced []int64
	for _, r := range alertRows(t, dumpFile(t, p.deps.path)) {
		if r.Arr == library.ArrSonarr && r.AniListID == 1 {
			announced = append(announced, r.AnnouncedAt)
		}
	}
	if want := []int64{exportedAt.UnixMilli()}; !slices.Equal(announced, want) {
		t.Errorf("series 1's ledger.alerts announcements = %v, want one, by the full check that committed at %v", announced, want)
	}
}

// errGrow is what bbolt returns when it cannot grow the file: the errno
// survives as text only (https://github.com/etcd-io/bbolt/blob/v1.5.0/db.go#L1245).
var errGrow = errors.New("mmap allocate error: file resize error: truncate: no space left on device (ENOSPC)")

func TestGrowFailureCause(t *testing.T) {
	for name, tc := range map[string]struct {
		err   error
		cause string
	}{
		"an errno is named":        {err: syscall.ENOSPC, cause: "ENOSPC"},
		"a read-only filesystem":   {err: syscall.EROFS, cause: "EROFS"},
		"an I/O error":             {err: syscall.EIO, cause: "EIO"},
		"text naming ENOSPC alone": {err: errGrow, cause: "other"},
		"an errno nobody classes":  {err: syscall.EPERM, cause: "other"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := capture.Default(t)
			p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{testTables: true})
			h := p.h
			h.armed.arm(tc.err)
			if _, err := h.write(t.Context(), opTestPublish, 1); !errors.Is(err, bolttable.ErrCommit) {
				t.Fatalf("write = %v, want ErrCommit", err)
			}
			for key, want := range map[capture.AttrName]string{"cause": tc.cause, "op": opTestPublish.Name, "kind": string(opTestPublish.Kind)} {
				if got, ok := rec.AttrValueExact("store write failed", key); !ok || got != want {
					t.Errorf("ERROR %s = %q (logged %t), want %q", key, got, ok, want)
				}
			}
		})
	}
}
