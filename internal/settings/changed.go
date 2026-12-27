package settings

import (
	"reflect"
	"slices"
	"strings"
)

// Changed returns the part-relative JSON path ("oidc.issuer") of every field
// whose value differs between stored and next, sorted. A struct field is
// compared field by field, any other field (a list, a map) as one value. It
// returns nil when the two are not the same part.
func Changed(stored, next Part) []string {
	if stored == nil || next == nil || stored.PartName() != next.PartName() {
		return nil
	}
	var out []string
	var walk func(prefix string, a, b reflect.Value)
	walk = func(prefix string, a, b reflect.Value) {
		t := a.Type()
		for i := range t.NumField() {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			path := name
			if prefix != "" {
				path = prefix + "." + name
			}
			fa, fb := a.Field(i), b.Field(i)
			if f.Type.Kind() == reflect.Struct {
				walk(path, fa, fb)
				continue
			}
			if !reflect.DeepEqual(fa.Interface(), fb.Interface()) {
				out = append(out, path)
			}
		}
	}
	walk("", reflect.ValueOf(stored).Elem(), reflect.ValueOf(next).Elem())
	slices.Sort(out)
	return out
}

// Retargeted returns the part-relative path of every field next changes over
// stored that holds a URL a stored secret is sent to, sorted.
func Retargeted(stored, next Part) []string {
	if next == nil {
		return nil
	}
	targets := secretTargetPaths()
	prefix := string(next.PartName()) + "."
	var out []string
	for _, path := range Changed(stored, next) {
		if slices.Contains(targets, prefix+path) {
			out = append(out, path)
		}
	}
	return out
}

// valueAt is the text of the string field at the part-relative JSON path
// ("oidc.issuer") of p, "" for a path naming no string field.
func valueAt(p Part, path string) string {
	v := reflect.ValueOf(p).Elem()
	for name := range strings.SplitSeq(path, ".") {
		if v.Kind() != reflect.Struct {
			return ""
		}
		i := slices.IndexFunc(slices.Collect(v.Type().Fields()), func(f reflect.StructField) bool {
			n, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			return n == name
		})
		if i < 0 {
			return ""
		}
		v = v.Field(i)
	}
	if v.Kind() != reflect.String {
		return ""
	}
	return v.String()
}
