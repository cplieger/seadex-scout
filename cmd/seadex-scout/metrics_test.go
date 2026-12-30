package main

import (
	"bytes"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// metricSample is one line of the Prometheus text exposition.
type metricSample struct {
	labels map[string]string
	name   string
	value  float64
}

// metricsPage is a parsed /metrics answer.
type metricsPage []metricSample

// parseMetrics parses body's sample lines, skipping comments.
func parseMetrics(t harnessT, body string) metricsPage {
	t.Helper()
	var out metricsPage
	for line := range strings.Lines(body) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		sp := strings.LastIndexByte(line, ' ')
		if sp < 0 {
			t.Fatalf("metrics line %q has no value", line)
		}
		v, err := strconv.ParseFloat(line[sp+1:], 64)
		if err != nil {
			t.Fatalf("metrics line %q: %v", line, err)
		}
		s := metricSample{name: line[:sp], value: v, labels: map[string]string{}}
		if i := strings.IndexByte(s.name, '{'); i >= 0 {
			s.labels = parseLabels(t, s.name[i+1:len(s.name)-1])
			s.name = s.name[:i]
		}
		out = append(out, s)
	}
	return out
}

// parseLabels parses `a="x",b="y"`, unescaping \\, \" and \n.
func parseLabels(t harnessT, text string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for text != "" {
		eq := strings.Index(text, `="`)
		if eq < 0 {
			t.Fatalf("label text %q has no value", text)
		}
		name := text[:eq]
		var val strings.Builder
		i := eq + 2
		for ; i < len(text) && text[i] != '"'; i++ {
			if text[i] == '\\' && i+1 < len(text) {
				i++
				if text[i] == 'n' {
					val.WriteByte('\n')
					continue
				}
			}
			val.WriteByte(text[i])
		}
		out[name] = val.String()
		text = strings.TrimPrefix(text[min(i+1, len(text)):], ",")
	}
	return out
}

// value is the sample of name whose labels hold want, false with none.
func (pg metricsPage) value(name string, want map[string]string) (float64, bool) {
	for _, s := range pg {
		if s.name != name {
			continue
		}
		match := true
		for k, w := range want {
			if s.labels[k] != w {
				match = false
			}
		}
		if match {
			return s.value, true
		}
	}
	return 0, false
}

// want fails t unless the sample of name with labels is v.
func (pg metricsPage) want(t harnessT, what, name string, labels map[string]string, v float64) {
	t.Helper()
	got, ok := pg.value(name, labels)
	if !ok || got != v {
		t.Errorf("%s: %s%v = %v (present %t), want %v", what, name, labels, got, ok, v)
	}
}

const seriesRelease = "seadex_scout_release_finding"

// releaseFindings are the page's release finding samples by "arr/al_id".
func (pg metricsPage) releaseFindings() map[string]metricSample {
	out := map[string]metricSample{}
	for _, s := range pg {
		if s.name == seriesRelease {
			out[s.labels["arr"]+"/"+s.labels["al_id"]] = s
		}
	}
	return out
}

// scrapeHandler is h's answer to GET /metrics by IP literal, with no
// credential.
func scrapeHandler(t harnessT, h http.Handler) metricsPage {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://192.0.2.10:8119/metrics", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d %s, want 200", w.Code, w.Body.String())
	}
	return parseMetrics(t, w.Body.String())
}

// scrape is the composed ops listener's /metrics.
func (p *passHarness) scrape(t harnessT) metricsPage {
	t.Helper()
	return scrapeHandler(t, p.c.server.OpsHandler())
}

const (
	seriesCondition = "seadex_scout_condition"
	seriesInfo      = "seadex_scout_info"
	seriesBuild     = "seadex_scout_build_info"
	seriesDeadline  = "seadex_scout_scan_deadline_timestamp_seconds"
	seriesFullCheck = "seadex_scout_last_full_check_timestamp_seconds"
	seriesStoreOpen = "seadex_scout_store_open"
)

func unixSeconds(t time.Time) float64 {
	return float64(t.Unix()) + float64(t.Nanosecond())/1e9
}

