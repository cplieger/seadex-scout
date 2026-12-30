package settings

import (
	"reflect"
	"slices"
	"strings"
)

// valueAt is the text of the string field at the part-relative JSON path
// ("sonarr.url") of p, "" for a path naming no string field.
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
