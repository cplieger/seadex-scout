//go:build functional

package functional

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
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

	resp, body := owner.send(t, http.MethodGet, "/api/settings/filters", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/settings/filters = %d %s", resp.StatusCode, body)
	}
	tag := decodeAs[wire.Settings](t, "the filters part", body).Tag
	boot, _ := owner.send(t, http.MethodGet, "/api/bootstrap", nil, nil)
	save := mustJSON(t, map[string]any{"filters": wire.FiltersSettings{
		ExcludeTags: map[string][]string{}, ArrTagsInclude: []string{}, ArrTagsExclude: []string{},
		Ignore: []wire.SafeInt{entryID}, ExcludeSpecials: true,
	}})
	site.d.refuseWrites(t)

	resp, body = owner.send(t, http.MethodPut, "/api/settings/filters", save, http.Header{
		"If-Match": {strconv.Quote(tag)}, "Account-Expect": {boot.Header.Get("Account-Hint")},
	})
	var env map[string]json.RawMessage
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("PUT /api/settings/filters body %s: %v", body, err)
	}
	if resp.StatusCode != http.StatusBadGateway || string(env["code"]) != `"outcome_unknown"` {
		t.Errorf("PUT /api/settings/filters with the commit failing = %d %s, want 502 outcome_unknown", resp.StatusCode, body)
	}
	if _, ok := env["detail"]; ok {
		t.Errorf("the outcome_unknown envelope carries a detail: %s", body)
	}

	site.d.wantExit1(t)
	if c, err := net.DialTimeout("tcp", site.d.addr, 5*time.Second); err == nil {
		_ = c.Close()
		t.Error("the product port accepts a connection after the exit")
	}
}

// refuseWrites makes the kernel refuse each write past a file's first byte.
func (d *daemon) refuseWrites(t *testing.T) {
	t.Helper()
	pid := strconv.Itoa(d.cmd.Process.Pid)
	if out, err := exec.CommandContext(t.Context(), "prlimit", "--fsize=1:", "--pid", pid).CombinedOutput(); err != nil {
		t.Fatalf("prlimit: %v %s", err, out)
	}
}

func (d *daemon) wantExit1(t *testing.T) {
	t.Helper()
	select {
	case <-d.exited:
	case <-time.After(waitTimeout):
		t.Fatalf("the daemon still runs %s after the unknown commit; output:\n%s", waitTimeout, d.logs.output())
	}
	if exit, ok := errors.AsType[*exec.ExitError](d.exitErr); !ok || exit.ExitCode() != 1 {
		t.Errorf("the daemon exited with %v, want status 1; output:\n%s", d.exitErr, d.logs.output())
	}
}

// TestUnknownCommitOfAStop: the write that ends the running check at a stop
// fails, and the process exits with status 1, as for any such write.
func TestUnknownCommitOfAStop(t *testing.T) {
	u := startUpstream(t)
	origin, err := url.Parse(u.Sonarr.URL())
	if err != nil {
		t.Fatal(err)
	}
	walking, once := make(chan struct{}), sync.Once{}
	proxy := httputil.NewSingleHostReverseProxy(origin)
	sonarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/series" {
			once.Do(func() { close(walking) })
			<-r.Context().Done()
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(sonarr.Close)
	d := startDaemon(t, u.env(t.TempDir(), append(u.sonarrEnv(),
		`SEADEX_SCOUT_TEST_CONNECTIONS={"sonarr": {"enabled": true, "url": "`+sonarr.URL+`"}}`)...))
	select {
	case <-walking:
	case <-time.After(waitTimeout):
		t.Fatalf("the first check read no series within %s; output:\n%s", waitTimeout, d.logs.output())
	}
	d.refuseWrites(t)
	if err := d.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	d.wantExit1(t)
}