func TestMetricsOnTheOpsListener(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	pg := p.scrape(t)
	pg.want(t, "a new store", seriesStoreOpen, nil, 1)
	for _, family := range []string{"go_goroutines", "process_start_time_seconds"} {
		if _, ok := pg.value(family, nil); !ok {
			t.Errorf("/metrics has no %s family", family)
		}
	}
	for _, s := range pg {
		if strings.HasPrefix(s.name, "seadex_scout_store_") && s.name != seriesStoreOpen {
			t.Errorf("/metrics serves %s; the store's one series is %s", s.name, seriesStoreOpen)
		}
	}
	pg.want(t, "before the first scrape", seriesCondition, map[string]string{"code": "store_damaged"}, 0)
	pg.want(t, "before the first scrape", seriesCondition, map[string]string{"code": "walk_failed", "id": "sonarr"}, 0)
	pg.want(t, "before the first scrape", seriesCondition, map[string]string{"code": "library-walk-empty", "id": "radarr"}, 0)
	for _, n := range settings.SecretNames() {
		pg.want(t, "before the first scrape", seriesCondition, map[string]string{"code": "secret_rejected", "id": string(n)}, 0)
	}
	for _, s := range pg {
		for _, v := range []string{harnessKeys.sonarrKey, harnessKeys.radarrKey} {
			if s.name == seriesCondition && s.labels["id"] == v {
				t.Errorf("a condition series carries a secret's value: %+v", s)
			}
		}
	}
	pg.want(t, "a new store", seriesInfo, map[string]string{"public_url": ""}, 1)
	pg.want(t, "a new store", seriesBuild, map[string]string{"version": p.deps.open.Build}, 1)
	pg.want(t, "a new store", seriesFullCheck, nil, 0)
	if v, ok := pg.value(seriesDeadline, nil); !ok || v != unixSeconds(p.c.ex.Deadline(p.c.cadence)) {
		t.Errorf("%s = %v (present %t), want the executor's deadline %v", seriesDeadline, v, ok, p.c.ex.Deadline(p.c.cadence))
	}
}

// TestMetricsFollowThePasses runs full checks through an executor: the
// clocks follow the runs_latest each finish leaves, and a walk that fails
// sets its arr's fault series at the first scrape after the commit that
// stored it.
func TestMetricsFollowThePasses(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := libraryFixture{entries: map[int]int64{1: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}}}
	f.serve(t, up, p.clock.now())
	cadence := passes.NewCadenceSource(passes.Scheduled(time.Hour), time.Time{})

	run := p.runExecutedOn(t, cadence, passes.KindFull)
	l := p.latest(t)
	if !l.CompletedFull.Equal(run.At) {
		t.Fatalf("the last completed full check ended %v, want %v", l.CompletedFull, run.At)
	}
	pg := p.scrape(t)
	pg.want(t, "after a full check", seriesFullCheck, nil, unixSeconds(l.CompletedFull))
	pg.want(t, "after a full check", seriesDeadline, nil, unixSeconds(p.c.ex.DeadlineAt(&l, cadence)))
	walk := map[string]string{"code": "walk_failed", "id": "sonarr"}
	pg.want(t, "after a good walk", seriesCondition, walk, 0)

	up.failLists(0, http.StatusServiceUnavailable, 0)
	p.clock.advance(time.Hour)
	p.runExecutedOn(t, cadence, passes.KindFull)
	pg = p.scrape(t)
	pg.want(t, "after a failed walk", seriesCondition, walk, 1)
	pg.want(t, "while sonarr fails", seriesCondition, map[string]string{"code": "walk_failed", "id": "radarr"}, 0)

	up.failLists(0, 0, 0)
	p.clock.advance(time.Hour)
	p.runExecutedOn(t, cadence, passes.KindFull)
	p.scrape(t).want(t, "after a good walk again", seriesCondition, walk, 0)
}

// TestMetricsFollowTheWatchKey: an attributed 401 at an arr watch tick turns
// the Sonarr key's series to 1, the ticks after it send nothing and keep it
// at 1 although Sonarr would accept the key again, a restart with the same
// key shows it off before any call, and a restart with a new key turns it
// to 0.
func TestMetricsFollowTheWatchKey(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	up.setReads(fakeSonarr, nil)
	up.setReads(fakeRadarr, nil)
	rejected := map[string]string{"code": "secret_rejected", "id": string(settings.SecretSonarrAPIKey)}
	tick := func(t *testing.T) {
		t.Helper()
		p.clock.advance(arrwatch.Interval)
		p.watchRound(t)
	}

	tick(t)
	p.scrape(t).want(t, "after a tick Sonarr answered", seriesCondition, rejected, 0)

	up.rotateSonarrKey("test-key-2")
	tick(t)
	p.scrape(t).want(t, "after a tick Sonarr refused with a 401", seriesCondition, rejected, 1)

	up.rotateSonarrKey("")
	before := up.fakeCalls(fakeSonarr)
	tick(t)
	tick(t)
	p.scrape(t).want(t, "after the ticks that sent nothing", seriesCondition, rejected, 1)
	if got := up.fakeCalls(fakeSonarr) - before; got != 0 {
		t.Errorf("the ticks after the key was turned off sent %d requests to Sonarr, want 0", got)
	}

	before = up.fakeCalls(fakeSonarr)
	p.reopen(t, harnessOptions{})
	p.scrape(t).want(t, "after a restart with the same key, before any tick", seriesCondition, rejected, 1)
	p.failingIn(t, p.ownerSession(t, time.Now()), "credentials", "credential_disabled")
	if got := up.fakeCalls(fakeSonarr) - before; got != 0 {
		t.Errorf("the restart with the key turned off sent %d requests to Sonarr, want 0", got)
	}

	keys := harnessKeys
	keys.sonarrKey = "test-key-2"
	up.rotateSonarrKey("test-key-2")
	p.reopen(t, harnessOptions{keys: &keys})
	tick(t)
	p.scrape(t).want(t, "after a restart with a new key", seriesCondition, rejected, 0)
}

