package main

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
)

// read runs fn on one moment of the harness's store.
func (p *passHarness) read(t harnessT, fn func(r *store.ReadTx) error) {
	t.Helper()
	if err := p.c.db.db.View(t.Context(), fn); err != nil {
		t.Fatalf("read the store: %v", err)
	}
}

// write runs fn in one write of the harness's store.
func (p *passHarness) write(t harnessT, fn func(tx *store.Tx) error) {
	t.Helper()
	if err := p.c.db.db.Write(t.Context(), opHarness, fn); err != nil {
		t.Fatalf("write the store: %v", err)
	}
}

// rows lists every row of tables as text, each table's in one fixed order,
// so two listings are equal when nothing in them was changed.
func (p *passHarness) rows(t harnessT, tables ...string) string {
	t.Helper()
	var out strings.Builder
	for _, table := range tables {
		var lines []string
		err := p.armed.db.Read(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) (err error) {
			lines, err = sqlitestore.All(ctx, tx, rowText, "select * from "+table)
			return err
		})
		if err != nil {
			t.Fatalf("read %s: %v", table, err)
		}
		slices.Sort(lines)
		fmt.Fprintf(&out, "%s:\n%s\n", table, strings.Join(lines, "\n"))
	}
	return out.String()
}

func rowText(rows *sql.Rows) (string, error) {
	columns, err := rows.Columns()
	if err != nil {
		return "", err
	}
	values, dest := make([]any, len(columns)), make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}
	if err := rows.Scan(dest...); err != nil {
		return "", err
	}
	return fmt.Sprintf("%#v", values), nil
}

// lineDiff names the first differing line of two listings, "" for none.
func lineDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := range max(len(w), len(g)) {
		var wl, gl string
		if i < len(w) {
			wl = w[i]
		}
		if i < len(g) {
			gl = g[i]
		}
		if wl != gl {
			return fmt.Sprintf("line %d:\n  want %s\n  got  %s", i+1, wl, gl)
		}
	}
	return ""
}

// inputTables are the tables of what the checks fetched.
var inputTables = []string{"catalogue", "catalogue_fetch", "libraries", "library_items", "library_reads", "map_entries", "map_anidb", "map_release"}

// component is the health of component id now; found is false when nothing
// was observed of it.
func (p *passHarness) component(t harnessT, id string) (c healthstate.Condition, found bool) {
	t.Helper()
	p.read(t, func(r *store.ReadTx) (err error) {
		c, found, err = p.deps.schema.health.Condition(r, id, p.clock.now())
		return err
	})
	return c, found
}

// breakPart makes a saved settings part unreadable.
func (p *passHarness) breakPart(t harnessT, part settings.PartName) {
	t.Helper()
	p.write(t, func(tx *store.Tx) error {
		n, err := tx.Exec("update settings set body = '[1]' where part = ?", string(part))
		if err == nil && n != 1 {
			t.Fatalf("no %s part is saved", part)
		}
		return err
	})
}

// alertRow is one row of the alerts table.
type alertRow struct {
	Arr         string
	AniListID   int
	AnnouncedAt int64
	ResolvedAt  int64
	GoneAt      int64
	Forfeited   bool
}

func (a alertRow) key() view.Key { return view.Key{Arr: a.Arr, AniListID: a.AniListID} }

// alertRows reads every row of the alerts table, by copy.
func (p *passHarness) alertRows(t harnessT) map[view.Key][]alertRow {
	t.Helper()
	out := map[view.Key][]alertRow{}
	p.read(t, func(r *store.ReadTx) error {
		rows, err := store.All(r, func(scan store.Scan) (a alertRow, err error) {
			err = scan(&a.AniListID, &a.Arr, &a.AnnouncedAt, &a.ResolvedAt, &a.GoneAt, &a.Forfeited)
			return a, err
		}, "select al_id, arr, announced_at, resolved_at, gone_at, forfeited from alerts order by al_id, arr, finding")
		clear(out)
		for _, a := range rows {
			out[a.key()] = append(out[a.key()], a)
		}
		return err
	})
	return out
}

// grabs are the last week's grabs as the screens read them, newest first.
func (p *passHarness) grabs(t harnessT) []grablog.Grab {
	t.Helper()
	var out []grablog.Grab
	p.read(t, func(r *store.ReadTx) error {
		g, err := p.deps.schema.grabs.Read(r)
		if err == nil {
			out = g.Since(time.Time{})
		}
		return err
	})
	return out
}

// attempts are the stored grab attempts, oldest first.
func (p *passHarness) attempts(t harnessT) []grablog.Attempt {
	t.Helper()
	var out []grablog.Attempt
	for _, g := range p.grabs(t) {
		if g.Attempt != nil {
			out = append(out, *g.Attempt)
		}
	}
	slices.SortFunc(out, func(a, b grablog.Attempt) int { return int(a.ID) - int(b.ID) })
	return out
}

// sendGrab stores a as a grab about to be sent and returns its id.
func (p *passHarness) sendGrab(t harnessT, a *grablog.Attempt) (id uint64) {
	t.Helper()
	p.write(t, func(tx *store.Tx) (err error) {
		id, err = p.deps.schema.grabs.Request(tx, a)
		return err
	})
	return id
}

// watchRound ticks the composed arr watch once for each arr it reads, each
// from the harness clock's now, as one round of its loop does.
func (p *passHarness) watchRound(t harnessT) {
	t.Helper()
	for _, tg := range p.c.fetch.watched() {
		if err := p.c.watch.Tick(t.Context(), p.clock.now(), tg.Name, tg.Arr, func() {}); err != nil {
			t.Fatalf("the %s tick: %v", tg.Name, err)
		}
	}
}

