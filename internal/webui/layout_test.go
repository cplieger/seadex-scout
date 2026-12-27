package webui

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The client lives in web/ at the repository root: its sources and tests
// under web/src/, beside the generated web/src/api/, and its configs at
// web/. This package holds Go code and the dist/ tree go:embed reads.
func TestPackageHoldsNoClientSource(t *testing.T) {
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == "dist" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			t.Errorf("internal/webui/%s: only Go code and dist/ belong here; client files go under web/", filepath.ToSlash(path))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestClientSourcesLiveInWebSrc(t *testing.T) {
	web := filepath.Join("..", "..", "web")
	for _, name := range []string{"package.json", "src/main.ts", "src/app.css", "src/api/client.gen.ts", "src/api/types.gen.ts"} {
		if _, err := os.Stat(filepath.Join(web, filepath.FromSlash(name))); err != nil {
			t.Errorf("web/%s: %v", name, err)
		}
	}
	entries, err := os.ReadDir(web)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || (filepath.Ext(name) != ".ts" && filepath.Ext(name) != ".css") {
			continue
		}
		if !strings.HasSuffix(name, ".config.ts") && !strings.HasSuffix(name, ".gen.ts") {
			t.Errorf("web/%s: sources and tests go under web/src/; web/ holds configs and generated page files", name)
		}
	}
}
