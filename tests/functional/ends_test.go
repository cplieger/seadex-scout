//go:build functional

package functional

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/go/storewire/backupapi"
)

// TestEndsNobodyAskedFor: the counter behind the alert SeadexScoutCrashing counts a kill and an
// end by the app itself over a save that the disk failed, and no end that somebody asked for. A
// backup that comes back begins it anew.
func TestEndsNobodyAskedFor(t *testing.T) {
	site := startAuthSite(t, startUpstream(t))
	owner := site.setUp(t)
	waitBackup(t, site.dir)
	resp, body := owner.send(t, http.MethodGet, "/api/backups/runs", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/backups/runs = %d %s", resp.StatusCode, body)
	}
	made := decodeAs[backupapi.Runs](t, "the backups", body).Runs
	if len(made) == 0 {
		t.Fatalf("GET /api/backups/runs = %s, want the first backup", body)
	}
	for _, c := range []struct {
		end  func(t *testing.T)
		how  string
		want float64
	}{
		{how: "a stop", want: 0, end: func(t *testing.T) { site.d.stop(t) }},
		{how: "a kill", want: 1, end: func(t *testing.T) {
			if err := site.d.cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
		}},
		{how: "a save that the disk failed", want: 2, end: func(t *testing.T) {
			site.d.refuseWrites(t)
			if code, out := run(t, binary, cliEnv(site.dir), nil, "poll"); code == 0 {
				t.Errorf("poll exits 0 though nothing can be saved; output:\n%s", out)
			}
			site.d.wantExit1(t)
		}},
		{how: "a stop after two such ends", want: 2, end: func(t *testing.T) { site.d.stop(t) }},
		{how: "a restore in the web UI", want: 0, end: func(t *testing.T) {
			body := mustJSON(t, map[string]any{"run": made[0].Run, "wish": "made-up-wish-0123456789"})
			if resp, answer := owner.send(t, http.MethodPost, "/api/backups/restore", body, nil); resp.StatusCode != http.StatusAccepted {
				t.Fatalf("POST /api/backups/restore = %d %s, want 202", resp.StatusCode, answer)
			}
		}},
		{how: "a stop to take the key file away", want: 0, end: func(t *testing.T) {
			site.d.stop(t)
			if err := os.Remove(filepath.Join(site.dir, "keys", "seadex-scout.key")); err != nil {
				t.Fatal(err)
			}
		}},
		{how: "a stop after admin new-key", want: 0, end: func(t *testing.T) {
			if code, out := run(t, binary, cliEnv(site.dir), nil, "admin", "new-key"); code != 0 {
				t.Fatalf("admin new-key: exit %d; output:\n%s", code, out)
			}
			site.d.stop(t)
		}},
	} {
		c.end(t)
		select {
		case <-site.d.exited:
		case <-time.After(waitTimeout):
			t.Fatalf("after %s seadex-scout still runs; output:\n%s", c.how, site.d.logs.output())
		}
		site.d = startDaemonAt(t, site.env, site.d.addr)
		if got := value(t, site.d.metrics(t), "seadex_scout_unclean_ends_total", nil); got != c.want {
			t.Errorf("after %s the counter is %v, want %v", c.how, got, c.want)
		}
	}
}
