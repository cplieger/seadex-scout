//go:build functional

package functional

import (
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/passes"
)

// waitBackup is the first backup of the daemon over dir, made once somebody has set it up.
func waitBackup(t *testing.T, dir string) string {
	t.Helper()
	for deadline := time.Now().Add(waitTimeout); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if made, _ := filepath.Glob(filepath.Join(dir, "backups", "seadex-scout-2*.db")); len(made) > 0 {
			return made[0]
		}
	}
	t.Fatalf("no backup within %s", waitTimeout)
	return ""
}

// TestStoreCommands runs the command `store` as a person does: beside the
// daemon it changes nothing, and on a stopped one's store it lists the first backup and takes
// it back, which the next start says once, and a reset leaves a store the next start treats
// as new.
func TestStoreCommands(t *testing.T) {
	u := startUpstream(t)
	dir := t.TempDir()
	d := startDaemon(t, u.env(dir, u.sonarrEnv()...))
	(&authSite{d: d, public: "https://" + d.addr, dir: dir}).setUp(t)
	backup := filepath.Base(waitBackup(t, dir))
	if code, out := run(t, binary, cliEnv(dir), nil, "poll"); code != 0 {
		t.Fatalf("poll: exit %d; output:\n%s", code, out)
	}
	store := func(code int, says string, args ...string) {
		t.Helper()
		if got, out := run(t, binary, cliEnv(dir), nil, append([]string{"store"}, args...)...); got != code || !strings.Contains(out, says) {
			t.Fatalf("store %q: exit %d, want %d and %q; output:\n%s", args, got, code, says, out)
		}
	}
	store(1, "seadex-scout is running. Stop it first.", "restore", backup)
	store(1, "seadex-scout is running. Stop it first.", "reset", "seadex-scout")
	d.stop(t)

	polled := func() bool {
		return slices.ContainsFunc(readState(t, dir).Runs, func(r storedRun) bool { return r.Trigger == passes.SourcePoll })
	}
	if !polled() {
		t.Fatal("the stopped daemon's store holds no poll's run")
	}
	store(2, "there is no such command", "compact")
	store(0, "seadex-scout: in order.", "check")
	store(0, backup, "backups")
	store(0, "Taken back.", "restore", backup)
	if polled() {
		t.Error("the restored store holds the run made after the backup")
	}
	d = startDaemon(t, u.env(dir))
	restored := d.logs.all(func(r logRecord) bool { return r.level() == "WARN" && r.msg() == "store.restore.done" })
	made, err := time.Parse("seadex-scout-20060102T150405Z.db", backup)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored) != 1 || restored[0].str("backup_at") != made.Format(time.RFC3339) {
		t.Errorf("WARN lines of the restore = %v, want one of the backup made at %v", restored, made)
	}
	if code, _ := d.getOps(t, "/readyz"); code != http.StatusOK {
		t.Error("the daemon does not serve the restored store")
	}
	d.stop(t)

	store(0, "new and empty.", "reset", "seadex-scout")
	d = startDaemon(t, u.env(dir, u.sonarrEnv()...))
	if r := d.waitPass(t, passes.KindFull, 1); r.str("run_id") != "1" {
		t.Errorf("the first check after the reset = %v, want run 1 of a new store", r)
	}
	d.stop(t)
}