// runRows reads every stored run, by id.
func (p *passHarness) runRows(t harnessT) []passes.Record {
	t.Helper()
	var out []passes.Record
	p.read(t, func(r *store.ReadTx) error {
		ids, err := store.All(r, store.Column[uint64], "select id from runs order by id")
		if err != nil {
			return err
		}
		out = nil
		for _, id := range ids {
			rec, _, err := p.deps.schema.runs.Run(r, id)
			if err != nil {
				return err
			}
			out = append(out, rec)
		}
		return nil
	})
	return out
}

// testRunIDs gives startedRun's ids, far above the ones a harness executor
// gives, so a pass the harness runs later never meets a test's row.
var testRunIDs atomic.Uint64

func init() { testRunIDs.Store(1 << 32) }

// startedRun is an open run row of kind from src, queued and started at at.
func startedRun(kind passes.Kind, src passes.Source, at time.Time) *passes.Record {
	return &passes.Record{
		Queued: at, Started: at, Kind: kind, Trigger: src, Phase: passes.PhaseStarted, ID: testRunIDs.Add(1),
	}
}

// finishedRun writes rec's start row and its finish f in tx.
func finishedRun(tx *store.Tx, runs *passes.Tables, rec *passes.Record, f *passes.Finish) error {
	if err := runs.Begin(tx, rec); err != nil {
		return err
	}
	rec.Finish = *f
	_, err := runs.Finish(tx, rec)
	return err
}

// seen reads the seen mark of account user.
func (p *passHarness) seen(t harnessT, user string) (m triage.Mark, found bool) {
	t.Helper()
	p.read(t, func(r *store.ReadTx) (err error) {
		m, found, err = p.deps.schema.triage.Seen(r, user)
		return err
	})
	return m, found
}

// libraryBefore and libraryAfter are two libraries a full check publishes one
// after the other: a copy gains a finding, a copy goes and a copy arrives.
func libraryBefore() libraryFixture {
	return libraryFixture{
		copies:  []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}, {ID: 2, Group: otherGroup, Size: gib}, {ID: 1001, Group: bestGroup, Size: gib}},
		entries: map[int]int64{1: gib, 2: gib, 3: gib, 1001: gib},
	}
}

func libraryAfter() libraryFixture {
	return libraryFixture{
		copies:  []fixtureCopy{{ID: 1, Group: otherGroup, Size: gib}, {ID: 3, Group: otherGroup, Size: gib}, {ID: 1001, Group: bestGroup, Size: gib}},
		entries: map[int]int64{1: gib, 2: gib, 3: gib, 1001: gib},
	}
}

// publishState is what a publish leaves: the copies and both arrs' items.
type publishState struct {
	copies         map[view.Key]view.Copy
	sonarr, radarr map[int]library.Item
}

func readPublishState(t *testing.T, p *passHarness) publishState {
	t.Helper()
	return publishState{copies: p.copies(t), sonarr: p.libraryItems(t, library.ArrSonarr), radarr: p.libraryItems(t, library.ArrRadarr)}
}

// wantPublishState fails unless got is want whole.
func wantPublishState(t *testing.T, got, want publishState, which string) {
	t.Helper()
	if !reflect.DeepEqual(got.copies, want.copies) {
		t.Errorf("copies = %v\nwant %s publish's %v", got.copies, which, want.copies)
	}
	if !reflect.DeepEqual(got.sonarr, want.sonarr) || !reflect.DeepEqual(got.radarr, want.radarr) {
		t.Errorf("library items = %v, %v\nwant %s publish's %v, %v", got.sonarr, got.radarr, which, want.sonarr, want.radarr)
	}
}

// liveFile is the path of the store's file in dir.
func liveFile(dir string) string { return filepath.Join(store.LiveDir(dir), "seadex-scout.db") }

// writeStoreFile leaves a store with one write in dir and returns its file.
func writeStoreFile(t *testing.T, dir string) string {
	t.Helper()
	st, err := store.Open(t.Context(), dir, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Write(t.Context(), opHarness, func(tx *store.Tx) error { _, err := tx.Seq(); return err }); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return liveFile(dir)
}

// garbageStore leaves a file that is no database in the store's place.
func garbageStore(t *testing.T, dir string) string {
	t.Helper()
	path := writeStoreFile(t, dir)
	if err := os.WriteFile(path, bytes.Repeat([]byte("not a store "), 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// otherBuildStore leaves the store of a build with other tables in dir.
func otherBuildStore(t *testing.T, dir string) string {
	t.Helper()
	set, err := sqlitestore.Create(t.Context(), sqlitestore.Config{Dir: store.LiveDir(dir), Version: "other", Files: []sqlitestore.File{{
		Name: "seadex-scout", Parts: []sqlitestore.Part{{Name: "app", Steps: []sqlitestore.Step{{SQL: "create table other (id integer primary key) strict;"}}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := set.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	return liveFile(dir)
}

// peopleFile is the path of the people's file in dir.
func peopleFile(dir string) string { return filepath.Join(store.LiveDir(dir), "accounts.db") }

// breakPeopleFile leaves a file that is no database in its place.
func breakPeopleFile(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(peopleFile(dir), bytes.Repeat([]byte("not a store "), 4096), 0o600); err != nil {
		t.Fatal(err)
	}
}

func losePeopleFile(t *testing.T, dir string) {
	t.Helper()
	if err := os.Remove(peopleFile(dir)); err != nil {
		t.Fatal(err)
	}
}
