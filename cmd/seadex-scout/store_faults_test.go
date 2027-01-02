package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/scheduler/v3/trigger"
	"github.com/cplieger/go/sqlitestore"
	sqltest "github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/status"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// noRoom is the ERROR of a write the disk had no room for.
const noRoom = "store.write.no_room"

// TestUnknownWriteExits: a write nobody knows the end of answers 502
// outcome_unknown, stops the store and asks the daemon to exit once; every
// later write is refused without running, and the next start holds the write
// whole or not at all.
func TestUnknownWriteExits(t *testing.T) {
	for name, stored := range map[string]bool{"lost": sqltest.Lost, "stored after all": sqltest.Stored} {
		t.Run(name, func(t *testing.T) {
			rec := capture.Default(t)
			p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
			finding, _, _, keys := triageFixture(t, p)
			owner := p.ownerSession(t, time.Now())
			tag := section[settings.Filters](t, p, owner, settings.SectionFilters).Tag
			sqltest.LoseTrack(t, p.armed.db, stored)

			save := p.request(t, owner, http.MethodPut, "/api/settings/filters", sectionBody(t, wholeFilters(&settings.Filters{RequireDualAudio: true})))
			save.Header.Set("If-Match", strconv.Quote(tag))

			w := p.dismiss(t, owner, finding, keys[finding])
			wantRouteError(t, "the dismissal whose end nobody knows", w, http.StatusBadGateway, wire.CodeOutcomeUnknown)
			var env httpwire.Envelope
			if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || env.Detail != nil {
				t.Errorf("the outcome_unknown envelope = %s (%v), want no detail", w.Body, err)
			}

			wantRouteError(t, "a save after it", p.serveDaemon(t, save),
				http.StatusServiceUnavailable, wire.CodeStoreUnavailable)
			ran := false
			if err := p.c.db.db.Write(t.Context(), store.OpSettings, func(*store.Tx) error { ran = true; return nil }); !errors.Is(err, store.ErrStopping) || ran {
				t.Errorf("a write after it = %v (ran %t), want ErrStopping and its body never run", err, ran)
			}
			if n := p.armed.unknown.Load(); n != 1 {
				t.Errorf("the daemon was asked to exit %d times, want once", n)
			}
			wantOneWriteFailed(t, rec, triage.OpDismissals)

			p.reopen(t, harnessOptions{})
			want := 0
			if stored {
				want = 1
			}
			if n := storetest.Count(t, p.c.db.db, "dismissals", ""); n != want {
				t.Errorf("%d dismissals after the restart, want %d", n, want)
			}
		})
	}
}

// wantOneWriteFailed fails t unless rec holds one "store.write.failed"
// ERROR, naming op.
func wantOneWriteFailed(t *testing.T, rec *capture.Recorder, op store.Op) {
	t.Helper()
	if n := rec.CountLevel(slog.LevelError, "store.write.failed"); n != 1 {
		t.Fatalf("%q logged %d times at ERROR, want 1", "store.write.failed", n)
	}
	if got, _ := rec.AttrValueExact("store.write.failed", "op"); got != op.Name {
		t.Errorf("store.write.failed op = %q, want %q", got, op.Name)
	}
}

// TestAFullDiskRefusesOneWrite: a write there is no room for answers 503,
// saves nothing and leaves the daemon running; once there is room the same
// write goes through.
func TestAFullDiskRefusesOneWrite(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	finding, _, _, keys := triageFixture(t, p)
	owner := p.ownerSession(t, time.Now())
	before := p.rows(t, "dismissals", "copies")
	limit := func(bytes int64) {
		t.Helper()
		if err := p.armed.db.Limit(t.Context(), bytes); err != nil {
			t.Fatal(err)
		}
	}
	limit(1)
	// A row larger than what is free in the file finds the disk full.
	big := make([]byte, 1<<20)
	if err := p.c.db.db.Write(t.Context(), opHarness, func(tx *store.Tx) error {
		_, err := tx.Exec("insert into feed_titles (item, title) values ('big', hex(?))", big)
		return err
	}); !errors.Is(err, store.ErrFull) {
		t.Fatalf("a write past the limit = %v, want ErrFull", err)
	}
	if n := rec.CountLevel(slog.LevelError, noRoom); n != 1 {
		t.Errorf("%d ERROR lines of a full disk, want 1: %v", n, rec.Messages())
	}
	limit(sqlitestore.NoLimit)

	p.armed.arm(store.ErrFull)
	wantRouteError(t, "a dismissal on a full disk", p.dismiss(t, owner, finding, keys[finding]), http.StatusInsufficientStorage, "store_full")
	if diff := lineDiff(before, p.rows(t, "dismissals", "copies")); diff != "" {
		t.Errorf("the refused dismissal changed the store: %s", diff)
	}
	if n := p.armed.unknown.Load(); n != 0 {
		t.Errorf("the daemon was asked to exit %d times, want never: nothing was saved, and that is known", n)
	}
	p.armed.disarm()
	decodeAnswer[wire.Dismissal](t, "the dismissal once there is room", p.dismiss(t, owner, finding, keys[finding]), http.StatusOK)
}

