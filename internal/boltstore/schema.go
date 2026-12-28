package boltstore

import (
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/cplieger/bolttable"
)

// schemaName enters every namespace digest.
const schemaName = "seadex-scout"

// Schema is the file's tables, built by each slice's Declare before Open.
type Schema struct {
	meta   metaTables
	bt     *bolttable.Schema
	ns     map[string]*bolttable.Namespace
	class  map[string]NamespaceClass
	names  map[byte]string
	types  []reflect.Type
	care   []retention
	sealed bool
}

// NewSchema returns a schema holding the meta namespace.
func NewSchema() (*Schema, error) {
	s := &Schema{
		bt:    bolttable.NewSchema(schemaName),
		ns:    map[string]*bolttable.Namespace{},
		class: map[string]NamespaceClass{},
		names: map[byte]string{},
	}
	meta, err := defineMeta(s)
	if err != nil {
		return nil, err
	}
	s.meta = meta
	return s, nil
}

var errSealed = errors.New("store: schema already opened")

// Define declares the table t names, valued by Canon[V] at version.
func Define[K, V any, P Canonical[V]](s *Schema, t TableSpec, k bolttable.KeyCodec[K], version uint32) (*bolttable.Table[K, V], error) {
	if s.sealed {
		return nil, errSealed
	}
	ns, err := s.namespace(t.Namespace)
	if err != nil {
		return nil, err
	}
	tbl, err := bolttable.Define(ns, t.Prefix, t.Name, k, Canon[V, P](version), bolttable.TableOptions{Silent: t.Silent})
	if err != nil {
		return nil, err
	}
	s.names[t.Prefix] = t.Namespace.Name + "." + t.Name
	s.types = append(s.types, reflect.TypeFor[V]())
	return tbl, nil
}

func (s *Schema) namespace(spec NamespaceSpec) (*bolttable.Namespace, error) {
	if spec.Class != Derived && spec.Class != Durable {
		return nil, fmt.Errorf("store: namespace %q has no class", spec.Name)
	}
	if ns, ok := s.ns[spec.Name]; ok {
		if s.class[spec.Name] != spec.Class {
			return nil, fmt.Errorf("store: namespace %q declared with two classes", spec.Name)
		}
		return ns, nil
	}
	ns, err := s.bt.Namespace(spec.Name)
	if err != nil {
		return nil, err
	}
	s.ns[spec.Name] = ns
	s.class[spec.Name] = spec.Class
	return ns, nil
}

// isTable reports whether qname, "namespace.table", is a declared table.
func (s *Schema) isTable(qname string) bool {
	for _, n := range s.names {
		if n == qname {
			return true
		}
	}
	return false
}

// ValueTypes returns the row type of every declared table.
func (s *Schema) ValueTypes() []reflect.Type { return slices.Clone(s.types) }

// Declared returns every declared namespace.
func (s *Schema) Declared() []NamespaceSpec {
	out := make([]NamespaceSpec, 0, len(s.ns))
	for name, c := range s.class {
		out = append(out, NamespaceSpec{Name: name, Class: c})
	}
	slices.SortFunc(out, func(a, b NamespaceSpec) int {
		switch {
		case a.Name < b.Name:
			return -1
		case a.Name > b.Name:
			return 1
		}
		return 0
	})
	return out
}

// derivedOrRetired is Open's Reset.Allow: a stored namespace may be reset
// only when it is derived or retired, never a durable one and never the
// library's own bucket, whose loss would drop the change log.
func (s *Schema) derivedOrRetired(name string) bool {
	if name == "bolttable" {
		return false
	}
	if c, ok := s.class[name]; ok {
		return c == Derived
	}
	return slices.Contains(retiredNamespaces, name)
}
