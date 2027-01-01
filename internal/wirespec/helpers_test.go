package wirespec_test

import (
	"context"
	"os"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

var product = sync.OnceValues(func() (*httpwire.Table, error) {
	dir, err := os.MkdirTemp("", "wirespec-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	return wirespec.Product(context.Background(), dir)
})

// derived is the product table as the server binds it: Derive's copy, each
// row's union filled.
func derived(t *testing.T) *httpwire.Table {
	t.Helper()
	d, err := product()
	if err != nil {
		t.Fatalf("the product table is refused:\n%v", err)
	}
	return d
}

// own are the rows the app itself declares.
func own(t *testing.T) []httpwire.Endpoint {
	t.Helper()
	return slices.DeleteFunc(slices.Clone(derived(t).Endpoints), func(ep httpwire.Endpoint) bool { return ep.Adapter != "" })
}

// row is the product row named name.
func row(t *testing.T, name string) httpwire.Endpoint {
	t.Helper()
	eps := derived(t).Endpoints
	i := slices.IndexFunc(eps, func(ep httpwire.Endpoint) bool { return ep.Name == name })
	if i < 0 {
		t.Fatalf("%s is not declared", name)
	}
	return eps[i]
}

// className is who a row admits and the right it asks for, in the key table's
// words.
func className(a httpwire.Access) (who, right string) {
	right = a.Scope
	if right == "" {
		right = "-"
	}
	key := slices.Contains(a.Schemes, "api_key")
	for _, s := range a.Schemes {
		key = key || s != "session" && s != ""
	}
	switch {
	case a.Class == httpwire.Public:
		return "public", right
	case slices.Equal(a.Schemes, accesswire.SetupAccess().Schemes):
		return "setup", right
	case key && !a.PersonOnly:
		who = "both"
	default:
		who = "person"
	}
	if a.RecentAuth != 0 {
		who += "+fresh"
	}
	return who, right
}

// wireRoots is every type the app's own rows name: each row's params, query,
// request and response, each event's data, the unions and each code's detail.
func wireRoots(t *testing.T) []reflect.Type {
	t.Helper()
	var roots []reflect.Type
	for _, u := range wirespec.Unions() {
		roots = append(roots, u.Type)
	}
	d := derived(t)
	for _, ep := range own(t) {
		roots = append(roots, ep.Params, ep.Query, ep.Request, ep.Response)
		for _, e := range ep.Events {
			roots = append(roots, e.Data)
		}
		for _, code := range ep.Errors {
			if typ, ok := d.Catalog.Detail(code); ok {
				roots = append(roots, typ)
			}
		}
	}
	return slices.DeleteFunc(roots, func(typ reflect.Type) bool { return typ == nil })
}
