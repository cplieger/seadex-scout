package arrwalk

import (
	"reflect"
	"strings"
	"testing"
)

// TestRedactedTakesEveryArrText: Redacted puts every string field of an
// ArrFailure through redact but the classifier's own names, so a string
// field added later counts as the arr's text until it is named here.
func TestRedactedTakesEveryArrText(t *testing.T) {
	const quoted = "arr-text-sentinel"
	own := map[string]bool{"Code": true, "Reason": true, "Cause": true, "Sentence": true}
	var f ArrFailure
	for _, field := range reflect.ValueOf(&f).Elem().Fields() {
		if field.Kind() == reflect.String {
			field.SetString(quoted)
		}
	}
	g := f.Redacted(func(s string) string { return strings.ReplaceAll(s, quoted, "redacted") })
	for sf, field := range reflect.ValueOf(g).Fields() {
		if field.Kind() != reflect.String {
			continue
		}
		want := "redacted"
		if own[sf.Name] {
			want = quoted
		}
		if field.String() != want {
			t.Errorf("Redacted's %s = %q, want %q", sf.Name, field.String(), want)
		}
	}
	if f.Detail != quoted {
		t.Error("Redacted changed the failure it was called on")
	}
}
