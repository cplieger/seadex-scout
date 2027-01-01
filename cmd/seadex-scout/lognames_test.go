package main

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/lognames"
)

// TestLogNames: whoever writes a rule over the log goes by docs/monitoring.md.
func TestLogNames(t *testing.T) {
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
