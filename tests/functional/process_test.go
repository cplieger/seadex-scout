//go:build functional

package functional

import (
	"bytes"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/cplieger/seadex-scout/internal/fakeup"
	"github.com/cplieger/seadex-scout/internal/passes"
)

func storeFile(dir string) string { return filepath.Join(dir, "sqlite-live", "seadex-scout.db") }

func socketPath(dir string) string { return filepath.Join(dir, "run", "trigger.sock") }

// errorLines counts the ERROR lines of out whose message starts with prefix.
func errorLines(out, prefix string) int {
	n := 0
	for _, r := range parseLines(out) {
		if r.level() == "ERROR" && strings.HasPrefix(r.msg(), prefix) {
			n++
		}
	}
	return n
}

func TestPollWithoutADaemon(t *testing.T) {
	u := startUpstream(t)
	stopped := t.TempDir()
	startDaemon(t, u.env(stopped, u.sonarrEnv()...)).stop(t)
	if _, err := os.Stat(storeFile(stopped)); err != nil {
		t.Fatalf("the stopped daemon left no store file: %v", err)
	}

	for _, dir := range []struct{ name, path string }{
		{"an empty config directory", t.TempDir()},
		{"a stopped daemon's config directory", stopped},
	} {
		for _, args := range [][]string{{"poll"}, {"poll", "--full"}} {
			t.Run(dir.name+" "+strings.Join(args, " "), func(t *testing.T) {
				before := treeState(t, dir.path)
				storeBefore, storeErr := os.ReadFile(storeFile(dir.path))

				code, out := run(t, binary, cliEnv(dir.path), nil, args...)
				if code != 1 {
					t.Errorf("exit = %d, want 1; output:\n%s", code, out)
				}
				if n := errorLines(out, "no seadex-scout daemon is listening on "+socketPath(dir.path)); n != 1 {
					t.Errorf("ERROR lines naming the daemon and its socket = %d, want 1; output:\n%s", n, out)
				}
				if !strings.Contains(out, "docker exec") {
					t.Errorf("no line says how to reach the daemon; output:\n%s", out)
				}
				if after := treeState(t, dir.path); !maps.Equal(before, after) {
					t.Errorf("poll changed the config directory: before %v, after %v", before, after)
				}
				storeAfter, err := os.ReadFile(storeFile(dir.path))
				if (storeErr == nil) != (err == nil) || !bytes.Equal(storeBefore, storeAfter) {
					t.Errorf("poll changed the store file: before (%v) %d bytes, after (%v) %d bytes", storeErr, len(storeBefore), err, len(storeAfter))
				}
			})
		}
	}
}

// TestHealthSubcommand is the image HEALTHCHECK: `seadex-scout health`
// probes /healthz on OPS_LISTEN_ADDR's address, and fails once nothing
// listens there with a line that holds no part of the URL.
func TestHealthSubcommand(t *testing.T) {
	u := startUpstream(t)
	dir := t.TempDir()
	d := startDaemon(t, u.env(dir, u.sonarrEnv()...))
	d.waitHealthy(t)
	probeEnv := append(cliEnv(dir), "OPS_LISTEN_ADDR="+d.ops)
	if code, out := run(t, binary, probeEnv, nil, "health"); code != 0 {
		t.Errorf("health against the running daemon: exit %d, want 0; output:\n%s", code, out)
	}
	if code, out := run(t, binary, append(cliEnv(dir), "OPS_LISTEN_ADDR="+d.addr), nil, "health"); code != 1 {
		t.Errorf("health against the product port: exit %d, want 1, since /healthz is not served there; output:\n%s", code, out)
	}
	d.stop(t)
	code, out := run(t, binary, probeEnv, nil, "health")
	if code != 1 {
		t.Errorf("health with nothing listening: exit %d, want 1; output:\n%s", code, out)
	}
	if !strings.Contains(out, "connection refused") || strings.Contains(out, d.ops) {
		t.Errorf("the failed probe names no refused connection, or names the address, which health/v2's probe keeps out of its verdict lines; output:\n%s", out)
	}
}

