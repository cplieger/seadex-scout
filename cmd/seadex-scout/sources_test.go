package main

import (
	"path/filepath"
	"testing"
)

// repoRoot is the repository's top folder, seen from this package.
const repoRoot = "../.."

var clientSrc = filepath.Join(repoRoot, "web")

// TestTheStartLiesUnderCmd: the repository's top folder holds no Go file, so
// the program is built from one place.
func TestTheStartLiesUnderCmd(t *testing.T) {
	t.Parallel()
	if found, err := filepath.Glob(filepath.Join(repoRoot, "*.go")); err != nil || len(found) > 0 {
		t.Errorf("Go files at the top: %v, %v; want none", found, err)
	}
}
