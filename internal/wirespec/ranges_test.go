package wirespec_test

import (
	"cmp"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/go/core/jsonx"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// wideField is one int64 or uint64 field of a wire struct: its owner's Go
// name, its JSON name and its integer type, under any pointer or slice.
type wideField struct {
	owner, name string
	typ         reflect.Type
}

func (f wideField) String() string { return f.owner + "." + f.name + " " + f.typ.String() }

// wideFields walks every wire type the product table reaches, listing each 64-bit integer field. A promoted field
// counts for the type that embeds it, as encoding/json flattens it.
func wideFields(t *testing.T) []wideField {
	t.Helper()
	var out []wideField
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type)
	walk = func(typ reflect.Type) {
		typ = elem(typ)
		if typ.Kind() != reflect.Struct || seen[typ] {
			return
		}
		seen[typ] = true
		for _, f := range reflect.VisibleFields(typ) {
			tag := f.Tag.Get("json")
			if !f.IsExported() || tag == "-" || f.Anonymous && tag == "" {
				continue
			}
			name, _, _ := strings.Cut(tag, ",")
			// httpwire bounds the fields it declares, a page's offset and
			// total; TestDocumentBoundsEveryWide64BitField reads their bound.
			if ft := elem(f.Type); (ft.Kind() == reflect.Int64 || ft.Kind() == reflect.Uint64) && declaredIn(typ, &f) == wirePkg {
				out = append(out, wideField{owner: typ.Name(), name: cmp.Or(name, f.Name), typ: ft})
			}
			walk(f.Type)
		}
	}
	for _, typ := range wireRoots(t) {
		walk(typ)
	}
	if len(seen) == 0 {
		t.Fatal("the walk reached no wire type")
	}
	return out
}

var wirePkg = reflect.TypeFor[wire.Activity]().PkgPath()

// declaredIn is the package of the struct that declares f, a promoted
// field's included.
func declaredIn(typ reflect.Type, f *reflect.StructField) string {
	for _, i := range f.Index[:len(f.Index)-1] {
		typ = elem(typ.Field(i).Type)
	}
	return typ.PkgPath()
}

func elem(typ reflect.Type) reflect.Type {
	for {
		switch typ.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
			typ = typ.Elem()
		default:
			return typ
		}
	}
}

type ranged interface{ Range() (lo, hi int64) }

// TestEveryWide64BitFieldIsBounded holds every int64 and uint64 wire field to
// a Range inside the integers a JavaScript number holds exactly, which the
// generator writes as the schema's bounds and the decoders check.
func TestEveryWide64BitFieldIsBounded(t *testing.T) {
	var unbounded []string
	for _, f := range wideFields(t) {
		r, ok := reflect.TypeAssert[ranged](reflect.Zero(f.typ))
		if !ok {
			unbounded = append(unbounded, f.String())
			continue
		}
		if lo, hi := r.Range(); lo < -jsonx.MaxSafeInteger || hi > jsonx.MaxSafeInteger {
			t.Errorf("%s: Range %d to %d passes 2^53-1", f, lo, hi)
		}
	}
	slices.Sort(unbounded)
	unbounded = slices.Compact(unbounded)
	if len(unbounded) > 0 {
		t.Errorf("%d 64-bit wire fields have no Range:\n%s", len(unbounded), strings.Join(unbounded, "\n"))
	}
}

// TestDocumentBoundsEveryWide64BitField reads the committed OpenAPI document:
// each 64-bit field's schema, in its owner's schema or each of a union's
// variants, states a maximum no client number rounds.
func TestDocumentBoundsEveryWide64BitField(t *testing.T) {
	var doc struct {
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
		Paths map[string]map[string]struct {
			Parameters []struct {
				Name   string          `json:"name"`
				Schema json.RawMessage `json:"schema"`
			} `json:"parameters"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(wirespec.ProductDocument(), &doc); err != nil {
		t.Fatal(err)
	}
	type bound struct {
		Minimum *int64          `json:"minimum"`
		Maximum *int64          `json:"maximum"`
		Items   json.RawMessage `json:"items"`
		Values  json.RawMessage `json:"additionalProperties"`
	}
	type object struct {
		Properties map[string]bound `json:"properties"`
	}
	// A path or query struct has no schema of its own: its fields are the
	// operations' parameters, each by its JSON name.
	params := map[string][]json.RawMessage{}
	for path, ops := range doc.Paths {
		if strings.HasPrefix(path, wirespec.Prefix+"/auth/") {
			continue // access bounds its own
		}
		for _, op := range ops {
			for _, p := range op.Parameters {
				params[p.Name] = append(params[p.Name], p.Schema)
			}
		}
	}
	var missing []string
	for _, f := range wideFields(t) {
		found := false
		if _, ok := doc.Components.Schemas[f.owner]; !ok {
			for _, raw := range params[f.name] {
				found = true
				var p bound
				if err := json.Unmarshal(raw, &p); err != nil {
					t.Fatalf("parameter %s: %v", f.name, err)
				}
				if p.Maximum == nil || *p.Maximum > jsonx.MaxSafeInteger {
					missing = append(missing, "parameter "+f.name)
				}
			}
		}
		for name, raw := range doc.Components.Schemas {
			if name != f.owner && !strings.HasPrefix(name, f.owner+".") {
				continue
			}
			var o object
			if err := json.Unmarshal(raw, &o); err != nil {
				t.Fatalf("schema %s: %v", name, err)
			}
			p, ok := o.Properties[f.name]
			if !ok {
				continue
			}
			found = true
			for len(p.Items) > 0 || len(p.Values) > 0 {
				items := p.Items
				if len(items) == 0 {
					items = p.Values
				}
				p = bound{}
				if err := json.Unmarshal(items, &p); err != nil {
					t.Fatalf("schema %s.%s items: %v", name, f.name, err)
				}
			}
			switch {
			case p.Maximum == nil || p.Minimum == nil:
				missing = append(missing, name+"."+f.name)
			case *p.Maximum > jsonx.MaxSafeInteger || *p.Minimum < -jsonx.MaxSafeInteger:
				t.Errorf("%s.%s: %d to %d passes 2^53-1", name, f.name, *p.Minimum, *p.Maximum)
			}
		}
		if !found {
			t.Errorf("the document has no property %s", f)
		}
	}
	slices.Sort(missing)
	missing = slices.Compact(missing)
	if len(missing) > 0 {
		t.Errorf("%d 64-bit properties have no minimum and maximum (go generate ./internal/wirespec regenerates the document):\n%s",
			len(missing), strings.Join(missing, "\n"))
	}
}
