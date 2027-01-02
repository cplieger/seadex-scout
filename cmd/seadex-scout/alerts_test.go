package main

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/apptest/alertrules"
	"go.yaml.in/yaml/v3"
)

// shippedAlerts holds every alert name a released rule file has carried:
// "" for one still in alerts/promql.yaml, else the alert now covering its
// condition or "removed: <why>". Deleting or renaming a rule fails the test
// until its entry here records the decision.
var shippedAlerts = map[string]string{
	"SeadexScoutDown":                "",
	"SeadexScoutFault":               "",
	"SeadexScoutArrUnavailable":      "",
	"SeadexScoutStoreFault":          "",
	"SeadexScoutBackupFailed":        "",
	"SeadexScoutUpstreamUnavailable": "",
	"SeadexScoutLibraryDegraded":     "",
	"SeadexScoutFeedNotRead":         "",
	"SeadexScoutScanStalled":         "",
	"SeadexScoutReconcileStalled":    "",
	"SeadexScoutStoreUnavailable":    "",
	"SeadexScoutBetterReleaseFound":  "",
	"SeadexScoutMixedGroupManual":    "",
	"SeadexScoutReleaseUnverifiable": "",
	"SeadexScoutAccessFault":         "",
	"SeadexScoutNeedsYou":            "",
	"SeadexScoutCycleError":          "SeadexScoutFault",
	"SeadexScoutFeedNotPolled":       "SeadexScoutFeedNotRead",
	"SeadexScoutReportWritten":       "removed: the report command is gone",
	"SeadexScoutRecoveryMode":        "SeadexScoutStoreUnavailable",
	"SeadexScoutRestarting":          "removed: a restart loop looks alike in every container, so the public guide on monitoring has one rule for all",
}

func TestAlertsReadExportedFamilies(t *testing.T) {
	t.Parallel()
	exported := exportedFamilies(t)
	for alert, expr := range readPromRules(t) {
		t.Run(alert, func(t *testing.T) {
			names := promMetricNames(expr)
			if len(names) == 0 {
				t.Fatalf("no metric name found in %q", expr)
			}
			for _, name := range names {
				// up is the scraper's own series, never on the page.
				if name != "up" && exported[name] == nil {
					t.Errorf("reads %s, which /metrics does not export", name)
				}
			}
		})
	}
}