// TestHealthReadsTheGates: a 429 at a watch tick holds Sonarr's gate, and
// the health reads show the hold with its end on Sonarr's walk and watch
// components; AniList's gate reports no budget before its first answer.
func TestHealthReadsTheGates(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	up.setReads(fakeSonarr, nil)
	up.setReads(fakeRadarr, nil)
	up.limitSonarr(120)
	sent := time.Now()
	p.clock.advance(arrwatch.Interval)
	p.watchRound(t)

	for _, id := range []string{"arr:sonarr", "arr_watch:sonarr"} {
		var d wire.HealthDetail
		p.readAPI(t, owner, "/api/health/"+id, &d)
		c := d.Component
		if c.Gate == nil || c.Gate.Health != wire.GateDegraded || c.Gate.Code != wire.GateSlowed || c.Gate.Until == nil {
			t.Fatalf("%s = %+v, want its gate slowed with an end", id, c)
		}
		if d := c.Gate.Until.Sub(sent); d < 110*time.Second || d > 130*time.Second {
			t.Errorf("%s's gate holds until %v after the tick, want about 120 s", id, d)
		}
	}
	var al wire.HealthDetail
	p.readAPI(t, owner, "/api/health/anilist", &al)
	if g := al.Component.Gate; g == nil || g.Pool == nil || g.Pool.Reported {
		t.Errorf("anilist's gate = %+v, want a pool not reported yet", g)
	}
}

// A stored Sonarr URL callgate refuses as a destination leaves the gates
// built, and fails Sonarr's connection with destination_refused; its watch
// and Radarr keep their own verdicts.
func TestARefusedURLFailsItsConnection(t *testing.T) {
	t.Parallel()
	gs := testGates(t, &settings.Connections{
		Sonarr: settings.ArrConnection{Enabled: true, URL: "http://user:secret@sonarr.test/"},
		Radarr: settings.ArrConnection{Enabled: true, URL: "http://radarr.test/"},
	})
	reads := (&gateReader{gates: gs, bound: func(settings.SecretName) masked.Secret { return masked.Secret{} }, idle: func(settings.SecretName) bool { return false }, live: func() *indexer.UpstreamConfig { return &indexer.UpstreamConfig{} }}).states()
	ok := healthstate.Verdict{State: healthstate.OK}
	for id, want := range map[string]healthstate.Verdict{
		"arr:sonarr":       {State: healthstate.Failing, Reason: "destination_refused"},
		"arr_watch:sonarr": ok,
		"arr:radarr":       ok,
	} {
		if got := reads.Judge(id, ok); got != want {
			t.Errorf("Judge(%s) = %+v, want %+v", id, got, want)
		}
	}
}

func TestHoldStateMetrics(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	marks := healthmark.New()
	t.Cleanup(marks.Close)
	garbageStore(t, dir)
	d := storeDeps(t, dir, marks)
	c, oerr, err := compose(t.Context(), &d)
	if err != nil || oerr == nil {
		t.Fatalf("compose over a garbage file = %+v, %v; want the hold state", c, err)
	}
	srv := heldServer(t, &d, oerr)
	pg := scrapeHandler(t, srv.OpsHandler())
	pg.want(t, "the hold state", seriesStoreOpen, nil, 0)
	names := map[string]bool{}
	for _, s := range pg {
		names[s.name] = true
	}
	for name := range maps.Keys(names) {
		if strings.HasPrefix(name, "seadex_scout_") && name != seriesStoreOpen && name != seriesBuild {
			t.Errorf("the hold state serves %s, want only %s and %s", name, seriesStoreOpen, seriesBuild)
		}
	}
	if !names["process_start_time_seconds"] {
		t.Error("the hold state serves no process family")
	}
}

