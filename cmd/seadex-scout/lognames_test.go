package main

import (
	"path/filepath"
	"testing"

	"github.com/cplieger/go/core/slogx/lognames"
)

// TestLogNames: whoever writes a rule over the log goes by docs/monitoring.md.
func TestLogNames(t *testing.T) {
	lognames.Check(t, repoRoot, filepath.Join(repoRoot, "docs", "monitoring.md"))
}
