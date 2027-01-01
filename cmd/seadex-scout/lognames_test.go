package main

import (
	"io/fs"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/lognames"
)

// TestLogNames: whoever writes a rule over the log goes by docs/monitoring.md.
func TestLogNames(t *testing.T) {
	t.Parallel()
	lognames.Check(t, repoRoot, filepath.Join(repoRoot, "docs", "monitoring.md"))
}

// TestTheImageTestReadsLinesThatAreWritten: the image's test asks the log for lines by their
// name, or for what a port serves. A text that nothing writes any more makes the job wait for
// it in vain, or lets a check for its absence pass for nothing.
func TestTheImageTestReadsLinesThatAreWritten(t *testing.T) {
	t.Parallel()
	got := readFiles(t, filepath.Join(repoRoot, "tests", "image-smoke.conf"), filepath.Join(repoRoot, "docs", "monitoring.md"), filepath.Join(repoRoot, "internal", "server", "listen.go"))
	conf, page, source := string(got[0]), string(got[1]), string(got[2])
	wanted := regexp.MustCompile(`(?:\*|SMOKE_LOG_PATTERN=)(?:"([^"]+)"|'"serves":"([^"]+)"')`).FindAllStringSubmatch(conf, -1)
	if len(wanted) < 6 {
		t.Errorf("the image's test reads %d texts of the log, want all 6 of them found", len(wanted))
	}
	for _, w := range wanted {
		if name, serves := w[1], w[2]; name != "" && !strings.Contains(page, "| `"+name+"` |") {
			t.Errorf("the image's test reads %q, which is the name of no line", name)
		} else if serves != "" && !strings.Contains(source, strconv.Quote(serves)) {
			t.Errorf("the image's test waits for a port that serves %q, which none does", serves)
		}
	}
}

// TestThePageHasTheLevelOfEachLine: whoever sets the level of the log reads on the page which
// lines are left. A line whose level is worked out while the program runs has all of them there.
func TestThePageHasTheLevelOfEachLine(t *testing.T) {
	t.Parallel()
	constant := regexp.MustCompile(`\.(Debug|Info|Warn|Error)(?:Context)?\((?:ctx, |context\.Background\(\), )?"([a-z0-9_]+(?:\.[a-z0-9_]+)+)"`)
	workedOut := regexp.MustCompile(`\.Log(?:Attrs)?\([^"\n]*[lL]evel[^"\n]*"([a-z0-9_]+(?:\.[a-z0-9_]+)+)"`)
	levels, varies := map[string]map[string]bool{}, map[string]bool{}
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(repoRoot, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src := string(readFiles(t, path)[0])
			for _, m := range constant.FindAllStringSubmatch(src, -1) {
				if levels[m[2]] == nil {
					levels[m[2]] = map[string]bool{}
				}
				levels[m[2]][strings.ToLower(m[1])] = true
			}
			for _, m := range workedOut.FindAllStringSubmatch(src, -1) {
				varies[m[1]] = true
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	page := string(readFiles(t, filepath.Join(repoRoot, "docs", "monitoring.md"))[0])
	rows := regexp.MustCompile("(?m)^\\| `([a-z0-9_]+(?:\\.[a-z0-9_]+)+)` \\| ([a-z, ]+) \\|").FindAllStringSubmatch(page, -1)
	if len(rows) < 200 {
		t.Errorf("%d lines found on the page, want all of them", len(rows))
	}
	for _, row := range rows {
		said := strings.Split(row[2], ", ")
		want := slices.Sorted(maps.Keys(levels[row[1]]))
		switch other := slices.ContainsFunc(said, func(l string) bool { return !slices.Contains([]string{"debug", "info", "warn", "error"}, l) }); {
		case other:
			t.Errorf("the page says %q for %s, want its levels", row[2], row[1])
		case !varies[row[1]] && len(want) > 0 && !slices.Equal(slices.Sorted(slices.Values(said)), want):
			t.Errorf("the page says %q for %s, and the code writes it at %v", row[2], row[1], want)
		}
	}
}
