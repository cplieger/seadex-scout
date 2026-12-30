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

// runDirSite starts the daemon with a sockets' folder that prep changed, and
// answers that folder with the mode prep left it.
func runDirSite(t *testing.T, prep func(dir string) error) (d *daemon, run string, mode fs.FileMode) {
	t.Helper()
	u := startUpstream(t)
	dir := t.TempDir()
	run = filepath.Join(dir, "admin")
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
	if _, err := os.Lstat(filepath.Join(run, "poll.sock")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("poll.sock: %v, want none", err)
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

// TestAConfigFolderOpenToEverybody: many a NAS makes the shared folders so. The
// app works over it whole: the store, the key file, poll and the admin commands,
// whose sockets lie elsewhere, in a folder of the app's own.
func TestAConfigFolderOpenToEverybody(t *testing.T) {
	u := startUpstream(t)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o777); err != nil { //nolint:gosec // G302: the case under test
		t.Fatal(err)
	}
	socket := "ADMIN_SOCKET=" + filepath.Join(t.TempDir(), "run", "admin.sock")
	d := startDaemon(t, append(u.env(dir, u.sonarrEnv()...), socket))
	d.waitHealthy(t)
	for _, args := range [][]string{{"poll"}, {"admin", "fingerprint"}} {
		if code, out := run(t, binary, append(cliEnv(dir), socket), nil, args...); code != 0 {
			t.Errorf("%v = exit %d, want 0; output:\n%s", args, code, out)
		}
	}
	for _, file := range []string{storeFile(dir), filepath.Join(dir, "keys", "seadex-scout.key")} {
		if _, err := os.Stat(file); err != nil {
			t.Errorf("the start left no %s: %v", filepath.Base(file), err)
		}
	}
	d.stop(t)
}