// TestTheRulesReadLabelsOfOurFigures: promtool is content with a rule over a label that no figure
// has, as long as the series made up for it have that label too.
func TestTheRulesReadLabelsOfOurFigures(t *testing.T) {
	t.Parallel()
	exported := exportedFamilies(t)
	raw, err := os.ReadFile(filepath.Join(alertsDir, "promql_test.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var made int
	for _, m := range regexp.MustCompile(`(?m)^\s*- series: '(\w+)\{([^}]*)\}'`).FindAllStringSubmatch(string(raw), -1) {
		made++
		for _, l := range promLabel.FindAllStringSubmatch(m[2], -1) {
			if m[1] != "up" && !scraped[l[1]] && !exported[m[1]][l[1]] {
				t.Errorf("promql_test.yaml has %s with the label %s, which /metrics does not export", m[1], l[1])
			}
		}
	}
	if made == 0 {
		t.Fatal("no series in promql_test.yaml")
	}
	var read int
	for _, r := range alertrules.Load(t, filepath.Join(alertsDir, "promql.yaml")) {
		has := maps.Clone(scraped)
		for _, name := range promMetricNames(r.Expr) {
			maps.Copy(has, exported[name])
		}
		for _, m := range regexp.MustCompile(`label_replace\([^"]*"(\w+)"`).FindAllStringSubmatch(promMatchers.ReplaceAllString(r.Expr, " "), -1) {
			has[m[1]] = true
		}
		used := regexp.MustCompile(`\$labels\.(\w+)`).FindAllStringSubmatch(strings.Join(slices.Collect(maps.Values(r.Annotations)), " "), -1)
		for _, in := range promMatchers.FindAllString(r.Expr, -1) {
			used = append(used, promLabel.FindAllStringSubmatch(in, -1)...)
		}
		for _, in := range promLabels.FindAllString(r.Expr, -1) {
			for _, name := range promToken.FindAllString(in[strings.Index(in, "(")+1:], -1) {
				used = append(used, []string{in, name})
			}
		}
		for _, l := range used {
			read++
			if !has[l[1]] {
				t.Errorf("%s reads the label %s, which its figures do not have", r.Alert, l[1])
			}
		}
	}
	if read == 0 {
		t.Fatal("no label read in promql.yaml")
	}
}

// TestTheRouteOnThePageReadsLabelsOfOurFindings: whoever copies the route and the test finding from
// docs/monitoring.md gets one message for each finding, so each label in them is one of a finding.
func TestTheRouteOnThePageReadsLabelsOfOurFindings(t *testing.T) {
	t.Parallel()
	page, err := os.ReadFile(filepath.Join(repoRoot, "docs", "monitoring.md"))
	if err != nil {
		t.Fatal(err)
	}
	has := exportedFamilies(t)[seriesRelease]
	route := regexp.MustCompile(`group_by: \[([^\]]+)\]`).FindSubmatch(page)
	added := regexp.MustCompile("amtool alert add ([^`]+) --alertmanager").FindSubmatch(page)
	if route == nil || added == nil {
		t.Fatal("docs/monitoring.md shows no group_by or no amtool alert add")
	}
	grouped := strings.Split(string(route[1]), ", ")
	if !slices.Contains(grouped, "finding_id") {
		t.Errorf("the route groups by %q, want finding_id among them: else several findings come in one message", grouped)
	}
	for _, label := range append(grouped, strings.Fields(string(added[1]))...) {
		if name, _, _ := strings.Cut(label, "="); name != "alertname" && !has[name] {
			t.Errorf("docs/monitoring.md uses the label %s, which no finding has", name)
		}
	}
}

// scraped are the labels that a scraper puts on each series.
var scraped = map[string]bool{"job": true, "instance": true}

func TestShippedAlertsLeaveByARecordedDecision(t *testing.T) {
	t.Parallel()
	rules := readPromRules(t)
	for alert := range rules {
		if _, ok := shippedAlerts[alert]; !ok {
			t.Errorf("%s is not in shippedAlerts", alert)
		}
	}
	for alert, now := range shippedAlerts {
		_, inFile := rules[alert]
		switch {
		case now == "" && !inFile:
			t.Errorf("%s left alerts/promql.yaml; record its successor or its removal in shippedAlerts", alert)
		case now != "" && inFile:
			t.Errorf("%s is in the file but recorded as %q", alert, now)
		case now != "" && !strings.HasPrefix(now, "removed: "):
			if _, ok := rules[now]; !ok {
				t.Errorf("%s's successor %s is not in the file", alert, now)
			}
		}
	}
}

// exportedFamilies are the families with their labels on the page of a composed daemon that told
// a release finding and whose feed was read: the page leaves out a family with no samples.
func exportedFamilies(t *testing.T) map[string]map[string]bool {
	t.Helper()
	keys := harnessKeys
	keys.feedKey = "test-key"
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true, keys: &keys})
	f := sweepLibrary()
	firstFullCheck(t, p, &f)
	f.copies = append(f.copies, fixtureCopy{ID: 3, Group: otherGroup, Size: gib})
	p.clock.advance(time.Hour)
	f.serve(t, up, p.clock.now())
	p.runFull(t, "the full check that finds a better release")
	w := httptest.NewRecorder()
	p.c.indexer.indexer.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, sonarrIndexerTest, http.NoBody))
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", sonarrIndexerTest, w.Code, w.Body)
	}
	out := map[string]map[string]bool{}
	for _, s := range p.scrape(t) {
		if out[s.name] == nil {
			out[s.name] = map[string]bool{}
		}
		for l := range s.labels {
			out[s.name][l] = true
		}
	}
	return out
}

// readPromRules returns alerts/promql.yaml's expressions by alert name.
func readPromRules(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot, "alerts", "promql.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Groups []struct {
			Rules []struct {
				Alert string `yaml:"alert"`
				Expr  string `yaml:"expr"`
			} `yaml:"rules"`
		} `yaml:"groups"`
	}
	if err := yaml.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, g := range f.Groups {
		for _, r := range g.Rules {
			if _, dup := out[r.Alert]; dup {
				t.Errorf("alert %s twice", r.Alert)
			}
			out[r.Alert] = r.Expr
		}
	}
	if len(out) == 0 {
		t.Fatal("no rules in alerts/promql.yaml")
	}
	return out
}

var (
	promString   = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	promMatchers = regexp.MustCompile(`\{[^}]*\}|\[[^\]]*\]`)
	promLabels   = regexp.MustCompile(`\b(?:by|without|on|ignoring|group_left|group_right)\s*\([^)]*\)`)
	promLabel    = regexp.MustCompile(`(\w+)\s*(?:=~|!~|!=|=)\s*"`)
	promToken    = regexp.MustCompile(`[A-Za-z_:][A-Za-z0-9_:]*(\s*\()?|[0-9][0-9A-Za-z_.]*`)
	promKeywords = map[string]bool{
		"and": true, "or": true, "unless": true, "offset": true, "bool": true,
		"by": true, "without": true, "on": true, "ignoring": true, "group_left": true, "group_right": true,
		"inf": true, "nan": true,
	}
)

// promMetricNames returns the metric names expr reads, sorted: every name
// that is not a function call, a keyword, a label or a number.
func promMetricNames(expr string) []string {
	expr = promString.ReplaceAllString(expr, `""`)
	expr = promMatchers.ReplaceAllString(expr, " ")
	expr = promLabels.ReplaceAllString(expr, " ")
	names := map[string]bool{}
	for _, m := range promToken.FindAllStringSubmatch(expr, -1) {
		tok := m[0]
		if m[1] != "" || tok[0] >= '0' && tok[0] <= '9' || promKeywords[strings.ToLower(tok)] {
			continue
		}
		names[tok] = true
	}
	return slices.Sorted(maps.Keys(names))
}