// publishFault is how a full check's publish fails: refused, after which the
// daemon goes on, or with an end nobody knows, after which it starts again.
type publishFault struct {
	name    string
	unknown bool
}

var publishFaults = []publishFault{{name: "refused"}, {name: "an end nobody knows", unknown: true}}

// faultedFullCheck runs a full check on ex over f whose publish fails as pf
// says, and returns its run's id. After an unknown end the store answers
// nothing any more, a read neither.
func (p *passHarness) faultedFullCheck(t *testing.T, ex *passes.Executor, pf publishFault, f *libraryFixture) uint64 {
	t.Helper()
	p.clock.advance(time.Hour)
	f.serve(t, p.up, p.clock.now())
	reached, release := p.up.hold("seadex")
	ticket, err := ex.Submit(passes.Request{Kind: passes.KindFull, Source: passes.SourceTimer})
	if err != nil {
		t.Fatal(err)
	}
	// The run's start row is stored by now, so the pass's next write is its
	// publish.
	within(t, reached, "the full check did not call SeaDex within a minute")
	run := ex.Work().Running.ID
	if pf.unknown {
		sqltest.LoseTrack(t, p.armed.db, sqltest.Lost)
	} else {
		p.armed.armOp(scout.OpPublish.Name, store.ErrFull)
	}
	release()
	if out := answer(t, ticket); out.OK {
		t.Errorf("a full check whose publish failed answered %+v, want not ok", out)
	}
	p.armed.disarm()
	exits := int64(0)
	if pf.unknown {
		exits = 1
	}
	if n := p.armed.unknown.Load(); n != exits {
		t.Errorf("the daemon was asked to exit %d times, want %d", n, exits)
	}
	return run
}

// TestPublishFaultStoresNothing: a full check whose publish fails stores
// nothing but its own end, and the next scheduled one fetches again and
// publishes: at once after a refused write, after a restart when nobody knew
// the write's end.
func TestPublishFaultStoresNothing(t *testing.T) {
	t.Parallel()
	for _, pf := range publishFaults {
		t.Run(pf.name, func(t *testing.T) {
			up := newUpstreamFakes(t)
			p := newPassHarness(t, up, harnessOptions{})
			before, after := libraryBefore(), libraryAfter()
			firstFullCheck(t, p, &before)
			stored := readPublishState(t, p)
			ex := p.liveExecutor(t)

			run := p.faultedFullCheck(t, ex, pf, &after)
			want := passes.ResultFailed
			if pf.unknown {
				p.reopen(t, harnessOptions{})
				ex, want = p.liveExecutor(t), passes.ResultInterrupted
			}
			wantPublishState(t, readPublishState(t, p), stored, "the previous")
			if got := p.runByID(t, run); got.Kind != passes.KindFull || got.Result != want || got.At.IsZero() {
				t.Errorf("the faulted run = %s %q at %v, want a full check ended %q", got.Kind, got.Result, got.At, want)
			}

			calls := up.networkCalls()
			p.clock.advance(time.Hour)
			after.serve(t, up, p.clock.now())
			if out := submit(t, ex, passes.KindFull); !out.OK {
				t.Errorf("the next scheduled full check = %+v, want ok", out)
			}
			if up.networkCalls() == calls {
				t.Error("the next scheduled full check made no upstream call, want it to fetch again")
			}
			wantAfterPublished(t, readPublishState(t, p))
			wantAPIStore(t, p.c.reads, "after the next full check published", wire.HealthOK, "")
		})
	}
}

