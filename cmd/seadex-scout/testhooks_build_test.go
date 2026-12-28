package main

import (
	"go/build"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// e2eOnlyFiles hold the e2e build's control routes, its clock and its test
// page.
var e2eOnlyFiles = []string{
	"internal/fakeup/control.go",
	"internal/webui/e2epage.go",
	"cmd/seadex-scout/testhooks_e2e.go",
}

func TestE2EOnlyFilesBuildOnlyUnderTheE2ETag(t *testing.T) {
	t.Chdir(repoRoot)
	for _, tags := range [][]string{nil, {"functional"}, {"seadex_scout_e2e"}, {"functional", "seadex_scout_e2e"}} {
		ctx := build.Default
		ctx.BuildTags = tags
		want := slices.Contains(tags, "seadex_scout_e2e")
		for _, f := range e2eOnlyFiles {
			got, err := ctx.MatchFile(filepath.Dir(f), filepath.Base(f))
			if err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			if got != want {
				t.Errorf("%s builds under tags %v: %v, want %v", f, tags, got, want)
			}
		}
	}
}

func TestE2EPathsNamedOnlyInE2EFiles(t *testing.T) {
	t.Chdir(repoRoot)
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); name == "node_modules" || name == "testdata" || strings.HasPrefix(name, ".") && path != "." {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || slices.Contains(e2eOnlyFiles, filepath.ToSlash(path)) {
			return nil
		}
		src, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		if strings.Contains(string(src), `"/e2e/`) {
			t.Errorf("%s names an e2e path outside the e2e build's files", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
