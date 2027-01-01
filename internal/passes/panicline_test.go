package passes_test

import (
	"context"
	"log/slog"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/cplieger/seadex-scout/internal/passes"
)

// TestPassPanicLineHoldsTypeAndFrames: a panicking pass writes one "pass
// panicked" line at ERROR with its kind, the panic's type and a stack whose
// frames name base-name files (slogx.PanicAttrs owns the frame format), and
// never the panic's value, which can hold an operand the code was handed.
func TestPassPanicLineHoldsTypeAndFrames(t *testing.T) {
	const value = "boom-7f3a-not-for-logs"
	synctest.Test(t, func(t *testing.T) {
		rec := quickRun(func(context.Context, passes.Request) passes.Outcome { panic(value) })(t)
		var lines []slog.Record
		for _, r := range rec.Records() {
			if r.Message == "scan.pass.panicked" {
				lines = append(lines, r)
			}
		}
		if len(lines) != 1 {
			t.Fatalf("%d pass panicked lines, want 1", len(lines))
		}
		r := lines[0]
		if r.Level != slog.LevelError {
			t.Errorf("level = %v, want ERROR", r.Level)
		}
		attrs := map[string]string{}
		r.Attrs(func(a slog.Attr) bool {
			attrs[a.Key] = a.Value.String()
			return true
		})
		for key, val := range attrs {
			if strings.Contains(val, value) {
				t.Errorf("%s holds the panic value: %q", key, val)
			}
		}
		if got := attrs["kind"]; got != string(passes.KindQuick) {
			t.Errorf("kind = %q, want %q", got, passes.KindQuick)
		}
		if got := attrs["panic_type"]; got != "string" {
			t.Errorf("panic_type = %q, want string", got)
		}
		stack := attrs["stack"]
		if stack == "" {
			t.Fatalf("no stack in %v", attrs)
		}
		if dir := dirFrame.FindString(stack); dir != "" {
			t.Errorf("a stack frame names a directory: %q", dir)
		}
	})
}

// dirFrame finds a stack location, "file:line" after a space or a tab,
// whose file names a directory, whatever follows it.
var dirFrame = regexp.MustCompile(`[ \t]\S*[/\\]\S*:\d+`)
