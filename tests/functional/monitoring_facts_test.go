//go:build functional

package functional

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/fakeup"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// sample is one /metrics sample.
type sample struct {
	labels map[string]string
	name   string
	value  float64
}

// parseMetrics reads the text exposition format's samples.
func parseMetrics(t *testing.T, body string) []sample {
	t.Helper()
	var out []sample
	for line := range strings.Lines(body) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		s := sample{labels: map[string]string{}}
		rest := line
		if i := strings.IndexAny(rest, "{ "); i >= 0 && rest[i] == '{' {
			s.name = rest[:i]
			var ok bool
			if rest, ok = parseLabels(rest[i+1:], s.labels); !ok {
				t.Fatalf("unparsable labels in %q", line)
			}
		} else if i >= 0 {
			s.name, rest = rest[:i], rest[i:]
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			t.Fatalf("no value in %q", line)
		}
		v, err := strconv.ParseFloat(fields[0], 64)
		if err != nil {
			t.Fatalf("value of %q: %v", line, err)
		}
		s.value = v
		out = append(out, s)
	}
	return out
}

// parseLabels reads `k="v",...}` into into and answers what follows the
// closing brace.
func parseLabels(s string, into map[string]string) (string, bool) {
	for {
		s = strings.TrimLeft(s, ", ")
		if strings.HasPrefix(s, "}") {
			return s[1:], true
		}
		eq := strings.Index(s, `="`)
		if eq < 0 {
			return "", false
		}
		key := s[:eq]
		s = s[eq+2:]
		var v strings.Builder
		for {
			if s == "" {
				return "", false
			}
			c := s[0]
			s = s[1:]
			if c == '"' {
				break
			}
			if c == '\\' && s != "" {
				switch s[0] {
				case 'n':
					v.WriteByte('\n')
				default:
					v.WriteByte(s[0])
				}
				s = s[1:]
				continue
			}
			v.WriteByte(c)
		}
		into[key] = v.String()
	}
}

// metrics scrapes d's /metrics.
func (d *daemon) metrics(t *testing.T) []sample {
	t.Helper()
	code, body := d.getOps(t, "/metrics")
	if code != http.StatusOK {
		t.Fatalf("GET /metrics = %d, want 200:\n%s", code, body)
	}
	return parseMetrics(t, string(body))
}

// series answers the samples of name whose labels include want.
func series(samples []sample, name string, want map[string]string) []sample {
	var out []sample
	for _, s := range samples {
		if s.name != name {
			continue
		}
		match := true
		for k, v := range want {
			if s.labels[k] != v {
				match = false
				break
			}
		}
		if match {
			out = append(out, s)
		}
	}
	return out
}

// value is the one sample of name with labels want.
func value(t *testing.T, samples []sample, name string, want map[string]string) float64 {
	t.Helper()
	got := series(samples, name, want)
	if len(got) != 1 {
		t.Fatalf("%s%v: %d samples, want 1", name, want, len(got))
	}
	return got[0].value
}

// metricsSettle bounds the wait for problem_active after the commit that
// moves it: the series is re-read from the store after each commit, off the
// writer's path.
const metricsSettle = 10 * time.Second