// liveExecutor runs an executor over p, as the daemon does, until the test
// ends.
func (p *passHarness) liveExecutor(t *testing.T) *passes.Executor {
	t.Helper()
	ex := newPassExecutor(p.c, passes.NewCadenceSource(passes.Scheduled(time.Hour), time.Time{}), nil)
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
	return answer(t, ticket)
}

// answer is ticket's pass's answer, within a minute.
func answer(t *testing.T, ticket *passes.Ticket) trigger.Result {
	t.Helper()
	select {
	case out := <-ticket.Result():
		return out
	case <-time.After(time.Minute):
		t.Fatal("the pass did not answer within a minute")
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
func (p *passHarness) runByID(t *testing.T, id uint64) (rec passes.Record) {
	t.Helper()
	var found bool
	p.read(t, func(r *store.ReadTx) (err error) {
		rec, found, err = p.c.schema.runs.Run(r, id)
		return err
	})
	if !found {
		t.Fatalf("run %d is not stored", id)
	}
	return rec
}

func within(t *testing.T, reached <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-reached:
	case <-time.After(time.Minute):
		t.Fatal(msg)
	}
}

// wantAfterPublished fails t unless got is libraryAfter's publish: copy 2
// gone, copy 3 arrived, copy 1 holding a finding, and both arrs' library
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

// sameJudgement reports whether a and b were judged alike.
func sameJudgement(a, b view.Copy) bool {
	return a.Shape == b.Shape && a.Judged.Action == b.Judged.Action
}

// otherRows is every row of every table but the runs, the health facts and
// the counters every write moves.
func (p *passHarness) otherRows(t *testing.T) string {
	t.Helper()
	var tables []string
	p.read(t, func(r *store.ReadTx) (err error) {
		tables, err = store.All(r, store.Column[string], `select name from sqlite_schema where type = 'table'
			and name not in ('runs', 'health', 'meta') and name not like 'sqlite%' order by name`)
		return err
	})
	return p.rows(t, tables...)
}

// TestDamagedStoreWhileServing: a pass that meets damage in the file fails
// store_corrupt and writes only its run and what it saw of health; the store
// component turns Failing, open pages hear of it once, and one ERROR says
// what to do. The process goes on, since no write's end is in doubt.
func TestDamagedStoreWhileServing(t *testing.T) {
	rec := capture.Default(t)
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	s := p.openStream(t, p.ownerSession(t, time.Now()))
	before := p.otherRows(t)
	ex := p.liveExecutor(t)

	for i, kind := range []passes.Kind{passes.KindFull, passes.KindQuick} {
		p.clock.advance(time.Hour)
		f.serve(t, up, p.clock.now())
		undo := sqltest.FailReads(t, p.armed.db, sqlitestore.ErrDamaged)
		out := submit(t, ex, kind)
		undo()
		if run := p.lastRun(t); out.OK || run.Kind != kind || run.Result != passes.ResultFailed || !slices.Equal(run.Reasons, []string{passes.ReasonStoreCorrupt}) {
			t.Errorf("a %s pass over a damaged file = %+v, run %s %q %v; want failed store_corrupt", kind, out, run.Kind, run.Result, run.Reasons)
		}
		if i == 0 {
			s.wantStoreHealth(t, "the first pass over the damaged file")
		} else {
			s.noStoreHealth(t, "a second pass over it")
		}
	}
	if diff := lineDiff(before, p.otherRows(t)); diff != "" {
		t.Errorf("the failed passes wrote more than their runs and health: %s", diff)
	}
	if n := rec.CountLevel(slog.LevelError, "store.file.damaged"); n != 1 {
		t.Errorf("%d ERROR lines of the damage, want 1", n)
	}
	if n := p.armed.unknown.Load(); n != 0 {
		t.Errorf("the daemon was asked to exit %d times, want never", n)
	}
	wantAPIStore(t, p.c.reads, "over the damaged file", wire.HealthFailing, "store_damaged")
}

// TestNoCheckIsLateAfterASaveWithAnUnknownEnd: the app waits with its exit for the key file, and
// until then it takes no save. The condition store_end_unknown tells that, and nothing beside it.
func TestNoCheckIsLateAfterASaveWithAnUnknownEnd(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	finding, _, _, keys := triageFixture(t, p)
	p.runComposedExecutor(t)
	sqltest.LoseTrack(t, p.armed.db, sqltest.Lost)
	p.dismiss(t, p.ownerSession(t, time.Now()), finding, keys[finding])
	if out := submit(t, p.c.ex, passes.KindQuick); out.OK {
		t.Errorf("a check after it = %+v, want none begun", out)
	}
	if wrong, _ := p.c.reads.Wrong(t.Context()); !slices.ContainsFunc(wrong, func(c health.Condition) bool { return c.Code == sqlitestore.CondUnknown }) {
		t.Errorf("the conditions are %+v, want store_end_unknown among them", wrong)
	}
	if got, _ := p.scrape(t).value(seriesDeadline, nil); got != 0 {
		t.Errorf("%s = %v, want none that a rule can find passed", seriesDeadline, got)
	}
}

// TestTheStoreFolderGoesAway: the folder of the store goes away while the app runs. What is
// there is still read, each save is refused, no check begins, and no new, empty store is made.
// The condition stands at GET /api/status, in the metrics and once in the log, and nothing says
// beside it that a check is late, however long that takes. When the same folder is back,
// everything goes on, and the next check has its time from then.
func TestTheStoreFolderGoesAway(t *testing.T) {
	rec := capture.Default(t)
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	owner := p.ownerSession(t, time.Now())
	p.runComposedExecutor(t)
	ex := p.c.ex
	runs := len(p.runRows(t))
	library := p.call(t, owner, http.MethodGet, "/api/library", nil)
	save := func() *httptest.ResponseRecorder {
		t.Helper()
		tag := section[settings.Filters](t, p, owner, settings.SectionFilters).Tag
		r := p.request(t, owner, http.MethodPut, "/api/settings/filters", sectionBody(t, wholeFilters(&settings.Filters{RequireDualAudio: true})))
		r.Header.Set("If-Match", strconv.Quote(tag))
		return p.serveDaemon(t, r)
	}
	gone := func(what string, want bool) {
		t.Helper()
		for range 2 {
			p.c.tell(t.Context())
		}
		listed := slices.ContainsFunc(apiStatus(t, p.c.reads).Conditions.Conditions, func(c httpwire.Condition[status.ConditionCode]) bool {
			return c.Code == sqlitestore.CondGone && c.ID == "seadex-scout"
		})
		if listed != want {
			t.Errorf("%s: GET /api/status names store_gone: %t, want %t", what, listed, want)
		}
		if n, _ := p.scrape(t).value(seriesCondition, map[string]string{"code": sqlitestore.CondGone}); n == 1 != want {
			t.Errorf("%s: %s of store_gone = %v, want it at 1: %t", what, seriesCondition, n, want)
		}
	}
	gone("before", false)
	late := func(when string, want time.Time) {
		t.Helper()
		if slices.ContainsFunc(apiStatus(t, p.c.reads).Conditions.Conditions, func(c httpwire.Condition[status.ConditionCode]) bool {
			return c.Code == status.DeadlinePassed || c.Code == status.FullCheckStale
		}) {
			t.Errorf("%s: GET /api/status says that a check is late", when)
		}
		got, _ := p.scrape(t).value(seriesDeadline, nil)
		if want.IsZero() && got != 0 || !want.IsZero() && got != unixSeconds(want) {
			t.Errorf("%s: %s = %v, want %v", when, seriesDeadline, got, want)
		}
	}

	live, away := store.LiveDir(p.dir), filepath.Join(p.dir, "away")
	if err := os.Rename(live, away); err != nil {
		t.Fatal(err)
	}
	wantRouteError(t, "a save without the folder", save(), http.StatusServiceUnavailable, wire.CodeStoreUnavailable)
	if now := p.call(t, owner, http.MethodGet, "/api/library", nil); now.Code != http.StatusOK || now.Body.String() != library.Body.String() {
		t.Errorf("GET /api/library without the folder = %d %s, want what it said before", now.Code, now.Body)
	}
	if out := submit(t, ex, passes.KindQuick); out.OK || len(p.runRows(t)) != runs {
		t.Errorf("a check without the folder = %+v with %d runs kept, want none begun and %d", out, len(p.runRows(t)), runs)
	}
	gone("without the folder", true)
	p.clock.advance(20 * time.Hour)
	late("20 hours without the folder", time.Time{})
	p.clock.advance(60 * time.Hour)
	late("80 hours without the folder", time.Time{})
	if !rec.HasAttr("condition.state.began", "code", sqlitestore.CondGone) || rec.CountLevel(slog.LevelError, "condition.state.began") == 0 {
		t.Errorf("no ERROR line says that the folder is gone: %v", rec.Messages())
	}
	if made, err := os.Stat(live); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("something made %v in the place of the folder (%v)", made, err)
	}

	if err := os.Rename(away, live); err != nil {
		t.Fatal(err)
	}
	gone("with the folder back", false)
	late("with the folder back", p.clock.now().Add(3*time.Hour))
	if w := save(); w.Code != http.StatusOK {
		t.Errorf("a save with the folder back = %d %s, want 200", w.Code, w.Body)
	}
	if out := submit(t, ex, passes.KindQuick); !out.OK || len(p.runRows(t)) != runs+1 {
		t.Errorf("a check with the folder back = %+v with %d runs kept, want it done and %d", out, len(p.runRows(t)), runs+1)
	}
	if n := p.armed.unknown.Load(); n != 0 {
		t.Errorf("the daemon was asked to exit %d times, want never", n)
	}
}

