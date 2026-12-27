package wirespec_test

import (
	"slices"
	"testing"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// TestPrincipalShapes pins the lattice exactly: a key of no scope, then a
// key at each rank, then a session holding every scope.
func TestPrincipalShapes(t *testing.T) {
	all := []string{wirespec.ScopeAdmin, wirespec.ScopeOperate, wirespec.ScopeRead}
	want := []httpwire.Shape{
		{Principal: httpwire.ShapeKey},
		{Principal: httpwire.ShapeKey, Scopes: []string{wirespec.ScopeRead}},
		{Principal: httpwire.ShapeKey, Scopes: []string{wirespec.ScopeOperate, wirespec.ScopeRead}},
		{Principal: httpwire.ShapeKey, Scopes: all},
		{Principal: httpwire.ShapeSession, Scopes: all},
	}
	got := wirespec.PrincipalShapes()
	if !slices.EqualFunc(got, want, func(a, b httpwire.Shape) bool { return a.Principal == b.Principal && slices.Equal(a.Scopes, b.Scopes) }) {
		t.Errorf("PrincipalShapes = %+v, want %+v", got, want)
	}
}
