package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
)

// TestOneClock runs one executed full check on a harness clock five years
// from the wall clock: every stamp the pass stores reads the harness clock.
func TestOneClock(t *testing.T) {
	far := time.Date(2031, 6, 1, 9, 30, 0, 0, time.UTC)
	dir := t.TempDir()
	p := &passHarness{up: newUpstreamFakes(t), clock: &harnessClock{t: far}, armed: &armedFault{}, dir: dir}
	p.compose(t, harnessOptions{})
	t.Cleanup(func() { p.close(t) })
	f := skipFixture()
	f.serve(t, p.up, p.clock.now())

	rec := p.runExecuted(t, passes.KindFull)
	for name, at := range map[string]time.Time{"queued": rec.Queued, "started": rec.Started, "finished": rec.At} {
		if !at.Equal(far) {
			t.Errorf("the run row's %s = %v, want the daemon clock's %v", name, at, far)
		}
	}
	for _, phase := range slices.Sorted(maps.Keys(rec.Durations)) {
		if d := rec.Durations[phase]; d != 0 {
			t.Errorf("phase %s lasted %v on a clock that did not move, want 0", phase, d)
		}
	}

	st, err := p.c.db.state.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Library.TakenAt.Equal(far) {
		t.Errorf("the library walk's taken at = %v, want %v", st.Library.TakenAt, far)
	}
	if !st.Mapping.FetchedAt.Equal(far) {
		t.Errorf("the mapping's fetched at = %v, want %v", st.Mapping.FetchedAt, far)
	}
}

// TestDaemonDepsOneClock checks the daemon's composition: the run a previous
// process left open closes at the clock daemonDeps hands compose, so the
// schema's tables and the executor stamp the run rows from one source.
func TestDaemonDepsOneClock(t *testing.T) {
	far := time.Date(2031, 6, 1, 9, 30, 0, 0, time.UTC)
	d, err := daemonDeps(nil, &harnessClock{t: far})
	if err != nil {
		t.Fatal(err)
	}
	if got := d.clock.Now(); !got.Equal(far) {
		t.Fatalf("composeDeps.clock reads %v, want %v", got, far)
	}
	db, err := store.Open(t.Context(), t.TempDir(), store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	open := startedRun(passes.KindFull, passes.SourceTimer, far.Add(-time.Hour))
	id := open.ID
	if err := db.Write(t.Context(), passes.OpRunStart, func(tx *store.Tx) error {
		return d.schema.runs.Begin(tx, open)
	}); err != nil {
		t.Fatal(err)
	}
	if err := startTransaction(t.Context(), db, &d.schema); err != nil {
		t.Fatal(err)
	}
	var rec passes.Record
	if err := db.View(t.Context(), func(r *store.ReadTx) error {
		rec, _, err = d.schema.runs.Run(r, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if rec.Result != passes.ResultInterrupted || !rec.At.Equal(far) {
		t.Errorf("the open run closed as %s at %v, want interrupted at the composed clock's %v", rec.Result, rec.At, far)
	}
}

// clockReader is a reference to package time's wall clock in a non-test
// file: file is module-relative, fn the enclosing declaration.
type clockReader struct {
	file, fn, name string
}

func (c clockReader) key() string { return c.file + ":" + c.fn }

// wallClockReaders lists every reference to time.Now, time.Since and
// time.Until in the module's non-test Go files, except the composition
// root's and internal/clock's.
func wallClockReaders(t *testing.T) []clockReader {
	t.Helper()
	t.Chdir(repoRoot)
	var out []clockReader
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(path)
		if d.IsDir() {
			if rel != "." && (d.Name() == "testdata" || d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".") || rel == "internal/clock" || rel == "client") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") || strings.HasPrefix(rel, "cmd/") {
			return nil
		}
		out = append(out, fileClockReaders(t, path, rel)...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func fileClockReaders(t *testing.T, path, rel string) []clockReader {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	timeName := ""
	for _, im := range f.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); p == "time" {
			timeName = "time"
			if im.Name != nil {
				timeName = im.Name.Name
			}
		}
	}
	if timeName == "" || timeName == "_" {
		return nil
	}
	var out []clockReader
	for _, decl := range f.Decls {
		fn := declName(decl)
		ast.Inspect(decl, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			x, ok := sel.X.(*ast.Ident)
			if ok && x.Name == timeName && slices.Contains([]string{"Now", "Since", "Until"}, sel.Sel.Name) {
				out = append(out, clockReader{file: rel, fn: fn, name: "time." + sel.Sel.Name})
			}
			return true
		})
	}
	return out
}

// declName is decl's function as go vet prints it, (*T).M, T.M or F, and
// "var" for a package-level declaration.
func declName(decl ast.Decl) string {
	fd, ok := decl.(*ast.FuncDecl)
	if !ok {
		return "var"
	}
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return fd.Name.Name
	}
	recv := fd.Recv.List[0].Type
	if star, ok := recv.(*ast.StarExpr); ok {
		return "(*" + typeName(star.X) + ")." + fd.Name.Name
	}
	return typeName(recv) + "." + fd.Name.Name
}

// typeName is a receiver type's name without its type parameters.
func typeName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.IndexExpr:
		return typeName(x.X)
	case *ast.IndexListExpr:
		return typeName(x.X)
	case *ast.Ident:
		return x.Name
	}
	return "?"
}

