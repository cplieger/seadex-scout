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
// is refused. The daemon starts and serves anyway, with no socket and one ERROR
// about it.
func TestAnothersRunDirLeavesTheSocketUnserved(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("chown to another uid needs root")
	}
	d, run, mode := runDirSite(t, func(dir string) error { return os.Chown(dir, 65534, 65534) })
	d.wantNoSockets(t, run)
	wantMode(t, run, mode)
	d.stop(t)
}

// wantNoSockets fails unless d said once that its commands do not work and put
// no socket into run.
func (d *daemon) wantNoSockets(t *testing.T, run string) {
	t.Helper()
	const msg = "the app's own commands do not work until its next start"
	r := d.logs.wait(t, msg, 1, func(r logRecord) bool { return r.level() == "ERROR" && strings.HasPrefix(r.msg(), msg) })
	if r.str("commands") != "poll, admin" || r.str("error_kind") == "" || r.str("error") != "" {
		t.Errorf("%s: %v, want both commands, the refusal's kind and no error text", msg, r)
	}
	for _, name := range []string{"poll.sock", "admin.sock"} {
		if _, err := os.Lstat(filepath.Join(run, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v, want none", name, err)
		}
	}
}

// commandsWork fails unless poll and the admin commands reach the daemon of dir.
func commandsWork(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{{"poll"}, {"admin", "fingerprint"}} {
		if code, out := run(t, binary, cliEnv(dir), nil, args...); code != 0 {
			t.Errorf("%v = exit %d, want 0; output:\n%s", args, code, out)
		}
	}
}

// TestOpenRunDirIsServed: a run directory other uids can write to is left as it
// is, and one warning names it. Both ends of a socket check who the other is, so
// the commands work.
func TestOpenRunDirIsServed(t *testing.T) {
	d, dir, mode := runDirSite(t, func(dir string) error { return os.Chmod(dir, 0o777) })
	commandsWork(t, filepath.Dir(dir))
	d.logs.wait(t, "others can change the socket's directory", 1, func(r logRecord) bool {
		return r.level() == "WARN" && strings.Contains(r.msg(), "others can change the socket's directory")
	})
	wantMode(t, dir, mode)
	d.stop(t)
}

// TestADataFolderOpenToOthers: many a NAS makes the shared folders so. The app
// works over it whole: the store, the key file, poll and the admin commands,
// whose sockets lie in a folder of the app's own inside it.
func TestADataFolderOpenToOthers(t *testing.T) {
	for _, mode := range []fs.FileMode{0o770, 0o775, 0o777} {
		t.Run(mode.String(), func(t *testing.T) {
			u := startUpstream(t)
			dir := t.TempDir()
			if err := os.Chmod(dir, mode); err != nil {
				t.Fatal(err)
			}
			d := startDaemon(t, u.env(dir, u.sonarrEnv()...))
			d.waitHealthy(t)
			commandsWork(t, dir)
			for _, file := range []string{storeFile(dir), filepath.Join(dir, "keys", "seadex-scout.key")} {
				if _, err := os.Stat(file); err != nil {
					t.Errorf("the start left no %s: %v", filepath.Base(file), err)
				}
			}
			wantMode(t, filepath.Join(dir, "admin"), fs.ModeDir|0o700)
			d.stop(t)
		})
	}
}
