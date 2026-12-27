package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The committed page files are checked here too, so a page table change
// with no regenerate fails go test where no bundle is built.
func TestCommittedPageFilesMatchThePages(t *testing.T) {
	files, err := renderPages(filepath.Join("..", src))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		t.Run(filepath.Base(name), func(t *testing.T) {
			got, err := os.ReadFile(name)
			if err != nil {
				t.Fatalf("%v; run go generate ./internal/webui/...", err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("%s does not match webui.Pages; run go generate ./internal/webui/...", name)
			}
		})
	}
}

func TestDistTreeCommitsOnlyItsIgnoreFile(t *testing.T) {
	got, err := os.ReadFile(filepath.Join("..", out, ".gitignore"))
	if err != nil {
		t.Fatalf("the dist tree's committed .gitignore, which go:embed needs in a clean clone: %v", err)
	}
	if string(got) != "*\n!.gitignore\n" {
		t.Errorf("dist/.gitignore = %q, want it to ignore everything but itself", got)
	}
}
