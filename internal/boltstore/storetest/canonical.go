// Package storetest holds the shared store properties each table's package
// runs over its own row structs. Import it only from _test.go files.
package storetest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/store"
	"pgregory.net/rapid"
)

// CanonicalProperty checks Check over generated rows of V; a nil gen
// generates every exported field with rapid.Make.
func CanonicalProperty[V any, P store.Canonical[V]](t *testing.T, gen *rapid.Generator[V]) {
	t.Helper()
	if gen == nil {
		gen = rapid.Make[V]()
	}
	rapid.Check(t, func(rt *rapid.T) {
		if err := Check[V, P](gen.Draw(rt, "row")); err != nil {
			rt.Fatal(err)
		}
	})
}

type codec[V any] interface {
	Append(dst []byte, v *V) ([]byte, error)
	Decode(b []byte, v *V) error
}

// Check reports how v's store.Canon encoding departs from canonical form:
// decode then encode must give the same bytes; for every slice and map
// field, nil and empty must encode alike, with the field absent, and decode
// as nil; and a reordered slice must encode like the original.
func Check[V any, P store.Canonical[V]](v V) error {
	c := store.Canon[V, P](1)
	b, err := c.Append(nil, &v)
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}
	var back V
	if err := c.Decode(b, &back); err != nil {
		return fmt.Errorf("decode %s: %w", b, err)
	}
	if b2, _ := c.Append(nil, &back); !bytes.Equal(b, b2) {
		return fmt.Errorf("decode then encode changed the bytes:\n%s\n%s", b, b2)
	}
	for _, p := range collections(reflect.ValueOf(v), nil) {
		if err := checkAbsent(c, v, p); err != nil {
			return fmt.Errorf("field %s: %w", p, err)
		}
		if err := checkOrder(c, v, b, p); err != nil {
			return fmt.Errorf("field %s: %w", p, err)
		}
	}
	return nil
}

// checkAbsent checks that nil and empty at p encode alike, as the field
// absent, and that empty decodes as nil.
func checkAbsent[V any](c codec[V], v V, p path) error {
	nilV := variant(v, p, func(f reflect.Value) { f.Set(reflect.Zero(f.Type())) })
	emptyV := variant(v, p, func(f reflect.Value) {
		if f.Kind() == reflect.Map {
			f.Set(reflect.MakeMap(f.Type()))
			return
		}
		f.Set(reflect.MakeSlice(f.Type(), 0, 0))
	})
	bn, err := c.Append(nil, &nilV)
	if err != nil {
		return err
	}
	be, err := c.Append(nil, &emptyV)
	if err != nil {
		return err
	}
	if !bytes.Equal(bn, be) {
		return fmt.Errorf("nil and empty encode differently:\n%s\n%s", bn, be)
	}
	if present(bn, p) {
		return fmt.Errorf("a nil value is not absent: %s", bn)
	}
	var back V
	if err := c.Decode(be, &back); err != nil {
		return err
	}
	if f, ok := p.resolve(reflect.ValueOf(&back).Elem()); ok && !f.IsNil() {
		return errors.New("an empty value decodes as non-nil")
	}
	return nil
}

// checkOrder checks that the slice at p, reversed or rotated, encodes like
// the original b.
func checkOrder[V any](c codec[V], v V, b []byte, p path) error {
	f, _ := p.resolve(reflect.ValueOf(&v).Elem())
	if f.Kind() != reflect.Slice || f.Type().Elem().Kind() == reflect.Uint8 || f.Len() < 2 {
		return nil
	}
	for name, order := range map[string]func(n, i int) int{
		"reversed": func(n, i int) int { return n - 1 - i },
		"rotated":  func(n, i int) int { return (i + 1) % n },
	} {
		perm := variant(v, p, func(f reflect.Value) {
			n := f.Len()
			out := reflect.MakeSlice(f.Type(), n, n)
			for i := range n {
				out.Index(i).Set(f.Index(order(n, i)))
			}
			f.Set(out)
		})
		bp, err := c.Append(nil, &perm)
		if err != nil {
			return err
		}
		if !bytes.Equal(b, bp) {
			return fmt.Errorf("the %s slice encodes unlike the original:\n%s\n%s", name, b, bp)
		}
	}
	return nil
}

// step is a struct field index, or a slice index when field is negative.
type step struct {
	name  string
	field int
	index int
}

type path []step

func (p path) String() string {
	var sb strings.Builder
	for _, s := range p {
		if s.field < 0 {
			fmt.Fprintf(&sb, "[%d]", s.index)
			continue
		}
		sb.WriteString("." + s.name)
	}
	return sb.String()
}

func (p path) resolve(v reflect.Value) (reflect.Value, bool) {
	for _, s := range p {
		if s.field >= 0 {
			v = v.Field(s.field)
			continue
		}
		if s.index >= v.Len() {
			return reflect.Value{}, false
		}
		v = v.Index(s.index)
	}
	return v, true
}

// collections lists the path of every slice and map field under v,
// descending into struct fields and slice elements.
func collections(v reflect.Value, prefix path) []path {
	var out []path
	switch v.Kind() {
	case reflect.Struct:
		for i := range v.NumField() {
			sf := v.Type().Field(i)
			if !sf.IsExported() {
				continue
			}
			p := append(append(path(nil), prefix...), step{name: jsonName(&sf), field: i})
			f := v.Field(i)
			if f.Kind() == reflect.Slice || f.Kind() == reflect.Map {
				out = append(out, p)
			}
			out = append(out, collections(f, p)...)
		}
	case reflect.Slice:
		for i := range v.Len() {
			p := append(append(path(nil), prefix...), step{field: -1, index: i})
			out = append(out, collections(v.Index(i), p)...)
		}
	default:
	}
	return out
}

func jsonName(sf *reflect.StructField) string {
	name, _, _ := strings.Cut(sf.Tag.Get("json"), ",")
	if name == "" {
		return sf.Name
	}
	return name
}

// variant returns a deep copy of v with fn applied to the field at p.
func variant[V any](v V, p path, fn func(reflect.Value)) V {
	c := reflect.New(reflect.TypeFor[V]()).Elem()
	c.Set(deepCopy(reflect.ValueOf(v)))
	if f, ok := p.resolve(c); ok {
		fn(f)
	}
	out, _ := reflect.TypeAssert[V](c)
	return out
}

func deepCopy(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Struct:
		c := reflect.New(v.Type()).Elem()
		c.Set(v)
		for i := range v.NumField() {
			if c.Field(i).CanSet() {
				c.Field(i).Set(deepCopy(v.Field(i)))
			}
		}
		return c
	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		c := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := range v.Len() {
			c.Index(i).Set(deepCopy(v.Index(i)))
		}
		return c
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		c := reflect.MakeMapWithSize(v.Type(), v.Len())
		for it := v.MapRange(); it.Next(); {
			c.SetMapIndex(it.Key(), deepCopy(it.Value()))
		}
		return c
	default:
	}
	return v
}

// present reports whether the JSON in b holds the key p ends in. A parent
// that is itself absent holds nothing.
func present(b []byte, p path) bool {
	var cur any
	if json.Unmarshal(b, &cur) != nil {
		return true
	}
	for i, s := range p {
		if s.field < 0 {
			arr, ok := cur.([]any)
			if !ok || s.index >= len(arr) {
				return false
			}
			cur = arr[s.index]
			continue
		}
		obj, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		next, ok := obj[s.name]
		if !ok {
			return false
		}
		if i == len(p)-1 {
			return true
		}
		cur = next
	}
	return false
}
