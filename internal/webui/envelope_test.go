package webui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// envelopeWriters are httpserver's calls that write an error body, which
// only the responder build.go passes may do for the UI.
var envelopeWriters = []string{"WriteError", "WriteErrorBody", "NewErrorResponse", "WriteJSON", "WriteJSONStatus"}

// envelopeCode lists what in src writes an error envelope or wraps the
// responder: an encoding/json import, a call of envelopeWriters, or a
// function taking an errcode.Code.
func envelopeCode(t *testing.T, name, src string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, spec := range f.Imports {
		if p, _ := strconv.Unquote(spec.Path.Value); p == "encoding/json" {
			out = append(out, name+" imports encoding/json")
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if x, ok := n.X.(*ast.Ident); ok && x.Name == "httpserver" && slices.Contains(envelopeWriters, n.Sel.Name) {
				out = append(out, name+" calls httpserver."+n.Sel.Name)
			}
		case *ast.FuncType:
			for _, p := range n.Params.List {
				if s, ok := p.Type.(*ast.SelectorExpr); ok && s.Sel.Name == "Code" {
					if x, ok := s.X.(*ast.Ident); ok && x.Name == "errcode" {
						out = append(out, name+" declares a function taking an errcode.Code")
					}
				}
			}
		}
		return true
	})
	return out
}

func TestHoldsNoEnvelopeWriter(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range envelopeCode(t, name, string(src)) {
			t.Error(v)
		}
	}
}

func TestEnvelopeScanFindsAWrapper(t *testing.T) {
	const wrapper = `package webui

import (
	"encoding/json"
	"net/http"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpserver/v3"
)

func wrap(errs httpserver.ErrorResponder) httpserver.ErrorResponder {
	return func(w http.ResponseWriter, r *http.Request, status int, code errcode.Code, msg string) {
		_ = json.NewEncoder(w).Encode(code)
		httpserver.WriteError(w, r, status, code, msg)
	}
}
`
	got := envelopeCode(t, "wrap.go", wrapper)
	want := []string{"wrap.go imports encoding/json", "wrap.go declares a function taking an errcode.Code", "wrap.go calls httpserver.WriteError"}
	if !slices.Equal(got, want) {
		t.Errorf("findings = %q, want %q", got, want)
	}
}
