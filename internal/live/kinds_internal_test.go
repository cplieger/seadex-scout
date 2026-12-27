package live

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// designKinds is the change kinds each recorded table's subjects speak for,
// written from the API contract rather than copied from byTable. A dismissal
// stands only while its copy holds its finding, so a copy speaks for its
// dismissal; the tables no view reads speak for none.
var designKinds = map[string][]wire.ChangeKind{
	"view.copies":            {wire.KindCopy, wire.KindDismissal},
	"inputs.catalogue":       {wire.KindEntry},
	"inputs.mapping":         {wire.KindEntry},
	"inputs.library":         {wire.KindEntry},
	"user.dismissals":        {wire.KindDismissal},
	"grabs.log":              {wire.KindGrabs},
	"arr.grab_progress":      {wire.KindGrabs},
	"arr.grab_batches":       {wire.KindGrabBatch},
	"runs.runs":              {wire.KindRuns},
	"runs.runs_latest":       {wire.KindRuns},
	"health.conditions":      {wire.KindHealth},
	"health.problems":        {wire.KindProblems},
	"user.seen":              {wire.KindLastSeen},
	"user.settings":          {wire.KindSettings},
	"view.view_meta":         {wire.KindSettings},
	"user.overrides":         {wire.KindOverrides},
	"user.feed_keys":         {wire.KindFeedKeys},
	"security.log":           {wire.KindSecurityLog},
	"security.log_classes":   {wire.KindSecurityLog},
	"feed.items":             {wire.KindFeed},
	"feed.generations":       {wire.KindFeed},
	"feed.offers":            {wire.KindCopy},
	"inputs.catalogue_meta":  {wire.KindUpstream},
	"inputs.library_meta":    {wire.KindArrTags, wire.KindUpstream},
	"inputs.mapping_meta":    {wire.KindUpstream},
	"telemetry.call_buckets": {wire.KindUpstream},
	"inputs.seadex_tags":     {wire.KindTags},
	"feed.owners":            {},
	"feed.titles":            {},
	"ledger.feed":            {},
	"ledger.alerts":          {},
	"meta.store":             {},
}

// memoryKinds are the kinds of live, the in-memory source, which follow no
// commit.
var memoryKinds = []wire.ChangeKind{wire.KindStoreHealth, wire.KindRunProgress, wire.KindGateState}

func tableName(s *store.TableSpec) string { return s.Namespace.Name + "." + s.Name }

func subjectOf(s *store.TableSpec) bolttable.Subject { return bolttable.Subject{s.Prefix, 0, 0, 0, 1} }

func TestKindsOfEveryTable(t *testing.T) {
	for _, s := range store.Tables() {
		name := tableName(&s)
		t.Run(name, func(t *testing.T) {
			got := kindsOf(subjectOf(&s))
			if s.Silent {
				if len(got) > 0 {
					t.Errorf("a table that records no subject speaks for %v", got)
				}
				return
			}
			want, listed := designKinds[name]
			if !listed {
				t.Fatalf("a recorded table with no kind in the design table")
			}
			if !slices.Equal(got, want) {
				t.Errorf("kinds %v, want %v", got, want)
			}
		})
	}
	t.Run("the design names only the store's tables", func(t *testing.T) {
		have := map[string]bool{}
		for _, s := range store.Tables() {
			have[tableName(&s)] = !s.Silent
		}
		for name := range designKinds {
			if !have[name] {
				t.Errorf("%s has kinds but is no recorded table of the store", name)
			}
		}
	})
}

// changeKinds is every ChangeKind constant internal/wire declares.
func changeKinds(t *testing.T) []wire.ChangeKind {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "wire", "enums.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []wire.ChangeKind
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, spec := range g.Specs {
			vs := spec.(*ast.ValueSpec)
			if id, ok := vs.Type.(*ast.Ident); !ok || id.Name != "ChangeKind" {
				continue
			}
			for _, v := range vs.Values {
				s, err := strconv.Unquote(v.(*ast.BasicLit).Value)
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, wire.ChangeKind(s))
			}
		}
	}
	if len(out) == 0 {
		t.Fatal("no ChangeKind constant found")
	}
	return out
}

func TestEveryKindHasATable(t *testing.T) {
	named := map[wire.ChangeKind]bool{}
	for _, s := range store.Tables() {
		for _, k := range kindsOf(subjectOf(&s)) {
			named[k] = true
		}
	}
	for _, k := range changeKinds(t) {
		if slices.Contains(memoryKinds, k) {
			if named[k] {
				t.Errorf("a table speaks for %s, which follows no commit", k)
			}
			continue
		}
		if !named[k] {
			t.Errorf("no table speaks for %s", k)
		}
	}
}

func TestKindsOfUnknownSubjects(t *testing.T) {
	cases := []struct {
		name string
		sub  bolttable.Subject
	}{
		{name: "a synthetic subject", sub: bolttable.Synthetic([]byte("E12345678"))},
		{name: "an empty subject", sub: bolttable.Subject{}},
		{name: "an unknown prefix", sub: bolttable.Subject{0x7F, 1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := kindsOf(c.sub); len(got) > 0 {
				t.Errorf("kinds %v, want none", got)
			}
		})
	}
}
