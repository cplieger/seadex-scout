package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// clientPin is one npm package the image fetches as a tarball by a Dockerfile ARG.
type clientPin struct {
	pkg, arg string
}

var clientPins = []clientPin{
	{"@cplieger/ui", "CPLIEGER_UI_VERSION"},
	{"@cplieger/reactive", "CPLIEGER_REACTIVE_VERSION"},
	{"@cplieger/httpwire", "CPLIEGER_HTTPWIRE_VERSION"},
}

// pinMismatch reports how, for each client pin, the Dockerfile's ARG, the
// version package-lock.json resolves and package.json's pin disagree. The
// image bundles from the ARG's tarball while npm test runs on the lockfile,
// so a difference ships a version no test ran.
func pinMismatch(dockerfile, lock, pkg []byte) error {
	var l struct {
		Packages map[string]struct {
			Version string `json:"version"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(lock, &l); err != nil {
		return fmt.Errorf("package-lock.json: %w", err)
	}
	var p struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if err := json.Unmarshal(pkg, &p); err != nil {
		return fmt.Errorf("package.json: %w", err)
	}
	var errs []error
	for _, c := range clientPins {
		m := regexp.MustCompile(`(?m)^ARG ` + c.arg + `=(\S+)$`).FindSubmatchIndex(dockerfile)
		if m == nil {
			errs = append(errs, fmt.Errorf("the Dockerfile has no ARG %s", c.arg))
			continue
		}
		arg := string(dockerfile[m[2]:m[3]])
		comment := "# renovate: datasource=npm depName=" + c.pkg
		above := strings.TrimRight(string(dockerfile[:m[0]]), "\n")
		if !strings.HasSuffix(above, "\n"+comment) {
			errs = append(errs, fmt.Errorf("ARG %s is not directly under %q, so Renovate never bumps it", c.arg, comment))
		}
		locked := l.Packages["node_modules/"+c.pkg].Version
		pinned := p.Dependencies[c.pkg]
		if arg != locked || pinned != locked {
			errs = append(errs, fmt.Errorf("%s: Dockerfile ARG %q, package-lock.json %q, package.json %q; bump all three in one change", c.pkg, arg, locked, pinned))
		}
	}
	return errors.Join(errs...)
}

func readFiles(t *testing.T, paths ...string) [][]byte {
	t.Helper()
	out := make([][]byte, len(paths))
	for i, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = b
	}
	return out
}

func TestUIPinMismatchOnFixtures(t *testing.T) {
	t.Parallel()
	dir := filepath.Join("testdata", "uipin")
	lockAndPkg := readFiles(t, filepath.Join(dir, "package-lock.json"), filepath.Join(dir, "package.json"))
	for _, tc := range []struct {
		dockerfile string
		want       string
	}{
		{"same.dockerfile.txt", ""},
		{"ahead.dockerfile.txt", `Dockerfile ARG "1.1.1", package-lock.json "1.1.0"`},
		{"nocomment.dockerfile.txt", "Renovate never bumps it"},
		{"reactive-ahead.dockerfile.txt", `@cplieger/reactive: Dockerfile ARG "2.4.1", package-lock.json "2.4.0"`},
		{"reactive-nocomment.dockerfile.txt", "ARG CPLIEGER_REACTIVE_VERSION is not directly under"},
		{"reactive-missing.dockerfile.txt", "no ARG CPLIEGER_REACTIVE_VERSION"},
		{"httpwire-missing.dockerfile.txt", "no ARG CPLIEGER_HTTPWIRE_VERSION"},
	} {
		t.Run(tc.dockerfile, func(t *testing.T) {
			df := readFiles(t, filepath.Join(dir, tc.dockerfile))[0]
			err := pinMismatch(df, lockAndPkg[0], lockAndPkg[1])
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("err = %v, want none", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("err = %v, want one containing %q", err, tc.want)
			}
		})
	}
	t.Run("a caret range in package.json", func(t *testing.T) {
		df := readFiles(t, filepath.Join(dir, "same.dockerfile.txt"))[0]
		caret := []byte(`{"dependencies":{"@cplieger/ui":"^1.1.0","@cplieger/reactive":"2.4.0","@cplieger/httpwire":"1.0.0"}}`)
		if err := pinMismatch(df, lockAndPkg[0], caret); err == nil {
			t.Error("a caret range passed")
		}
	})
}

func TestUIPinMatchesAcrossDockerfileAndLockfile(t *testing.T) {
	t.Parallel()
	f := readFiles(t,
		filepath.Join(repoRoot, "Dockerfile"),
		filepath.Join(clientSrc, "package-lock.json"),
		filepath.Join(clientSrc, "package.json"),
	)
	if err := pinMismatch(f[0], f[1], f[2]); err != nil {
		t.Error(err)
	}
}

// measureFloor is the first measure/v3 tag whose WithValues refuses an
// undeclared label value; obs and alerting declare their fixed lists with it.
const measureFloor = "v3.0.0-dev.3"

func TestMeasurePin(t *testing.T) {
	t.Parallel()
	mod := readFiles(t, filepath.Join(repoRoot, "go.mod"))[0]
	m := regexp.MustCompile(`(?m)^\s*github\.com/cplieger/go/measure/v3 (\S+)`).FindSubmatch(mod)
	if m == nil {
		t.Fatal("go.mod requires no github.com/cplieger/go/measure/v3")
	}
	v := string(m[1])
	if module.IsPseudoVersion(v) || semver.Compare(v, measureFloor) < 0 {
		t.Errorf("go.mod pins measure/v3 %s, want a published tag at %s or later", v, measureFloor)
	}
}

// TestBuildName: the version is what the finished image says, else what is built in, else dev.
func TestBuildName(t *testing.T) {
	prev := buildVersion
	t.Cleanup(func() { buildVersion = prev })
	for _, c := range []struct{ image, built, want string }{
		{"v9.8.7", "v1.2.3", "v9.8.7"},
		{"", "v1.2.3", "v1.2.3"},
		{"", "", "dev"},
	} {
		t.Setenv("BUILD_VERSION", c.image)
		buildVersion = c.built
		if got := buildName(); got != c.want {
			t.Errorf("with %q in the image and %q built in, buildName() = %q, want %q", c.image, c.built, got, c.want)
		}
	}
}

// TestDockerfileStampsTheBuildVersion pins the stamp's path: go build
// discards a -X naming no variable without a word, so only this read
// catches a renamed one.
func TestDockerfileStampsTheBuildVersion(t *testing.T) {
	t.Parallel()
	df := string(readFiles(t, filepath.Join(repoRoot, "Dockerfile"))[0])
	if !regexp.MustCompile(`(?m)^ARG BUILD_VERSION=`).MatchString(df) {
		t.Error("the Dockerfile declares no ARG BUILD_VERSION")
	}
	if !strings.Contains(df, "-X main.buildVersion=${BUILD_VERSION}") {
		t.Error("the Dockerfile's go build stamps no -X main.buildVersion=${BUILD_VERSION}")
	}
}
