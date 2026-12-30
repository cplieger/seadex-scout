//go:build functional || seadex_scout_e2e

package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/fakeup"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/passes"
)

// TestTestHooks pins the tagged binary's environment: one config directory
// moves every daemon path, and the upstream origins and listen address
// point compose at the fakes.
func TestTestHooks(t *testing.T) {
	saved := []*string{&defaultDataDir, &defaultTriggerSocketPath, &defaultSetupTokenPath}
	before := make([]string, len(saved))
	for i, p := range saved {
		before[i] = *p
	}
	t.Cleanup(func() {
		for i, p := range saved {
			*p = before[i]
		}
		testDeps, testClock = nil, nil
	})
	f := fakeup.Start()
	t.Cleanup(f.Close)
	ca := filepath.Join(t.TempDir(), "animap.pem")
	if err := os.WriteFile(ca, f.Animap.CertPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv(testConfigDirEnv, dir)
	t.Setenv(testListenEnv, "127.0.0.1:0")
	t.Setenv(testSeaDexEnv, f.SeaDex.URL())
	t.Setenv(testAniListEnv, f.AniList.URL())
	t.Setenv(testAnimapEnv, f.Animap.URL())
	t.Setenv(testAnimapCAEnv, ca)

	if err := applyTestHooks(); err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]string{
		dir: defaultDataDir,
		filepath.Join(dir, "run", "trigger.sock"): defaultTriggerSocketPath,
		filepath.Join(dir, "run", "setup-token"):  defaultSetupTokenPath,
	} {
		if got != name {
			t.Errorf("path = %q, want %q", got, name)
		}
	}
	d, err := daemonDeps(nil, passes.WallClock{})
	if err != nil {
		t.Fatal(err)
	}
	if d.dir != defaultDataDir || d.setupToken != defaultSetupTokenPath {
		t.Errorf("daemonDeps paths = %q, %q", d.dir, d.setupToken)
	}
	if d.listen.addr != "127.0.0.1:0" {
		t.Errorf("listen addr = %q", d.listen.addr)
	}
	up := d.upstream
	if up.seadex != f.SeaDex.URL() || up.anilist != f.AniList.URL() || up.mapping.Base != f.Animap.URL() || up.mapping.Repo != mapping.DefaultRepo {
		t.Errorf("upstreams = %+v", up)
	}
	rel, err := up.mapping.Latest(t.Context(), &http.Client{Transport: up.transport})
	if err != nil || rel.Tag != fakeup.DefaultAnimapTag {
		t.Errorf("the animap fake through the hooked transport: %+v, %v", rel, err)
	}

	t.Run("no config directory is an error", func(t *testing.T) {
		t.Setenv(testConfigDirEnv, "")
		if err := applyTestHooks(); err == nil || !strings.Contains(err.Error(), testConfigDirEnv) {
			t.Errorf("applyTestHooks with no config directory = %v, want an error that names %s", err, testConfigDirEnv)
		}
	})
	t.Run("a file holding no certificate is an error", func(t *testing.T) {
		bad := filepath.Join(dir, "bad.pem")
		if err := os.WriteFile(bad, []byte("not a certificate"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(testAnimapCAEnv, bad)
		if err := applyTestHooks(); err == nil {
			t.Error("applyTestHooks with no PEM certificate = nil")
		}
	})
	t.Run("an unreadable certificate is an error", func(t *testing.T) {
		t.Setenv(testAnimapCAEnv, filepath.Join(dir, "missing.pem"))
		if err := applyTestHooks(); err == nil {
			t.Error("applyTestHooks with a missing certificate = nil")
		}
	})
}
