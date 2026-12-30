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

// TestAnothersRunDirLeavesTheSocketUnserved: a run directory another uid owns
// is refused. The daemon starts and serves anyway, with no trigger socket and
// one ERROR about it.
func TestAnothersRunDirLeavesTheSocketUnserved(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("chown to another uid needs root")
	}
	d, run, mode := runDirSite(t, func(dir string) error { return os.Chown(dir, 65534, 65534) })
	d.wantNoTrigger(t, run)
	wantMode(t, run, mode)
	d.stop(t)
}

// wantNoTrigger fails unless d said once that run takes no trigger socket and
// put none there.
func (d *daemon) wantNoTrigger(t *testing.T, run string) {
	t.Helper()
	const msg = "the trigger socket is unavailable"
	r := d.logs.wait(t, msg, 1, func(r logRecord) bool { return r.level() == "ERROR" && strings.HasPrefix(r.msg(), msg) })
	if r.str("error_kind") == "" || r.str("error") != "" {
		t.Errorf("%s: %v, want the refusal's kind and no error text", msg, r)
	}
	if _, err := os.Lstat(filepath.Join(run, "trigger.sock")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("trigger.sock: %v, want none", err)
	}
}

// TestOpenRunDirIsRefused: a run directory other uids can write to is left as
// it is and takes no socket.
func TestOpenRunDirIsRefused(t *testing.T) {
	d, run, mode := runDirSite(t, func(dir string) error { return os.Chmod(dir, 0o777) })
	d.wantNoTrigger(t, run)
	wantMode(t, run, mode)
	d.stop(t)
}
