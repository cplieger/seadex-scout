package animapreport

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"testing"
)

// wireConstants reads every constant of type name declared in the wire
// package's enums file, so the lists the links admit cannot fall behind it.
func wireConstants(t *testing.T, name string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "../wire/enums.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, s := range g.Specs {
			v := s.(*ast.ValueSpec)
			if id, ok := v.Type.(*ast.Ident); ok && id.Name == name {
				for _, lit := range v.Values {
					out = append(out, lit.(*ast.BasicLit).Value[1:len(lit.(*ast.BasicLit).Value)-1])
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

func sortedCodes[T ~string](codes []T) []string {
	out := make([]string, len(codes))
	for i, c := range codes {
		out[i] = string(c)
	}
	slices.Sort(out)
	return out
}

func TestCodesMatchTheWire(t *testing.T) {
	cases := []struct {
		name string
		got  []string
	}{
		{"Arr", sortedCodes(arrs)},
		{"Verdict", sortedCodes(verdicts)},
		{"FeedWithheld", sortedCodes(withheld)},
		{"ReportKind", sortedCodes(kinds)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := wireConstants(t, tc.name)
			if len(want) == 0 {
				t.Fatalf("found no %s constants in the wire", tc.name)
			}
			if !slices.Equal(tc.got, want) {
				t.Errorf("admitted %s codes = %v, the wire declares %v", tc.name, tc.got, want)
			}
		})
	}
}
