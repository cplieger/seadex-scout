package settings

import (
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/logattr"
)

// stringFields lists the path and field of every string-holding leaf field
// of t the saved line renders: struct fields are walked, any other field
// that can hold text is a leaf.
func stringFields(prefix string, t reflect.Type) map[string]reflect.StructField {
	out := map[string]reflect.StructField{}
	for f := range t.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		path := prefix + name
		switch {
		case f.Type.Kind() == reflect.Struct:
			maps.Copy(out, stringFields(path+".", f.Type))
		case holdsString(f.Type):
			out[path] = f
		}
	}
	return out
}

// TestFieldKinds is the registry's guard: every string-holding field of every part declares how the saved line renders it,
// a URL kind only on a string, and every field a secret is sent to is a
// URL of its own part.
func TestFieldKinds(t *testing.T) {
	t.Run("every string-holding field declares text or url", func(t *testing.T) {
		for i, name := range Parts() {
			for path, f := range stringFields("", partTypes[i]) {
				switch kind := f.Tag.Get("settings"); {
				case kind == kindText:
				case kind == kindURL && f.Type.Kind() == reflect.String:
				default:
					t.Errorf("%s.%s declares kind %q, want text, or url on a string", name, path, kind)
				}
			}
		}
	})

	t.Run("every secret destination is a url field of the secret's part", func(t *testing.T) {
		for _, s := range secretFields {
			fields := stringFields("", partTypes[partIndex(s.part)])
			for _, target := range s.targets {
				if f, ok := fields[target]; !ok || f.Tag.Get("settings") != kindURL {
					t.Errorf("%s sends to %s.%s, which is no url field", s.name, s.part, target)
				}
			}
		}
	})

	t.Run("a string-holding field with no kind is not shown", func(t *testing.T) {
		type undeclared struct {
			Address string   `json:"address"`
			Names   []string `json:"names"`
		}
		v := reflect.ValueOf(undeclared{Address: "http://h.example/0123456789abcdef", Names: []string{"x"}})
		for i := range v.NumField() {
			f := v.Type().Field(i)
			if got := lineValue(&f, v.Field(i), func(string) bool { return false }); got != logattr.NotShown {
				t.Errorf("lineValue(%s) = %v, want %q", f.Name, got, logattr.NotShown)
			}
		}
	})
}

// TestSavedLineRendersEveryFieldByItsKind sets every string-holding field
// of every part to text holding a path token, and reads the line: a URL
// field shows its origin alone, a text field its text, and no other
// rendering carries the token.
func TestSavedLineRendersEveryFieldByItsKind(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	const raw = "http://h.example:8989/" + token + "?q=" + token
	for i, name := range Parts() {
		t.Run(string(name), func(t *testing.T) {
			prev, next := reflect.New(partTypes[i]).Elem(), reflect.New(partTypes[i]).Elem()
			fields := stringFields("", partTypes[i])
			for path := range fields {
				setText(fieldAt(next, path), raw)
			}
			var out []any
			diffFields(&out, "", prev, next, func(string) bool { return false })
			got := map[string]string{}
			for _, a := range out {
				attr := a.(slog.Attr)
				got[attr.Key] = attr.Value.String()
			}
			for path, f := range fields {
				v, ok := got[path]
				switch {
				case !ok:
					t.Errorf("%s: no attribute on the line", path)
				case f.Tag.Get("settings") == kindURL && v != "http://h.example:8989":
					t.Errorf("%s = %q, want the origin alone", path, v)
				case f.Tag.Get("settings") == kindText && !strings.Contains(v, token):
					t.Errorf("%s = %q, want its text", path, v)
				}
			}
		})
	}
}

// fieldAt is the field of v at the JSON path.
func fieldAt(v reflect.Value, path string) reflect.Value {
	for name := range strings.SplitSeq(path, ".") {
		i := slices.IndexFunc(slices.Collect(v.Type().Fields()), func(f reflect.StructField) bool {
			n, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			return n == name
		})
		v = v.Field(i)
	}
	return v
}

// setText puts s into v: a string, a list of one string or of one struct
// whose string fields hold it, or a map holding it as key and value.
func setText(v reflect.Value, s string) {
	switch v.Kind() {
	case reflect.String:
		v.SetString(s)
	case reflect.Slice:
		e := reflect.New(v.Type().Elem()).Elem()
		setText(e, s)
		v.Set(reflect.Append(reflect.MakeSlice(v.Type(), 0, 1), e))
	case reflect.Map:
		k, e := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		setText(k, s)
		setText(e, s)
		m := reflect.MakeMap(v.Type())
		m.SetMapIndex(k, e)
		v.Set(m)
	case reflect.Struct:
		for i := range v.NumField() {
			if holdsString(v.Type().Field(i).Type) {
				setText(v.Field(i), s)
			}
		}
	default:
	}
}