// wallClockAllowed are the readers of the wall clock that stamp no daemon
// state, by file and function, each with what it measures. A nil-clock
// default is listed only where the composition root passes the daemon's.
var wallClockAllowed = map[string]string{
	"internal/passes/executor.go:WallClock.Now":               "the daemon's clock itself",
	"internal/fakeup/clock.go:(*Clock).Now":                   "the test upstreams' fake clock, an offset on the wall clock",
	"internal/fakeup/clock.go:(*Clock).Advance":               "the fake clock's advance",
	"internal/passes/executor.go:(*Executor).runOne":          "the trigger result's Duration, a latency",
	"internal/scout/scout.go:(*Scout).reconcile":              "the cycle's duration, a latency",
	"internal/scout/scout.go:(*Scout).finishInterruptedMatch": "the interrupted cycle's duration, a latency",
	"internal/indexer/prowlarr.go:(*upstream).search":         "a Prowlarr search's latency",
	"internal/indexer/query.go:(*Indexer).broadResults":       "how much of the reply budget the first query took",
	"internal/indexer/query.go:(*Indexer).fetchRaw":           "the start of the reply budget; it stamps no app row",
	"internal/anilist/anilist.go:(*throttle).wait":            "the rate limiter's slot wait, held in memory",
	"internal/anilist/anilist.go:(*throttle).reserveSlot":     "the rate limiter's next slot, held in memory",
	"internal/anilist/anilist.go:(*throttle).penalize":        "the rate limiter's 429 back-off, held in memory",
	"internal/anilist/anilist.go:resetWait":                   "the wait until AniList's rate-limit reset header",
	"internal/server/server.go:(*Server).split":               "a response's write deadline",
	"internal/server/data.go:(*dataRoutes).backup":            "the download's write deadline",
	"internal/live/live.go:(*watcher).arm":                    "a stream's credential deadline timer",
	"internal/live/live.go:passed":                            "whether a stream's credential deadline passed",
	"internal/server/guard.go:NewGuard":                       "the recent sign-in window, against access's wall-clock sign-in times",
	"internal/arrwalk/connection.go:check":                    "a connection test's deadline",
	"internal/arrwalk/arrwalk.go:NewWalker":                   "Config.Now's nil default; the root passes the daemon's clock",
	"internal/mapping/mapping.go:NewLoader":                   "WithClock's default; the root passes the daemon's clock",
	"internal/match/match.go:New":                             "Config.Now's nil default; the root passes the daemon's clock",
	"internal/scout/scout.go:newCore":                         "Deps.Now's nil default; the root passes the daemon's clock",
	"internal/indexer/indexer.go:New":                         "Config.Now's nil default; the root passes the daemon's clock",
	"internal/indexer/writer.go:NewFeedWriter":                "FeedWriterConfig.Now's nil default; the root passes the daemon's clock",
	"internal/server/reads.go:(*Reads).now":                   "Reads.Now's nil default; the root passes the daemon's clock",
	"internal/boltstore/open.go:(*Options).now":               "Options.Now's nil default; it stamps no app row",
	"internal/obs/problems.go:(*Tables).Read":                 "Tables.Now's nil default; the root passes the daemon's clock",
	"internal/store/backup.go:(*Store).BackupFault":           "whether a backup is late, by the clock sqlitestore makes them on",
	"internal/store/store.go:(*Options).now":                  "Options.Now's nil default; the root passes the daemon's clock",
}

// TestClockSingleSource checks that daemon state takes its time from the
// daemon's one clock: outside the composition root and internal/clock, a
// non-test file reads the wall clock only where wallClockAllowed lists it.
func TestClockSingleSource(t *testing.T) {
	var stray []string
	seen := map[string]bool{}
	for _, r := range wallClockReaders(t) {
		seen[r.key()] = true
		if _, ok := wallClockAllowed[r.key()]; !ok {
			stray = append(stray, r.key()+" "+r.name)
		}
	}
	slices.Sort(stray)
	if stray = slices.Compact(stray); len(stray) > 0 {
		t.Errorf("wall-clock readers outside the composition root and internal/clock:\n%s", strings.Join(stray, "\n"))
	}
	for _, k := range slices.Sorted(maps.Keys(wallClockAllowed)) {
		if !seen[k] {
			t.Errorf("wallClockAllowed lists %s, which reads no wall clock", k)
		}
	}
}
