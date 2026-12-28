//go:build functional

package functional

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestShutdownAnswersUnknownCommit: a settings save the disk fails in the
// middle of answers 502 outcome_unknown with no detail before the process
// exits with status 1, and a request sent after it is refused, never served
// from memory.
func TestShutdownAnswersUnknownCommit(t *testing.T) {
	site := startAuthSiteOver(t, startUpstream(t), mfaIdP(t))
	owner := site.setUp(t)

	resp, body := owner.send(t, http.MethodGet, "/api/v1/settings/filters", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/settings/filters = %d %s", resp.StatusCode, body)
	}
	tag := decodeAs[wire.Settings](t, "the filters part", body).Tag
	boot, _ := owner.send(t, http.MethodGet, "/api/v1/bootstrap", nil, nil)
	save := mustJSON(t, map[string]any{"filters": wire.FiltersSettings{
		ExcludeTags: map[string][]string{}, ArrTagsInclude: []string{}, ArrTagsExclude: []string{},
		Ignore: []wire.SafeInt{entryID}, ExcludeSpecials: true,
	}})
	// From here on the kernel refuses each write past a file's first byte.
	pid := strconv.Itoa(site.d.cmd.Process.Pid)
	if out, err := exec.CommandContext(t.Context(), "prlimit", "--fsize=1:", "--pid", pid).CombinedOutput(); err != nil {
		t.Fatalf("prlimit: %v %s", err, out)
	}

	resp, body = owner.send(t, http.MethodPut, "/api/v1/settings/filters", save, http.Header{
		"If-Match": {strconv.Quote(tag)}, "Account-Expect": {boot.Header.Get("Account-Hint")},
	})
	var env map[string]json.RawMessage
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("PUT /api/v1/settings/filters body %s: %v", body, err)
	}
	if resp.StatusCode != http.StatusBadGateway || string(env["code"]) != `"outcome_unknown"` {
		t.Errorf("PUT /api/v1/settings/filters with the commit failing = %d %s, want 502 outcome_unknown", resp.StatusCode, body)
	}
	if _, ok := env["detail"]; ok {
		t.Errorf("the outcome_unknown envelope carries a detail: %s", body)
	}

	select {
	case <-site.d.exited:
	case <-time.After(waitTimeout):
		t.Fatalf("the daemon still runs %s after the unknown commit; output:\n%s", waitTimeout, site.d.logs.output())
	}
	if exit, ok := errors.AsType[*exec.ExitError](site.d.exitErr); !ok || exit.ExitCode() != 1 {
		t.Errorf("the daemon exited with %v, want status 1", site.d.exitErr)
	}
	if c, err := net.DialTimeout("tcp", site.d.addr, 5*time.Second); err == nil {
		_ = c.Close()
		t.Error("the product port accepts a connection after the exit")
	}
}