// startFailure is the ERROR the daemon exits 1 with when its start fails.
func startFailure(t *testing.T, out string) logRecord {
	t.Helper()
	for _, r := range parseLines(out) {
		if r.level() == "ERROR" && r.msg() == "seadex-scout failed" {
			return r
		}
	}
	t.Fatalf("no start-failure ERROR line; output:\n%s", out)
	return nil
}

// TestHeldPortEndsTheStart: a listener whose port another process holds
// ends the start with exit 1 and one ERROR naming the error's kind, never
// its text or the address.
func TestHeldPortEndsTheStart(t *testing.T) {
	u := startUpstream(t)
	for _, tc := range []struct{ name, setting string }{
		{"the product port", "the web UI and Torznab port"},
		{"the ops listener", "OPS_LISTEN_ADDR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			held, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = held.Close() })
			product, ops := held.Addr().String(), freeAddr(t)
			if tc.setting == "OPS_LISTEN_ADDR" {
				product, ops = freeAddr(t), held.Addr().String()
			}
			env := u.env(t.TempDir(), "SEADEX_SCOUT_TEST_LISTEN="+product, "OPS_LISTEN_ADDR="+ops)
			code, out := run(t, binary, env, nil)
			if code != 1 {
				t.Fatalf("exit %d with %s held, want 1; output:\n%s", code, held.Addr(), out)
			}
			if r := startFailure(t, out); r.str("error_kind") != "syscall.Errno" || r.str("error") != "" {
				t.Errorf("the ERROR %v, want error_kind syscall.Errno and no error text", r)
			}
			if strings.Contains(out, held.Addr().String()) {
				t.Errorf("the output names the held address %s:\n%s", held.Addr(), out)
			}
		})
	}
}

// TestOpsPortOnTheProductPortRefusesStart: an OPS_LISTEN_ADDR naming the
// product port's socket is the one setting that stops the start, with one
// ERROR naming the error's kind and never its text.
func TestOpsPortOnTheProductPortRefusesStart(t *testing.T) {
	u := startUpstream(t)
	addr := freeAddr(t)
	env := u.env(t.TempDir(), "SEADEX_SCOUT_TEST_LISTEN="+addr, "OPS_LISTEN_ADDR="+addr)
	code, out := run(t, binary, env, nil)
	if code != 1 {
		t.Fatalf("exit %d, want 1; output:\n%s", code, out)
	}
	if r := startFailure(t, out); r.str("error_kind") == "" || r.str("error") != "" {
		t.Errorf("the ERROR %v, want an error_kind and no error text", r)
	}
}

func TestPollAgainstAStaleSocket(t *testing.T) {
	dir := t.TempDir()
	sock := socketPath(dir)
	if err := os.Mkdir(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = ln.Close()
	before := treeState(t, dir)

	code, out := run(t, binary, cliEnv(dir), nil, "poll")
	if code != 1 {
		t.Errorf("exit = %d, want 1; output:\n%s", code, out)
	}
	if n := errorLines(out, "no seadex-scout daemon is listening on "+sock); n != 1 {
		t.Errorf("ERROR lines naming the stale socket = %d, want 1; output:\n%s", n, out)
	}
	if after := treeState(t, dir); !maps.Equal(before, after) {
		t.Errorf("poll changed the config directory: before %v, after %v", before, after)
	}
}

// executableCopy copies the binary into a new directory under /tmp that
// every uid can traverse.
func executableCopy(t *testing.T) string {
	t.Helper()
	dir := worldDir(t)
	data, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "seadex-scout")
	// ForkLock: a parallel exec would inherit the open write fd (golang/go#22315).
	syscall.ForkLock.RLock()
	err = os.WriteFile(bin, data, 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	return bin
}

// worldDir is a new 0755 directory under /tmp: uid 65534 must traverse
// every ancestor, which TMPDIR need not allow.
func worldDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "seadex-scout-functional-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPollAsAnotherUser(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("dropping to another uid needs root")
	}
	u := startUpstream(t)
	dir := worldDir(t)
	d := startDaemon(t, u.env(dir, u.sonarrEnv()...))
	bin := executableCopy(t)

	code, out := run(t, bin, cliEnv(dir), &syscall.Credential{Uid: 65534, Gid: 65534}, "poll")
	if code != 1 {
		t.Fatalf("poll as uid 65534: exit %d, want 1; output:\n%s", code, out)
	}
	for _, want := range []string{"refused this user", "docker exec --user", "ofelia.job-exec"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "no seadex-scout daemon") {
		t.Errorf("a refused user was told no daemon is running:\n%s", out)
	}
	d.stop(t)
	if got := d.logs.all(withMsg("poll request queued")); len(got) != 0 {
		t.Errorf("the daemon queued %d requests from a refused user, want 0", len(got))
	}
	for _, r := range readState(t, dir).Runs {
		if r.Trigger == passes.SourcePoll {
			t.Errorf("a refused user's poll ran a pass: %+v", r)
		}
	}
}

