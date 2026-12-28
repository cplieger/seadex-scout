package main

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"testing"
)

// TestServerAndAdminHoldNoStore holds the call rule an import rule cannot:
// internal/server and internal/admin read the store through *store.Reader
// and hold no *store.Store: the test refuses every declaration and
// expression in their non-test code whose type is or is built from
// store.Store.
func TestServerAndAdminHoldNoStore(t *testing.T) {
	fset := token.NewFileSet()
	imp := importer.ForCompiler(fset, "source", nil)
	storePkg, err := imp.Import("github.com/cplieger/seadex-scout/internal/store")
	if err != nil {
		t.Fatal(err)
	}
	handle, ok := storePkg.Scope().Lookup("Store").(*types.TypeName)
	if !ok {
		t.Fatal("internal/store declares no Store type")
	}
	for _, dir := range []string{filepath.Join(repoRoot, "internal", "server"), filepath.Join(repoRoot, "internal", "admin")} {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			for _, at := range storeHandles(t, fset, imp, dir, handle.Type()) {
				t.Errorf("%s holds a *store.Store; take a *store.Reader or the owner package's writer", at)
			}
		})
	}
}

// storeHandles type-checks dir's non-test files and returns the position of
// each declaration and expression whose type names handle.
func storeHandles(t *testing.T, fset *token.FileSet, imp types.Importer, dir string, handle types.Type) []string {
	t.Helper()
	bp, err := build.ImportDir(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, name := range bp.GoFiles {
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}}
	conf := types.Config{Importer: imp}
	if _, err := conf.Check(bp.ImportPath, fset, files, info); err != nil {
		t.Fatal(err)
	}
	var at []string
	note := func(pos token.Pos, typ types.Type) {
		if typ != nil && names(typ, handle, nil) {
			p := fset.Position(pos)
			at = append(at, fmt.Sprintf("%s:%d", filepath.ToSlash(p.Filename), p.Line))
		}
	}
	for e, tv := range info.Types {
		note(e.Pos(), tv.Type)
	}
	for id, obj := range info.Defs {
		if obj != nil {
			note(id.Pos(), obj.Type())
		}
	}
	slices.Sort(at)
	return slices.Compact(at)
}

// names reports whether typ is handle or is built from it. A named type
// other than handle is not opened: its own fields belong to its package, so
// a holder of *triage.Commands holds no store.
func names(typ, handle types.Type, seen map[types.Type]bool) bool {
	if seen[typ] {
		return false
	}
	if seen == nil {
		seen = map[types.Type]bool{}
	}
	seen[typ] = true
	switch tt := typ.(type) {
	case *types.Alias:
		return names(types.Unalias(tt), handle, seen)
	case *types.Named:
		if types.Identical(tt.Origin(), handle) {
			return true
		}
		for arg := range tt.TypeArgs().Types() {
			if names(arg, handle, seen) {
				return true
			}
		}
	case *types.Pointer:
		return names(tt.Elem(), handle, seen)
	case *types.Slice:
		return names(tt.Elem(), handle, seen)
	case *types.Array:
		return names(tt.Elem(), handle, seen)
	case *types.Chan:
		return names(tt.Elem(), handle, seen)
	case *types.Map:
		return names(tt.Key(), handle, seen) || names(tt.Elem(), handle, seen)
	case *types.Tuple:
		for v := range tt.Variables() {
			if names(v.Type(), handle, seen) {
				return true
			}
		}
	case *types.Signature:
		return names(tt.Params(), handle, seen) || names(tt.Results(), handle, seen)
	case *types.Struct:
		for f := range tt.Fields() {
			if names(f.Type(), handle, seen) {
				return true
			}
		}
	case *types.Interface:
		for m := range tt.ExplicitMethods() {
			if names(m.Type(), handle, seen) {
				return true
			}
		}
	}
	return false
}
