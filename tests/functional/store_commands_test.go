//go:build functional

package functional

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/passes"
)

// waitBackup is the first backup of the daemon over dir, made at its start.
func waitBackup(t *testing.T, dir string) string {
	t.Helper()
	for deadline := time.Now().Add(waitTimeout); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if made, _ := filepath.Glob(filepath.Join(dir, "backups", "seadex-scout-*.db")); len(made) > 0 {
			return made[0]
		}
	}
	t.Fatalf("no backup within %s", waitTimeout)
	return ""
}

// TestStoreCommands: each store command refuses a running daemon's store and
// works on a stopped one's. A restore brings the backup's runs back and the
// next start says so once; a reset leaves a store the next start treats as
// new.
func TestStoreCommands(t *testing.T) {
	u := startUpstream(t)
	dir := t.TempDir()
	d := startDaemon(t, u.env(dir, u.sonarrEnv()...))
	backup := waitBackup(t, dir)
	if code, out := run(t, binary, cliEnv(dir), nil, "poll"); code != 0 {
		t.Fatalf("poll: exit %d; output:\n%s", code, out)
	}
	commands := [][]string{{"store", "restore", backup}, {"store", "restore", backup, "--without-today"}, {"store", "reset"}}
	for _, args := range commands {
		if code, out := run(t, binary, cliEnv(dir), nil, args...); code != 1 || errorLines(out, "the daemon is running: stop the container first") != 1 {
			t.Errorf("%q beside the daemon: exit %d, want 1 and one ERROR saying so; output:\n%s", args, code, out)
		}
	}
	d.stop(t)

	polled := func() bool {
		return slices.ContainsFunc(readState(t, dir).Runs, func(r storedRun) bool { return r.Trigger == passes.SourcePoll })
	}
	if !polled() {
		t.Fatal("the stopped daemon's store holds no poll's run")
	}
	if code, out := run(t, binary, cliEnv(dir), nil, commands[0]...); code != 0 {
		t.Fatalf("store restore: exit %d, want 0; output:\n%s", code, out)
	}
	if polled() {
		t.Error("the restored store holds the run made after the backup")
	}
	d = startDaemon(t, u.env(dir))
	if r := d.logs.all(func(r logRecord) bool { return r.level() == "WARN" && strings.Contains(r.msg(), "restored") }); len(r) != 1 {
		t.Errorf("WARN lines of the restore = %v, want one naming %s", r, filepath.Base(backup))
	}
	if code, _ := d.get(t, "/api/bootstrap"); code == 503 {
		t.Error("the daemon does not serve the restored store")
	}
	d.stop(t)

	if code, out := run(t, binary, cliEnv(dir), nil, commands[2]...); code != 0 {
		t.Fatalf("store reset: exit %d, want 0; output:\n%s", code, out)
	}
	d = startDaemon(t, u.env(dir, u.sonarrEnv()...))
	if r := d.waitPass(t, passes.KindFull, 1); r.str("run_id") != "1" {
		t.Errorf("the first check after the reset = %v, want run 1 of a new store", r)
	}
	d.stop(t)
}
