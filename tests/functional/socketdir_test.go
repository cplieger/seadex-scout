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

// runDirSite starts the daemon over a config directory whose run directory
// prep changed, and answers the run directory with the mode prep left it.
func runDirSite(t *testing.T, prep func(dir string) error) (d *daemon, run string, mode fs.FileMode) {
	t.Helper()
	u := startUpstream(t)
	dir := t.TempDir()
	run = filepath.Join(dir, "run")
	if err := errors.Join(os.Mkdir(run, 0o700), prep(run)); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(run)
	if err != nil {
		t.Fatal(err)
	}
	d = startDaemon(t, u.env(dir, u.sonarrEnv()...))
	d.waitHealthy(t)
	return d, run, fi.Mode()
}

func wantMode(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	if fi, err := os.Lstat(path); err != nil || fi.Mode() != want {
		t.Errorf("%s: %v (%v), want %v", filepath.Base(path), fi, err, want)
	}
}

// TestAnothersRunDirLeavesTheSocketsUnserved: a run directory another uid
// owns is refused. The daemon starts and serves anyway, both sockets and the
// setup token file stay unwritten, and each socket's ERROR names filesafe's
// refusal as its kind.
func TestAnothersRunDirLeavesTheSocketsUnserved(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("chown to another uid needs root")
	}
	d, run, mode := runDirSite(t, func(dir string) error { return os.Chown(dir, 65534, 65534) })
	for _, msg := range []string{"the trigger socket is unavailable", "the admin socket is unavailable"} {
		r := d.logs.wait(t, msg, 1, func(r logRecord) bool { return r.level() == "ERROR" && strings.HasPrefix(r.msg(), msg) })
		if k := r.str("error_kind"); k != "filesafe.ErrNotOwned" || r.str("error") != "" {
			t.Errorf("%s: %v, want error_kind filesafe.ErrNotOwned and no error text", msg, r)
		}
	}
	for _, name := range []string{"trigger.sock", "admin.sock", "setup-token"} {
		if _, err := os.Lstat(filepath.Join(run, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v, want none", name, err)
		}
	}
	wantMode(t, run, mode)
	d.stop(t)
}

// TestOpenRunDirIsWarnedOf: a run directory open to other uids is left as it
// is with a WARN of who can reach it, and what the daemon puts in it is open
// to its own uid alone.
func TestOpenRunDirIsWarnedOf(t *testing.T) {
	d, run, mode := runDirSite(t, func(dir string) error { return os.Chmod(dir, 0o777) })
	r := d.logs.wait(t, "the run directory's WARN", 1, withMsg("filesafe: private directory is not shown owner-only"))
	if r.level() != "WARN" || !strings.Contains(r.str("reach"), "everyone") {
		t.Errorf("the run directory's line = %v, want a WARN naming everyone", r)
	}
	wantMode(t, filepath.Join(run, "trigger.sock"), fs.ModeSocket|0o600)
	wantMode(t, filepath.Join(run, "admin.sock"), fs.ModeSocket|0o600)
	wantMode(t, filepath.Join(run, "setup-token"), 0o600)
	wantMode(t, run, mode)
	d.stop(t)
}