// TestFindingsDuringWriteFault: a finding judged by a full check whose
// publish fails is not exported, a restart exports what the file holds, and
// the finding is announced once, by the full check that stores it.
func TestFindingsDuringWriteFault(t *testing.T) {
	t.Parallel()
	const movie, series = library.ArrRadarr + "/1001", library.ArrSonarr + "/1"
	for _, pf := range publishFaults {
		t.Run(pf.name, func(t *testing.T) {
			up := newUpstreamFakes(t)
			p := newPassHarness(t, up, harnessOptions{})
			ex := p.liveExecutor(t)
			base := libraryBefore()
			firstFullCheck(t, p, &base)

			full := func(f *libraryFixture, what string) {
				t.Helper()
				p.clock.advance(time.Hour)
				f.serve(t, up, p.clock.now())
				if out := submit(t, ex, passes.KindFull); !out.OK {
					t.Fatalf("%s = %+v, want ok", what, out)
				}
			}
			standing := libraryBefore()
			standing.copies[2].Group = otherGroup
			full(&standing, "the full check judging the movie's finding")
			stored := p.scrape(t).releaseFindings()
			if s, ok := stored[movie]; !ok || s.value != 1 || len(stored) != 1 {
				t.Fatalf("release findings after the stored publish = %v, want the movie's alone at 1", stored)
			}
			wantStored := func(what string) {
				t.Helper()
				got := p.scrape(t).releaseFindings()
				if s := got[movie]; len(got) != 1 || s.value != 1 || !maps.Equal(s.labels, stored[movie].labels) {
					t.Errorf("%s: release findings = %v, want the stored state's %v", what, got, stored)
				}
			}

			both := libraryBefore()
			both.copies[0].Group, both.copies[2].Group = otherGroup, otherGroup
			p.faultedFullCheck(t, ex, pf, &both)
			if !pf.unknown {
				wantStored("after the refused publish")
			}
			p.reopen(t, harnessOptions{})
			wantStored("after the next start")

			ex = p.liveExecutor(t)
			full(&both, "the full check after the restart")
			exportedAt := p.clock.now()
			if got := p.scrape(t).releaseFindings(); len(got) != 2 || got[movie].value != 1 || got[series].value != 1 {
				t.Errorf("release findings after it = %v, want the movie's and series 1's at 1", got)
			}
			full(&both, "the second full check after the restart")
			var announced []int64
			for _, r := range p.alertRows(t)[view.Key{Arr: library.ArrSonarr, AniListID: 1}] {
				announced = append(announced, r.AnnouncedAt)
			}
			if want := []int64{exportedAt.UnixMilli()}; !slices.Equal(announced, want) {
				t.Errorf("series 1's announcements = %v, want one, by the full check that stored it at %v", announced, want)
			}
		})
	}
}
