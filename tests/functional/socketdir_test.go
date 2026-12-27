//go:build functional

package functional

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestUnsafeRunDirLeavesTheSocketsUnserved: a run directory open to other
// uids, or owned by one, is refused. The daemon starts and serves anyway,
// both sockets and the setup token file stay unwritten, and each socket's
// ERROR names filesafe's refusal as its kind.
func TestUnsafeRunDirLeavesTheSocketsUnserved(t *testing.T) {
	u := startUpstream(t)
	for _, tc := range []struct {
		prep func(t *testing.T, dir string)
		name string
		kind string
	}{
		{name: "open to group and other", kind: "filesafe.ErrModeTooOpen", prep: func(t *testing.T, dir string) {
			if err := os.Chmod(dir, 0o777); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "owned by another uid", kind: "filesafe.ErrNotOwned", prep: func(t *testing.T, dir string) {
			if os.Geteuid() != 0 {
				t.Skip("chown to another uid needs root")
			}
			if err := os.Chown(dir, 65534, 65534); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			run := filepath.Join(dir, "run")
			if err := os.Mkdir(run, 0o700); err != nil {
				t.Fatal(err)
			}
			tc.prep(t, run)
			before, err := os.Stat(run)
			if err != nil {
				t.Fatal(err)
			}
			d := startDaemon(t, u.env(dir, u.sonarrEnv()...))
			d.waitHealthy(t)
			for _, s := range []struct{ msg, sock string }{
				{"the trigger socket is unavailable", "trigger.sock"},
				{"the admin socket is unavailable", "admin.sock"},
			} {
				r := d.logs.wait(t, s.msg, 1, func(r logRecord) bool {
					return r.level() == "ERROR" && strings.HasPrefix(r.msg(), s.msg)
				})
				if k := r.str("error_kind"); k != tc.kind || r.str("error") != "" {
					t.Errorf("%s: %v, want error_kind %s and no error text", s.msg, r, tc.kind)
				}
				if _, err := os.Lstat(filepath.Join(run, s.sock)); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("%s: %v, want no socket bound", s.sock, err)
				}
			}
			if _, err := os.Lstat(filepath.Join(run, "setup-token")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("setup token file: %v, want none written", err)
			}
			if after, err := os.Stat(run); err != nil || after.Mode() != before.Mode() {
				t.Errorf("run directory %v (%v), want it left at %v", after.Mode(), err, before.Mode())
			}
			d.stop(t)
		})
	}
}
