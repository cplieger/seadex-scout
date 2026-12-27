package wirespec_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// derived is the product table as the server binds it: Derive's copy, each
// row's union filled.
func derived(t *testing.T) *httpwire.Table {
	t.Helper()
	d, err := httpwire.Derive(wirespec.Product(), wirespec.GuardCodes)
	if err != nil {
		t.Fatalf("Derive refuses the product table:\n%v", err)
	}
	return d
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

// className is a row's class in the key table's words.
func className(a httpwire.Access) string {
	switch {
	case a.Class == httpwire.Public:
		return "public"
	case a.Class == httpwire.Scoped:
		return a.Scope
	case a.Class == httpwire.Session && a.PersonOnly && a.RecentAuth:
		return "person"
	}
	return "unclassed"
}

// wireRoots is every type the product table names: each row's params,
// query, request and response, each event's data, the unions and each code's
// detail.
func wireRoots(t *testing.T) []reflect.Type {
	t.Helper()
	var roots []reflect.Type
	for _, u := range wirespec.Unions() {
		roots = append(roots, u.Type)
	}
	d := derived(t)
	for _, ep := range d.Endpoints {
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
