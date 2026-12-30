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

// TestTestHooks pins the tagged binary's environment: the upstream origins point
// compose at the fakes, and without a data folder nothing starts.
func TestTestHooks(t *testing.T) {
	t.Cleanup(func() { testDeps, testClock = nil, nil })
	f := fakeup.Start()
	t.Cleanup(f.Close)
	ca := filepath.Join(t.TempDir(), "animap.pem")
	if err := os.WriteFile(ca, f.Animap.CertPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv(envDataDir.String(), dir)
	t.Setenv(testSeaDexEnv, f.SeaDex.URL())
	t.Setenv(testAniListEnv, f.AniList.URL())
	t.Setenv(testAnimapEnv, f.Animap.URL())
	t.Setenv(testAnimapCAEnv, ca)

	if err := applyTestHooks(); err != nil {
		t.Fatal(err)
	}
	d, err := daemonDeps(nil, passes.WallClock{}, dir)
	if err != nil {
		t.Fatal(err)
	}
	up := d.upstream
	if up.seadex != f.SeaDex.URL() || up.anilist != f.AniList.URL() || up.mapping.Base != f.Animap.URL() || up.mapping.Repo != mapping.DefaultRepo {
		t.Errorf("upstreams = %+v", up)
	}
	rel, err := up.mapping.Latest(t.Context(), &http.Client{Transport: up.transport})
	if err != nil || rel.Tag != fakeup.DefaultAnimapTag {
		t.Errorf("the animap fake through the hooked transport: %+v, %v", rel, err)
	}

	t.Run("no data folder is an error", func(t *testing.T) {
		t.Setenv(envDataDir.String(), "")
		if err := applyTestHooks(); err == nil || !strings.Contains(err.Error(), envDataDir.String()) {
			t.Errorf("applyTestHooks with no data folder = %v, want an error that names %s", err, envDataDir)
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