func TestPollThroughTheDaemon(t *testing.T) {
	u := startUpstream(t)
	dir := t.TempDir()
	d := startDaemon(t, u.env(dir, u.sonarrEnv()...))
	// A poll queued behind the boot's full check is answered as covered by it.
	d.waitPass(t, passes.KindFull, 1)
	const findings = "seadex_scout_release_finding"
	if got := series(d.metrics(t), findings, nil); len(got) != 0 {
		t.Fatalf("release findings after the first full check = %+v, want none: a first start's baseline forfeits them", got)
	}

	t.Run("a quick check that finishes exits 0 and its publish exports the finding", func(t *testing.T) {
		u.serveNewBest(t)
		if code, out := run(t, binary, cliEnv(dir), nil, "poll"); code != 0 {
			t.Fatalf("poll: exit %d, want 0; output:\n%s", code, out)
		}
		got := series(d.metrics(t), findings, nil)
		if len(got) != 1 {
			t.Fatalf("release findings after the quick check = %+v, want the new best's one finding", got)
		}
		if got[0].value != 1 {
			t.Errorf("the finding's series = %v, want 1 while open", got[0].value)
		}
		want := map[string]string{
			"class": "better_release", "al_id": strconv.Itoa(entryID), "arr": "sonarr", "title": "Show",
			"recommended_group": newBestGroup, "nyaa_url": newBestURL,
		}
		for name, v := range want {
			if got[0].labels[name] != v {
				t.Errorf("label %s = %q, want %q", name, got[0].labels[name], v)
			}
		}
	})

	polls := []struct {
		name string
		args []string
	}{
		{"a full check", []string{"poll", "--full"}},
		{"a re-evaluate", []string{"poll", "--reevaluate"}},
	}
	for _, p := range polls {
		t.Run(p.name+" that finishes exits 0", func(t *testing.T) {
			if code, out := run(t, binary, cliEnv(dir), nil, p.args...); code != 0 {
				t.Errorf("%q: exit %d, want 0; output:\n%s", p.args, code, out)
			}
		})
	}
	t.Run("a degraded pass exits 0 naming its reason", func(t *testing.T) {
		if err := u.SeaDex.Set(fakeup.SeaDexState{Status: 500}); err != nil {
			t.Fatal(err)
		}
		code, out := run(t, binary, cliEnv(dir), nil, "poll")
		if code != 0 {
			t.Errorf("exit %d, want 0; output:\n%s", code, out)
		}
		if !slices.ContainsFunc(parseLines(out), func(r logRecord) bool {
			return r.msg() == "poll pass finished" && r.str("reason") != ""
		}) {
			t.Errorf("no finished line names the degraded pass's reason; output:\n%s", out)
		}
	})
	d.stop(t)

	var got []passes.Kind
	var results []passes.Result
	for _, r := range readState(t, dir).Runs {
		if r.Trigger == passes.SourcePoll {
			got = append(got, r.Kind)
			results = append(results, r.Result)
		}
	}
	want := []passes.Kind{passes.KindQuick, passes.KindFull, passes.KindReevaluate, passes.KindQuick}
	if queued := d.logs.all(withMsg("poll request queued")); len(queued) != len(want) {
		t.Errorf("the daemon queued %d poll requests, want %d", len(queued), len(want))
	}
	if !slices.Equal(got, want) {
		t.Errorf("the daemon's poll-triggered runs = %v, want %v", got, want)
	}
	wantResults := []passes.Result{passes.ResultOK, passes.ResultOK, passes.ResultOK, passes.ResultDegraded}
	if !slices.Equal(results, wantResults) {
		t.Errorf("their results = %v, want %v", results, wantResults)
	}
}