func TestHoldStateAdmitsAnAllowedHost(t *testing.T) {
	dir := t.TempDir()
	marks := healthmark.New()
	t.Cleanup(marks.Close)
	garbageStore(t, dir)
	d := storeDeps(t, dir, marks)
	d.listen.hosts = []string{"seadex-scout"}
	d.listen.addr, d.listen.ops = freeAddrPair(t)
	d.listen.plain = "127.0.0.1:0"
	_, oerr, err := compose(t.Context(), &d)
	if err != nil || oerr == nil {
		t.Fatalf("compose over a garbage file = %v, %v; want the hold state", oerr, err)
	}
	srv := heldServer(t, &d, oerr)
	ls, err := srv.Listen(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(startListener(t.Context(), ls))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+ls.OpsAddr().String()+"/metrics", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "seadex-scout:8119"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics on the ops listener with Host seadex-scout:8119 = %d %s, want 200", resp.StatusCode, body)
	}
	parseMetrics(t, string(body)).want(t, "the hold state", seriesStoreOpen, nil, 0)
}

const (
	seriesHTTPRequests = "seadex_scout_http_requests_total"
	seriesHTTPDuration = "seadex_scout_http_request_duration_seconds_count"
)

// TestHTTPTrafficMetrics: every request the product listener answers
// counts under its method, route and status, a refused one included, and
// docs/monitoring.md names every seadex_scout family the page serves.
func TestHTTPTrafficMetrics(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	if w := p.gated(t, owner, http.MethodGet, "/api/library", nil, nil); w.Code != http.StatusOK {
		t.Fatalf("GET /api/library = %d %s, want 200", w.Code, w.Body)
	}
	served := map[string]string{"method": "GET", "route": "/api/library", "code": "200", "refusal": ""}
	p.scrape(t).want(t, "a served read", seriesHTTPRequests, served, 1)
	if w := p.gated(t, owner, http.MethodGet, "/api/auth/state", nil, nil); w.Code != http.StatusOK {
		t.Fatalf("GET /api/auth/state = %d %s, want 200", w.Code, w.Body)
	}
	authRoute := map[string]string{"method": "GET", "route": "/api/auth/state", "code": "200", "refusal": ""}
	p.scrape(t).want(t, "an access route under its own template", seriesHTTPRequests, authRoute, 1)
	if w := p.gated(t, owner, http.MethodPost, "/api/settings/log/check", []byte(`{"value":{"level":"debug"}}`), http.Header{"Sec-Fetch-Site": {"cross-site"}}); w.Code != http.StatusForbidden {
		t.Fatalf("a cross-site write = %d %s, want 403", w.Code, w.Body)
	}
	pg := p.scrape(t)
	// Refused at the door, before a route is looked for.
	refused := map[string]string{"method": "POST", "route": "unmatched", "code": "403", "refusal": "cross_origin_refused"}
	pg.want(t, "a refused cross-site write", seriesHTTPRequests, refused, 1)
	if w := p.gated(t, owner, http.MethodGet, "/api/no-such-row", nil, nil); w.Code != http.StatusNotFound {
		t.Fatalf("GET /api/no-such-row = %d %s, want 404", w.Code, w.Body)
	}
	pg = p.scrape(t)
	unmatched := map[string]string{"method": "GET", "route": "unmatched", "code": "404", "refusal": ""}
	pg.want(t, "a path no row matches", seriesHTTPRequests, unmatched, 1)
	if w := p.gated(t, owner, http.MethodGet, "//api/library", nil, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("GET //api/library = %d %s, want 400", w.Code, w.Body)
	}
	pg = p.scrape(t)
	nonCanonical := map[string]string{"method": "GET", "route": "unmatched", "code": "400", "refusal": "non_canonical_path"}
	pg.want(t, "a non-canonical path", seriesHTTPRequests, nonCanonical, 1)
	for _, labels := range []map[string]string{served, refused, unmatched, nonCanonical} {
		if _, ok := pg.value(seriesHTTPDuration, map[string]string{"method": labels["method"], "route": labels["route"]}); !ok {
			t.Errorf("%s has no sample for %v", seriesHTTPDuration, labels)
		}
	}
	doc, err := os.ReadFile(filepath.Join(repoRoot, "docs", "monitoring.md"))
	if err != nil {
		t.Fatal(err)
	}
	missing := map[string]bool{}
	for _, s := range pg {
		family := s.name
		for _, suffix := range []string{"_bucket", "_sum", "_count"} {
			if trimmed, ok := strings.CutSuffix(family, suffix); ok && !bytes.Contains(doc, []byte(family)) {
				family = trimmed
			}
		}
		if strings.HasPrefix(family, "seadex_scout_") && !bytes.Contains(doc, []byte(family)) && !missing[family] {
			missing[family] = true
			t.Errorf("docs/monitoring.md does not name %s", family)
		}
	}
}
