//go:build functional

package functional

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/seadex-scout/internal/fakeup"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// binary is the seadex-scout binary TestMain builds with the functional tag.
var binary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "seadex-scout-functional-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binary = filepath.Join(dir, "seadex-scout")
	build := exec.Command("go", "build", "-tags", "functional", "-o", binary, "./cmd/seadex-scout")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "go build -tags functional: %v\n%s", err, out)
		_ = os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// waitTimeout bounds every wait for a log line, a pass or an exit.
const waitTimeout = 90 * time.Second

// The secrets the fakes accept and the environment hands the daemon.
const (
	sonarrKey   = "sonarr-test-key"
	prowlarrKey = "prowlarr-test-key"
)

// The library fixture: Sonarr's one series holds otherGroup's release of
// entryID, whose SeaDex best is bestGroup's Nyaa torrent, so the first full
// check judges an upgrade.
const (
	entryID    = 101
	seriesID   = 1
	seriesTVDB = 10100
	bestGroup  = "Best"
	otherGroup = "Other"
	gib        = int64(1) << 30
)

// upstream is the upstream fakes and the certificate file the binary trusts
// for the animap fake's TLS.
type upstream struct {
	*fakeup.Fakes
	ca string
}

// startUpstream starts the fakes serving the library fixture.
func startUpstream(t *testing.T) *upstream {
	t.Helper()
	f := fakeup.Start()
	t.Cleanup(f.Close)
	ca := filepath.Join(t.TempDir(), "animap.pem")
	if err := os.WriteFile(ca, f.Animap.CertPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	u := &upstream{Fakes: f, ca: ca}
	u.serveLibrary(t)
	return u
}

func (u *upstream) serveLibrary(t *testing.T) {
	t.Helper()
	updated := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	err := errors.Join(
		u.SeaDex.Set(fakeup.SeaDexState{Entries: []fakeup.SeaDexEntry{{
			AniListID: entryID, Updated: updated, Torrents: []fakeup.SeaDexTorrent{{
				ReleaseGroup: bestGroup, Tracker: "Nyaa", InfoHash: "0123456789abcdef0123456789abcdef01234567",
				URL: "https://nyaa.si/view/101", IsBest: true,
				Files: []fakeup.SeaDexFile{{Name: "Show - 01 [Best].mkv", Length: gib}},
			}},
		}}}),
		u.AniList.Set(fakeup.AniListState{Media: []fakeup.AniListMedia{{ID: entryID, Romaji: "Show", Format: "TV", Year: 2020}}}),
		u.Animap.Set(fakeup.AnimapState{Document: &mapread.Document{
			Anime: []mapread.Anime{{
				AniDBID: entryID, TVDBID: seriesTVDB, Last: mapread.Last{Regular: 1},
				Episodes: []mapread.Run{{Kind: mapread.Regular, Start: 1, End: 1}},
			}},
			Entries: []mapread.Entry{{AniListID: entryID, Parts: []mapread.Part{{AniDBID: entryID, Kind: mapread.Regular}}}},
		}}),
		u.Sonarr.Set(fakeup.SonarrState{
			APIKey: sonarrKey,
			Series: []fakeup.Series{{ID: seriesID, Title: "Show", TVDBID: seriesTVDB, Year: 2020, Files: []fakeup.ArrFile{
				{Path: "Show/Show - 01 [Other].mkv", Group: otherGroup, Season: 1, Episodes: []int{1}, Size: gib + 1},
			}}},
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
}

// The release SeaDex curates as entryID's new best in serveNewBest.
const (
	newBestGroup = "Newer"
	newBestURL   = "https://nyaa.si/view/102"
)

// serveNewBest makes newBestGroup's Nyaa torrent entryID's only best,
// updated now so a quick check's change window reads it.
func (u *upstream) serveNewBest(t *testing.T) {
	t.Helper()
	err := u.SeaDex.Set(fakeup.SeaDexState{Entries: []fakeup.SeaDexEntry{{
		AniListID: entryID, Updated: time.Now(), Torrents: []fakeup.SeaDexTorrent{{
			ReleaseGroup: newBestGroup, Tracker: "Nyaa", InfoHash: "89abcdef0123456789abcdef0123456789abcdef",
			URL: newBestURL, IsBest: true,
			Files: []fakeup.SeaDexFile{{Name: "Show - 01 [" + newBestGroup + "].mkv", Length: gib}},
		}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
}

// cliEnv is the environment of a command run against the data folder
// dir: the directory alone, so no upstream or listener setting applies.
func cliEnv(dir string) []string { return []string{"DATA_DIR=" + dir} }

// env is the daemon's environment over dir with u's origins, plus vars.
func (u *upstream) env(dir string, vars ...string) []string {
	return append(append(cliEnv(dir),
		"SEADEX_SCOUT_TEST_SEADEX_URL="+u.SeaDex.URL(),
		"SEADEX_SCOUT_TEST_ANILIST_URL="+u.AniList.URL(),
		"SEADEX_SCOUT_TEST_ANIMAP_URL="+u.Animap.URL(),
		"SEADEX_SCOUT_TEST_ANIMAP_CA="+u.ca,
	), vars...)
}

// sonarrEnv gives a new store Sonarr's fake, turned on, with its key.
func (u *upstream) sonarrEnv() []string {
	return []string{
		`SEADEX_SCOUT_TEST_CONNECTIONS={"sonarr": {"enabled": true, "url": "` + u.Sonarr.URL() + `"}}`,
		testSecret(settings.SecretSonarrAPIKey, sonarrKey),
	}
}

// testSecret gives a new store the secret name with value.
func testSecret(name settings.SecretName, value string) string {
	return `SEADEX_SCOUT_TEST_SECRETS={"` + string(name) + `": "` + value + `"}`
}

// logRecord is one JSON log line.
type logRecord map[string]any

func (r logRecord) msg() string   { s, _ := r["msg"].(string); return s }
func (r logRecord) level() string { s, _ := r["level"].(string); return s }

// str is attribute key's value as text, "" when absent.
func (r logRecord) str(key string) string {
	switch v := r[key].(type) {
	case nil:
		return ""
	case string:
		return v
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

// strs is attribute key's value as a list of strings.
func (r logRecord) strs(key string) []string {
	raw, _ := r[key].([]any)
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		s, _ := v.(string)
		out = append(out, s)
	}
	return out
}

func parseLines(out string) []logRecord {
	var recs []logRecord
	for line := range strings.Lines(out) {
		var r logRecord
		if json.Unmarshal([]byte(line), &r) == nil {
			recs = append(recs, r)
		}
	}
	return recs
}

func withMsg(msg string) func(logRecord) bool {
	return func(r logRecord) bool { return r.msg() == msg }
}

// logLines collects a process's output as it arrives.
type logLines struct {
	more   chan struct{} // closed and replaced at each line, closed at the end
	recs   []logRecord
	raw    strings.Builder
	mu     sync.Mutex
	closed bool
}

func newLogLines() *logLines { return &logLines{more: make(chan struct{})} }

func (l *logLines) read(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		var rec logRecord
		ok := json.Unmarshal(sc.Bytes(), &rec) == nil
		l.mu.Lock()
		l.raw.Write(sc.Bytes())
		l.raw.WriteByte('\n')
		if ok {
			l.recs = append(l.recs, rec)
		}
		close(l.more)
		l.more = make(chan struct{})
		l.mu.Unlock()
	}
	_, _ = io.Copy(io.Discard, r)
	l.mu.Lock()
	l.closed = true
	close(l.more)
	l.mu.Unlock()
}

func (l *logLines) output() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.raw.String()
}

// all is every record match accepts so far.
func (l *logLines) all(match func(logRecord) bool) []logRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []logRecord
	for _, r := range l.recs {
		if match(r) {
			out = append(out, r)
		}
	}
	return out
}

// wait returns the n-th record (from 1) match accepts, waiting for it.
func (l *logLines) wait(t *testing.T, what string, n int, match func(logRecord) bool) logRecord {
	t.Helper()
	deadline := time.NewTimer(waitTimeout)
	defer deadline.Stop()
	seen, i := 0, 0
	for {
		l.mu.Lock()
		for ; i < len(l.recs); i++ {
			if match(l.recs[i]) {
				if seen++; seen == n {
					r := l.recs[i]
					l.mu.Unlock()
					return r
				}
			}
		}
		more, closed := l.more, l.closed
		l.mu.Unlock()
		if closed {
			t.Fatalf("the process's output ended before %s; output:\n%s", what, l.output())
		}
		select {
		case <-more:
		case <-deadline.C:
			t.Fatalf("no %s within %s; output:\n%s", what, waitTimeout, l.output())
		}
	}
}

// daemon is a running seadex-scout daemon.
type daemon struct {
	cmd     *exec.Cmd
	logs    *logLines
	exited  chan struct{}
	exitErr error
	// addr is the HTTPS port's address, plain the plain one's and ops the ops
	// listener's.
	addr, plain, ops string
}

// startDaemon starts the daemon with env on three free loopback ports and
// waits until it has started and its listeners are bound. The test's cleanup kills
// a daemon the test did not stop.
func startDaemon(t *testing.T, env []string) *daemon {
	t.Helper()
	return startDaemonAt(t, env, freeAddr(t))
}

// startDaemonAt is startDaemon with its HTTPS port on addr.
func startDaemonAt(t *testing.T, env []string, addr string) *daemon {
	t.Helper()
	d := startProgram(t, env, addr)
	d.logs.wait(t, "line of the open ports", 1, withMsg("httpserver.ports.opened"))
	d.logs.wait(t, "line of the settings", 1, withMsg("settings.values.loaded"))
	return d
}

// startProgram starts the daemon as startDaemonAt does and waits for nothing.
func startProgram(t *testing.T, env []string, addr string) *daemon {
	t.Helper()
	d := &daemon{logs: newLogLines(), exited: make(chan struct{}), addr: addr, plain: freeAddr(t), ops: freeAddr(t)}
	// freeAddr closes its listener, so the kernel may hand back a port of these.
	for d.plain == addr || d.ops == addr || d.ops == d.plain {
		d.plain, d.ops = freeAddr(t), freeAddr(t)
	}
	d.cmd = exec.Command(binary)
	d.cmd.Env = append(env, "LISTEN_ADDR="+d.addr, "PLAIN_LISTEN_ADDR="+d.plain, "OPS_LISTEN_ADDR="+d.ops)
	pr, pw := io.Pipe()
	d.cmd.Stdout, d.cmd.Stderr = pw, pw
	go d.logs.read(pr)
	if err := d.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		d.exitErr = d.cmd.Wait()
		_ = pw.Close()
		close(d.exited)
	}()
	t.Cleanup(func() {
		select {
		case <-d.exited:
		default:
			_ = d.cmd.Process.Kill()
			<-d.exited
		}
	})
	return d
}

func (d *daemon) running() bool {
	select {
	case <-d.exited:
		return false
	default:
		return true
	}
}

// stop stops the daemon as `docker stop` does and fails unless it exits 0.
func (d *daemon) stop(t *testing.T) {
	t.Helper()
	_ = d.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-d.exited:
	case <-time.After(waitTimeout):
		t.Fatalf("the daemon did not exit within %s of SIGTERM; output:\n%s", waitTimeout, d.logs.output())
	}
	if d.exitErr != nil {
		t.Fatalf("the daemon exited with %v; output:\n%s", d.exitErr, d.logs.output())
	}
}

// waitPass waits for the n-th scan.pass.finished line of kind.
func (d *daemon) waitPass(t *testing.T, kind passes.Kind, n int) logRecord {
	t.Helper()
	return d.logs.wait(t, fmt.Sprintf("pass finished line %d of a %s pass", n, kind), n, func(r logRecord) bool {
		return r.msg() == "scan.pass.finished" && r.str("kind") == string(kind)
	})
}

// plainGet answers GET path's status and body on the plain port, with header
// added.
func (d *daemon) plainGet(t *testing.T, path string, header http.Header) (int, []byte) {
	t.Helper()
	return getAt(t, d.plain, path, header)
}

// getOps answers GET path's status and body on the ops listener.
func (d *daemon) getOps(t *testing.T, path string) (int, []byte) {
	t.Helper()
	return getAt(t, d.ops, path, nil)
}

func getAt(t *testing.T, addr, path string, header http.Header) (int, []byte) {
	t.Helper()
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	maps.Copy(req.Header, header)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	return resp.StatusCode, body
}

// waitHealthy polls the ops /healthz until it answers 200, failing after 15
// seconds: the health owner sets its first verdict after Ready within one of
// its 5-second ticks.
func (d *daemon) waitHealthy(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		code, body := d.getOps(t, "/healthz")
		if code == http.StatusOK {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("GET /healthz = %d %s 15 seconds after the start, want 200", code, body)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

// run runs bin with env and args, as cred when it is set, and answers its
// exit code and combined output.
func run(t *testing.T, bin string, env []string, cred *syscall.Credential, args ...string) (int, string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), bin, args...)
	cmd.Env = env
	if cred != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: cred}
	}
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0, string(out)
	case errors.As(err, &exitErr):
		return exitErr.ExitCode(), string(out)
	}
	t.Fatalf("%s %q: %v", bin, args, err)
	return 0, ""
}

// storeState mirrors the tagged binary's test-state answer: what the
// store holds of the settings, the overrides and the runs.
type storeState struct {
	Connections settings.Connections
	Checks      settings.Checks
	Filters     settings.Filters
	Indexer     settings.Indexer
	Overrides   []overrides.Override
	Runs        []storedRun
}

type storedRun struct {
	Kind    passes.Kind
	Trigger passes.Source
	Result  passes.Result
}

// readState reads the stopped daemon's store in dir.
func readState(t *testing.T, dir string) storeState {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binary, "test-state")
	cmd.Env = cliEnv(dir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("test-state: %v\n%s", err, stderr.String())
	}
	var s storeState
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		t.Fatalf("test-state answer: %v\n%s", err, out)
	}
	return s
}

// fileState is what a command must leave unchanged of one path.
type fileState struct {
	modTime time.Time
	size    int64
	mode    fs.FileMode
}

func treeState(t *testing.T, root string) map[string]fileState {
	t.Helper()
	out := map[string]fileState{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		out[path] = fileState{modTime: fi.ModTime(), size: fi.Size(), mode: fi.Mode()}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return out
}