// waitValue waits until name with labels want reads v.
func (d *daemon) waitValue(t *testing.T, name string, want map[string]string, v float64) {
	t.Helper()
	deadline := time.Now().Add(metricsSettle)
	for {
		got := series(d.metrics(t), name, want)
		if len(got) == 1 && got[0].value == v {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s%v = %+v after %s, want one sample at %v", name, want, got, metricsSettle, v)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func unixTime(v float64) time.Time { return time.Unix(0, int64(v*float64(time.Second))) }

// pollFull runs `seadex-scout poll --full` against d and fails unless it
// exits 0.
func pollFull(t *testing.T, dir string) {
	t.Helper()
	if code, out := run(t, binary, cliEnv(dir), nil, "poll", "--full"); code != 0 {
		t.Fatalf("poll --full: exit %d, want 0; output:\n%s", code, out)
	}
}

// TestMonitoringFacts holds one case per monitoring fact read from /metrics,
// /healthz or the log, named after the fact. The facts read
// over the gated /api/v1/ routes are the root package's TestMonitoringFacts.
func TestMonitoringFacts(t *testing.T) {
	u := startUpstream(t)
	dir := t.TempDir()
	started := time.Now()
	d := startDaemon(t, u.env(dir, u.sonarrEnv()...))
	d.waitPass(t, passes.KindFull, 1)
	booted := time.Now()
	d.waitHealthy(t)

	t.Run("the deadline the last check sets", func(t *testing.T) {
		at := unixTime(value(t, d.metrics(t), "seadex_scout_scan_deadline_timestamp_seconds", nil))
		if at.Before(started.Add(3 * time.Hour)) {
			t.Errorf("scan deadline = %v, want at least 3 hours after the start at %v", at, started)
		}
	})

	t.Run("the last full check's time", func(t *testing.T) {
		at := unixTime(value(t, d.metrics(t), "seadex_scout_last_full_check_timestamp_seconds", nil))
		if at.Before(started.Truncate(time.Second)) || at.After(booted) {
			t.Errorf("last full check = %v, want between the start %v and the first pass's end %v", at, started, booted)
		}
	})

	t.Run("the store is open and has no write series", func(t *testing.T) {
		m := d.metrics(t)
		if v := value(t, m, "seadex_scout_store_open", nil); v != 1 {
			t.Errorf("store_open = %v, want 1", v)
		}
		for _, s := range m {
			if strings.HasPrefix(s.name, "seadex_scout_store_") && s.name != "seadex_scout_store_open" {
				t.Errorf("/metrics serves %s: %v", s.name, s)
			}
		}
	})

	t.Run("a failed library read: its problem, its error line and a healthy container", func(t *testing.T) {
		walkFailed := map[string]string{"class": "fault", "condition": "walk_failed", "arr": "sonarr"}
		d.waitValue(t, "seadex_scout_problem_active", walkFailed, 0)
		if err := u.Sonarr.Set(fakeup.SonarrState{APIKey: sonarrKey, Status: http.StatusInternalServerError}); err != nil {
			t.Fatal(err)
		}
		walkStarted := func(r logRecord) bool { return r.msg() == "problem started" && r.str("fault") == "walk_failed" }
		errorsBefore, startedBefore := len(d.logs.all(func(r logRecord) bool { return r.level() == "ERROR" })), len(d.logs.all(walkStarted))
		pollFull(t, dir)
		d.waitValue(t, "seadex_scout_problem_active", walkFailed, 1)
		d.logs.wait(t, "the walk's problem started", startedBefore+1, walkStarted)
		errorLines := d.logs.all(func(r logRecord) bool { return r.level() == "ERROR" })[errorsBefore:]
		if len(errorLines) != 1 || errorLines[0].msg() != "problem started" || errorLines[0].str("fault") != "walk_failed" || errorLines[0].str("arr") != "sonarr" {
			t.Errorf("ERROR lines = %v, want one problem started with fault walk_failed for sonarr; output:\n%s", errorLines, d.logs.output())
		}
		if code, body := d.getOps(t, "/healthz"); code != http.StatusOK {
			t.Errorf("GET /healthz during a failed library read = %d, want 200:\n%s", code, body)
		}

		u.serveLibrary(t)
		pollFull(t, dir)
		d.waitValue(t, "seadex_scout_problem_active", walkFailed, 0)
	})

	t.Run("an upstream outage, quiet while Degraded, paged once Failing", func(t *testing.T) {
		outage := map[string]string{"class": "upstream", "condition": "seadex-catalogue-fetch-failing"}
		if err := u.SeaDex.Set(fakeup.SeaDexState{Status: http.StatusInternalServerError}); err != nil {
			t.Fatal(err)
		}
		defer u.serveLibrary(t)
		pollFull(t, dir)
		if v := value(t, d.metrics(t), "seadex_scout_problem_active", outage); v != 0 {
			t.Errorf("after one failed catalogue fetch, problem_active%v = %v, want 0 while Degraded", outage, v)
		}
		pollFull(t, dir)
		d.waitValue(t, "seadex_scout_problem_active", outage, 1)
		if code, body := d.getOps(t, "/healthz"); code != http.StatusOK {
			t.Errorf("GET /healthz during an upstream outage = %d, want 200:\n%s", code, body)
		}
	})

	t.Run("the degraded checks with their reasons", func(t *testing.T) {
		degraded := d.logs.all(func(r logRecord) bool {
			return r.msg() == "pass finished" && r.str("kind") == string(passes.KindFull) && r.str("outcome") == string(passes.ResultDegraded)
		})
		if len(degraded) < 2 {
			t.Fatalf("degraded full checks logged = %d, want at least the outage's 2", len(degraded))
		}
		for _, r := range degraded {
			if len(r.strs("reasons")) == 0 {
				t.Errorf("degraded pass finished line names no reason: %v", r)
			}
		}
	})

	// Last: the refused key then waits 5 minutes, and the cases above need
	// Sonarr's walks sent. A walk's first call is arrapi's detection probe,
	// whose answer is never attributed, so a walk's 401 makes the key wait; the
	// attributed 401 that turns it off at once is the root package's watch case.
	t.Run("a key refused at a walk waits, unpaged, and the next walk sends nothing", func(t *testing.T) {
		rejected := map[string]string{"class": "fault", "condition": "secret_rejected", "secret": string(settings.SecretSonarrAPIKey)}
		d.waitValue(t, "seadex_scout_problem_active", rejected, 0)
		if err := u.Sonarr.Set(fakeup.SonarrState{APIKey: "rotated-key"}); err != nil {
			t.Fatal(err)
		}
		walkFailed := func(class string) func(logRecord) bool {
			return func(r logRecord) bool {
				return r.msg() == "library walk failed; that arr's library stays as last read" && r.str("arr") == "sonarr" && r.str("class") == class
			}
		}
		refusedBefore, notSentBefore := len(d.logs.all(walkFailed("arr_unauthorized"))), len(d.logs.all(walkFailed("arr_not_sent")))
		pollFull(t, dir)
		d.logs.wait(t, "the walk's refused key", refusedBefore+1, walkFailed("arr_unauthorized"))

		pollFull(t, dir)
		r := d.logs.wait(t, "the next walk, not sent", notSentBefore+1, walkFailed("arr_not_sent"))
		if got := r.str("reason"); got != "upstream_credential_wait" {
			t.Errorf("the next walk's reason = %q, want upstream_credential_wait: %v", got, r)
		}
		if got := len(d.logs.all(walkFailed("arr_unauthorized"))); got != refusedBefore+1 {
			t.Errorf("walks refused by Sonarr = %d, want %d: the waiting key was sent again", got, refusedBefore+1)
		}
		if v := value(t, d.metrics(t), "seadex_scout_problem_active", rejected); v != 0 {
			t.Errorf("problem_active%v = %v while the key waits, want 0", rejected, v)
		}
		for _, s := range series(d.metrics(t), "seadex_scout_problem_active", map[string]string{"secret": sonarrKey}) {
			t.Errorf("a problem series carries the key's value: %v", s.labels)
		}
		if strings.Contains(d.logs.output(), sonarrKey) {
			t.Errorf("the Sonarr key's value reached the log:\n%s", d.logs.output())
		}
	})

	d.stop(t)
}
