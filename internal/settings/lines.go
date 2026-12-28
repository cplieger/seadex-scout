package settings

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strings"

	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/store"
)

// savedLine queues the settings saved line of a write of part name at
// version: each leaf field next changes from prev, by its JSON path, with its
// new value, then each secret the write replaced or cleared, by its path,
// with that change alone. A rendering that carries a held secret, as holds
// reports, or a value the write sets is left out.
func savedLine(tx *store.Tx, name PartName, version uint64, prev, next Part, secrets []SecretOutcome, holds func(string) bool) {
	hidden := func(s string) bool {
		for _, o := range secrets {
			if o.Change == SecretReplaced && strings.Contains(s, o.Secret.Value.Reveal()) {
				return true
			}
		}
		return holds != nil && holds(s)
	}
	var changed []any
	diffFields(&changed, "", reflect.ValueOf(prev).Elem(), reflect.ValueOf(next).Elem(), hidden)
	for _, s := range secrets {
		if s.Change != SecretKept {
			changed = append(changed, slog.String(s.Path, string(s.Change)))
		}
	}
	tx.Line(slog.LevelInfo, "settings saved", "part", string(name), "version", version, slog.Group("changed", changed...))
}

func diffFields(out *[]any, prefix string, prev, next reflect.Value, holds func(string) bool) {
	for f := range next.Type().Fields() {
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		path := prefix + name
		p, n := prev.FieldByIndex(f.Index), next.FieldByIndex(f.Index)
		if n.Kind() == reflect.Struct {
			diffFields(out, path+".", p, n, holds)
			continue
		}
		if !reflect.DeepEqual(p.Interface(), n.Interface()) {
			*out = append(*out, slog.Any(path, lineValue(&f, n, holds)))
		}
	}
}

// lineValue renders a changed field's new value by its declared kind: a URL
// by its origin (logattr.URL), text as text, numbers and switches as they
// are, and lists and maps as their JSON under every line's bound. A rendering
// that holds a held secret, and a string-holding field that declares no kind,
// are not shown.
func lineValue(f *reflect.StructField, v reflect.Value, holds func(string) bool) any {
	var text string
	switch v.Kind() {
	case reflect.Bool, reflect.Int, reflect.Int64, reflect.Uint64:
		return v.Interface()
	case reflect.String:
		text = v.String()
	default:
		b, _ := json.Marshal(v.Interface()) // a part's lists and maps always marshal
		text = string(b)
	}
	kind := f.Tag.Get("settings")
	switch {
	case kind == kindURL && v.Kind() == reflect.String:
		text = logattr.URL(text)
	case kind != kindText && holdsString(f.Type):
		return logattr.NotShown
	}
	// Asked before Text cuts it, which could leave a part of a secret, and of the
	// plain value too, since JSON escapes some characters.
	if holds(text) || kind != kindURL && holds(fmt.Sprint(v.Interface())) {
		return logattr.NotShown
	}
	return logattr.Text(text)
}

// holdsString reports whether a value of t can hold text: a string, or a
// list, map, pointer or struct holding one.
func holdsString(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.String:
		return true
	case reflect.Pointer, reflect.Slice, reflect.Array:
		return holdsString(t.Elem())
	case reflect.Map:
		return holdsString(t.Key()) || holdsString(t.Elem())
	case reflect.Struct:
		for f := range t.Fields() {
			if holdsString(f.Type) {
				return true
			}
		}
	default:
	}
	return false
}
