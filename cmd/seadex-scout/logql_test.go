package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/cplieger/go/apptest/alertrules"
	"github.com/cplieger/go/core/slogx"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/alerting"
	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/signin"
	"github.com/cplieger/seadex-scout/internal/status"
	"github.com/cplieger/seadex-scout/internal/store"
)

var alertsDir = filepath.Join(repoRoot, "alerts")

// oneFileOnly are the alerts that only one of the two rule files has, each with the one that
// covers it in the other.
var oneFileOnly = map[string]string{
	"SeadexScoutDown":        "SeadexScoutScanStalled", // Loki sees no scrape, and a dead app writes nothing
	"SeadexScoutFeedNotRead": "SeadexScoutScanStalled", // the log does not say whether the indexer is still on
}

// ownWords are the alerts that say another thing in logql.yaml.
var ownWords = map[string]string{
	"SeadexScoutScanStalled": "the log itself can be what is missing",
	"SeadexScoutCycleError":  "the name of the line is in msg and not in event, and it looks back an hour",
}

// libraryErrors are the ERROR lines of libraries whose trouble has an alert of its own.
var libraryErrors = map[string]string{
	"reach.settings.unreadable":     "accounts_unavailable",
	"callgate.credential.disabled":  "secret_rejected",
	"sqlitestore.damage.found":      "store_damaged",
	"sqlitestore.file.not_in_place": "store_gone",
	"sqlitestore.save.unknown":      "store_end_unknown",
	"access.sweep.failures_failed":  "store_saves_failing", // or store_gone, as the two below
	"callgate.record.write_failed":  "store_saves_failing",
	"callgate.write.prune_failed":   "store_saves_failing",
	"backup.failed":                 "backup_failed",
	"backup.remove_failed":          "backup_old_stay",
}

// worked are the names of the lines that errorLines has by their function.
var worked = map[string]string{"func sayUnread": "settings.section.unread", "func finishLine": "scan.pass.finished"}

// linesInBothForms writes each line into out as JSON and as text, as the app would.
func linesInBothForms(out *bytes.Buffer) slog.Handler {
	asJSON, _, _ := slogx.NewHandler(slogx.Options{Format: slogx.JSON, Output: out})
	asText, _, _ := slogx.NewHandler(slogx.Options{Format: slogx.Text, Output: out})
	return errorKindHandler{slog.NewMultiHandler(asJSON, asText)}
}

// linesForTheRules runs what writes each line that alerts/logql.yaml reads, and answers them as
// the app writes them in both formats.
func linesForTheRules(t *testing.T) []string {
	t.Helper()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	p.write(t, func(tx *store.Tx) error {
		for i, class := range []alerting.Class{"better_release", "mixed_group", alerting.Unverifiable} {
			if _, err := tx.Exec("insert into alerts (finding, al_id, arr, releases, facts, announced_at) values (?, ?, 'sonarr', '[]', ?, 1)",
				"finding"+string(class), 9001+i, store.JSON(&alerting.Release{Class: class, Arr: "sonarr", Title: "A *show* [1]", AniListID: 9001 + i})); err != nil {
				return err
			}
		}
		return nil
	})
	if err := p.c.db.db.Serving(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	p.close(t)

	var out bytes.Buffer
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })
	slog.SetDefault(slog.New(linesInBothForms(&out)))

	p.compose(t, harnessOptions{noSeed: true})
	p.runExecuted(t, passes.KindFull)
	p.c.tell(t.Context())
	var wrong []health.Condition
	for _, c := range status.Codes() {
		for _, id := range idsOf(t, &c) {
			wrong = append(wrong, health.Condition{Code: c.Name, ID: id, Level: c.Level})
		}
	}
	newConditionLog().Record(wrong)
	over, cancel := context.WithCancel(t.Context())
	cancel()
	held := &store.OpenError{Why: "damaged", Err: errors.New("made-up"), Files: p.c.db.db.Files()}
	loop, err := healthmark.New().Loop(healthmark.LoopHold, holdLease)
	if err != nil {
		t.Fatal(err)
	}
	serveHold(over, &p.deps, held, newConditionLog(), loop, heldConditions(held, p.c.reach), func(int) bool { return false })
	if code := runPollClient(t.Context(), nil, filepath.Join(t.TempDir(), "nobody.sock")); code == 0 {
		t.Error("poll exits 0 though nobody listens")
	}
	return slices.Collect(strings.Lines(out.String()))
}

// idsOf are the ids that conditions of c can have, one of each kind where the owner's own list
// decides how many there are.
func idsOf(t *testing.T, c *health.Code) []string {
	t.Helper()
	switch c.Subject {
	case "":
		return []string{""}
	case status.SubjectArr:
		return []string{library.ArrSonarr, library.ArrRadarr}
	case status.SubjectSecret:
		var all []string
		for _, n := range settings.SecretNames() {
			all = append(all, string(n))
		}
		return all
	case status.SubjectSection:
		return append(signin.SectionNames(), settings.SectionSonarr, settings.SectionRadarr, settings.SectionIndexer, settings.SectionChecks, settings.SectionFilters,
			settings.SectionDisplay, settings.SectionLog, settings.SectionGeneral, settings.SectionBackups)
	case "store_file":
		return []string{store.FileName, "accounts"}
	case "trusted_proxy":
		return []string{"0"}
	case "path":
		return []string{idKeyFile, idTLS}
	case "host_entry":
		return []string{"alias.0"}
	}
	t.Fatalf("%s names a %s, for which no id stands here", c.Name, c.Subject)
	return nil
}

// byClock are the codes that no rule over the conditions reads: the two rules over the times do.
var byClock = []string{status.DeadlinePassed, status.FullCheckStale}

// TestEachConditionRingsOnce: every condition, by its code and by what it names, rings in one alert,
// and in the same one from the log and from the metrics. A rule can ask for a part of a code, such as
// the settings of the sign-in, and leave the rest to another.
func TestEachConditionRingsOnce(t *testing.T) {
	var out bytes.Buffer
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })
	slog.SetDefault(slog.New(linesInBothForms(&out)))
	codes := status.Codes()
	log, err := health.NewConditionLog(codes, health.ConditionLogOptions{Detail: meaningOf(codes)})
	if err != nil {
		t.Fatal(err)
	}
	inLog, inFigures := alertrules.Load(t, filepath.Join(alertsDir, "logql.yaml")), alertrules.Load(t, filepath.Join(alertsDir, "promql.yaml"))
	paths := make([]string, len(inLog))
	for i := range inLog {
		paths[i] = ruleAlone(t, &inLog[i])
	}
	for i := range codes {
		c := &codes[i]
		for _, id := range idsOf(t, c) {
			out.Reset()
			log.Record([]health.Condition{{Code: c.Name, ID: id, Level: c.Level}})
			var figures []string
			for _, r := range inFigures {
				if takes(r.Expr, c.Name, id) {
					figures = append(figures, r.Alert)
				}
			}
			if want := map[bool]int{true: 0, false: 1}[slices.Contains(byClock, c.Name)]; len(figures) != want {
				t.Errorf("%s of %q rings as %q from the metrics, want %d alerts", c.Name, id, figures, want)
			}
			for line := range strings.Lines(out.String()) {
				if !strings.Contains(line, "condition.state.began") {
					continue
				}
				var said []string
				for i := range inLog {
					if alertrules.Matches(t, paths[i], inLog[i].Alert, strings.TrimSpace(line)) {
						said = append(said, inLog[i].Alert)
					}
				}
				if !slices.Equal(said, figures) {
					t.Errorf("%s of %q rings as %q from the log and as %q from the metrics, for\n%s", c.Name, id, said, figures, line)
				}
			}
			log.Record(nil)
		}
	}
}

// takes reports that expr of alerts/promql.yaml selects the condition code of id.
func takes(expr, code, id string) bool {
	label := map[string]string{"code": code, "id": id}
	for _, sel := range regexp.MustCompile(`seadex_scout_condition\{([^}]*)\}`).FindAllStringSubmatch(expr, -1) {
		all := true
		for _, m := range regexp.MustCompile(`(\w+)(=~|!~|!=|=)"([^"]*)"`).FindAllStringSubmatch(sel[1], -1) {
			value, is := label[m[1]], m[3]
			if strings.HasSuffix(m[2], "~") {
				is = "^(?:" + is + ")$"
			} else {
				is = "^" + regexp.QuoteMeta(is) + "$"
			}
			all = all && regexp.MustCompile(is).MatchString(value) == (m[2][0] != '!')
		}
		if all {
			return true
		}
	}
	return false
}

// TestLogRules: alerts/logql.yaml reads lines that the app writes, in both formats, and has the
// alerts of alerts/promql.yaml under the same names and with the same words.
func TestLogRules(t *testing.T) {
	// A rule on what stands has to find two lines of it, so that one can get lost, and no more, since
	// its alert goes on for as long after a restart that put things right.
	const looksBack = 2*repeatConditions + 5*time.Minute
	for _, r := range alertrules.Load(t, filepath.Join(alertsDir, "logql.yaml")) {
		if strings.Contains(r.Expr, `condition\.state\.`) && strings.Contains(r.Expr, "last_over_time") && strings.Count(r.Expr, fmt.Sprintf("[%dm]", int(looksBack/time.Minute))) != 2 {
			t.Errorf("%s does not look back %v in both forms:\n%s", r.Alert, looksBack, r.Expr)
		}
	}

	released := maps.Clone(shippedAlerts)
	for _, name := range []string{"SeadexScoutDown", "SeadexScoutFeedNotRead"} {
		delete(released, name)
	}
	released["SeadexScoutFeedNotPolled"] = "removed: the log does not say whether the indexer is still on"
	alertrules.CheckLogQL(t, alertsDir, alertrules.LogQL{
		Released: released, Unpaired: oneFileOnly, Lines: linesForTheRules(t), Codes: status.Codes(), Alternative: true,
	})

	inLog := map[string]alertrules.Rule{}
	for _, r := range alertrules.Load(t, filepath.Join(alertsDir, "logql.yaml")) {
		inLog[r.Alert] = r
	}
	for _, r := range alertrules.Load(t, filepath.Join(alertsDir, "promql.yaml")) {
		got, ok := inLog[r.Alert]
		if !ok {
			continue // CheckLogQL holds the names
		}
		for name, text := range r.Annotations {
			if ownWords[r.Alert] != "" {
				continue
			}
			of := map[string][]string{"a code of tomorrow": {"sonarr"}}
			for _, c := range status.Codes() {
				if slices.Contains(codesIn(r.Expr), c.Name) {
					of[c.Name] = idsOf(t, &c)
				}
			}
			for code, ids := range of {
				for _, id := range ids {
					if said, want := worded(t, got.Annotations[name], code, id, inTheLog), worded(t, text, code, id, inALabel); said != want {
						t.Errorf("the %s of %s for %q of %q is\n%s\nin logql.yaml and\n%s\nin promql.yaml", name, r.Alert, code, id, said, want)
					}
				}
			}
		}
		if !maps.Equal(got.Labels, r.Labels) {
			t.Errorf("%s has the labels %v in logql.yaml and %v in promql.yaml", r.Alert, got.Labels, r.Labels)
		}
		if codes := codesIn(got.Expr); !slices.Equal(codes, codesIn(r.Expr)) {
			t.Errorf("%s reads the codes %q in logql.yaml and %q in promql.yaml", r.Alert, codes, codesIn(r.Expr))
		}
	}
}

// What somebody else has named a show, and how a label of the metrics carries it. The log has it
// as it is, so the rules over it escape it themselves.
const (
	inTheLog = "a\\b`c*d_e[f](g)~h|i"
	inALabel = "a\\\\b\\`c\\*d\\_e\\[f\\]\\(g\\)\\~h\\|i"
)

// worded is an annotation as a ruler writes it for a code of id, with text for what others have named.
func worded(t *testing.T, annotation, code, id, text string) string {
	t.Helper()
	tmpl, err := template.New("").Funcs(template.FuncMap{
		"reReplaceAll": func(pattern, with, in string) string { return regexp.MustCompile(pattern).ReplaceAllString(in, with) },
	}).Parse("{{ $labels := . }}" + annotation)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := tmpl.Execute(&out, map[string]string{
		"code": code, "id": id, "arr": "sonarr", "title": text, "recommended_group": text, "public_tracker": text, "ab_tracker": text,
		"season": "2", "seadex_tags": "best", "cause": "order_no_sonarr_id", "order": "dvd", "finding_id": "0123456789ab",
		"seadex_url": "https://seadex.moe/1/", "arr_url": "http://sonarr:8989/series/1", "nyaa_url": "https://nyaa.si/view/1",
		"public_url": "https://animetosho.org/view/1", "ab_url": "https://animebytes.tv/torrents.php?id=1", "entry_url": "https://scout.example/entries/1",
	}); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// codesIn are the codes that expr selects, each once.
func codesIn(expr string) []string {
	var out []string
	for _, m := range regexp.MustCompile("code=~?[\"`]([^\"`]+)[\"`]").FindAllStringSubmatch(expr, -1) {
		out = append(out, strings.Split(m[1], "|")...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// TestCycleErrorLeavesOutWhatHasAnAlert: each ERROR line whose trouble has an alert in
// logql.yaml rings there alone, and every other one rings as SeadexScoutCycleError.
func TestCycleErrorLeavesOutWhatHasAnAlert(t *testing.T) {
	t.Parallel()
	rules := alertrules.Load(t, filepath.Join(alertsDir, "logql.yaml"))
	var cycle string
	others := ""
	for _, r := range rules {
		if r.Alert == "SeadexScoutCycleError" {
			cycle = r.Expr
			continue
		}
		others += r.Alert + " " + r.Expr + "\n"
	}
	want := []string{"condition.state.began", "condition.state.changed", "condition.state.stands"}
	for _, lines := range []map[string]string{errorLines, libraryErrors} {
		for name, alarm := range lines {
			if w, ok := worked[name]; ok {
				name = w
			}
			if strings.Contains(others, alarm) {
				want = append(want, name)
			}
		}
	}
	slices.Sort(want)
	for arm := range strings.SplitSeq(cycle, "\n  or\n") {
		var left []string
		for _, m := range regexp.MustCompile("msg!~`([^`]+)`").FindAllStringSubmatch(arm, -1) {
			for name := range strings.SplitSeq(m[1], "|") {
				left = append(left, strings.ReplaceAll(name, `\.`, "."))
			}
		}
		slices.Sort(left)
		if !slices.Equal(left, want) {
			t.Errorf("SeadexScoutCycleError leaves out\n%q\nwant those with an alert of their own\n%q", left, want)
		}
	}
	// The one over the figures is the library's rule, which leaves out the same lines.
	same := strings.ReplaceAll(alertrules.ErrorsLogged("seadex_scout", "QUIET"), `event!="QUIET"`, `event!~"`+strings.Join(want, "|")+`"`)
	for _, r := range alertrules.Load(t, filepath.Join(alertsDir, "promql.yaml")) {
		if r.Alert == "SeadexScoutCycleError" && !slices.Equal(strings.Fields(r.Expr), strings.Fields(same)) {
			t.Errorf("SeadexScoutCycleError over the figures is\n%s\nwant\n%s", r.Expr, same)
		}
	}
}

// TestNoTextOfOthersMovesALogRule: what somebody else writes, such as the title of a show or the
// path of a request that nobody has signed in for, can look like any line of the app. No rule
// takes it for one, in either format.
func TestNoTextOfOthersMovesALogRule(t *testing.T) {
	lines := linesForTheRules(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	var out bytes.Buffer
	slog.SetDefault(slog.New(linesInBothForms(&out)))
	for _, r := range alertrules.Load(t, filepath.Join(alertsDir, "logql.yaml")) {
		path := ruleAlone(t, &r)
		like := []string{`msg=finding.release.x class=better_release standing=x`, `" msg=condition.state.began level=ERROR code=walk_failed standing=0 `}
		for _, asJSON := range []bool{true, false} { // and a line that the rule is for, in each format
			i := slices.IndexFunc(lines, func(l string) bool {
				return strings.HasPrefix(l, "{") == asJSON && alertrules.Matches(t, path, r.Alert, strings.TrimSpace(l))
			})
			if i < 0 {
				t.Fatalf("%s reads no line; in JSON: %t", r.Alert, asJSON)
			}
			own := strings.TrimSpace(lines[i])
			for _, form := range []string{writtenAnew(t, own), strings.ReplaceAll(own, `":`, `" : `)} {
				if asJSON && !alertrules.Matches(t, path, r.Alert, form) {
					t.Errorf("%s does not take its own line as a collector has written it anew:\n%s", r.Alert, form)
				}
			}
			like = append(like, own)
		}
		p.write(t, func(tx *store.Tx) error {
			_, err := tx.Exec("delete from alerts")
			for i, l := range like {
				if err == nil {
					_, err = tx.Exec("insert into alerts (finding, al_id, arr, facts, announced_at) values (?, ?, 'sonarr', ?, 1)",
						strconv.Itoa(i), i+1, store.JSON(&alerting.Release{Class: alerting.Unverifiable, Arr: "sonarr", AniListID: i + 1, Title: l, RecommendedGroup: l}))
				}
			}
			return err
		})
		out.Reset()
		for _, l := range like {
			slog.Warn("httpserver.request.answered", "path", "/"+l, "status", http.StatusUnauthorized)
			slog.Info("feed.request.answered", "q", l, "answered", true)
		}
		if r.Alert != "SeadexScoutReleaseUnverifiable" { // which these are for
			if err := p.c.db.db.View(t.Context(), func(r *store.ReadTx) error { return p.deps.schema.alerts.Repeat(r, time.Now()) }); err != nil {
				t.Fatal(err)
			}
		}
		for line := range strings.Lines(out.String()) {
			if alertrules.Matches(t, path, r.Alert, strings.TrimSpace(line)) {
				t.Errorf("%s takes\n%s\nfor a line of its own", r.Alert, line)
			}
		}
	}
}

// writtenAnew is a JSON line as some collectors pass it on: without its time, and with its
// fields in another order.
func writtenAnew(t *testing.T, line string) string {
	t.Helper()
	var fields map[string]any
	if !strings.HasPrefix(line, "{") {
		return line
	}
	if err := json.Unmarshal([]byte(line), &fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, slog.TimeKey)
	out, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// ruleAlone is a rule file that holds r alone: Matches reads its file anew for each line.
func ruleAlone(t *testing.T, r *alertrules.Rule) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "logql.yaml")
	body, err := json.Marshal(map[string]any{"groups": []any{map[string]any{"name": r.Group, "rules": []any{map[string]string{"alert": r.Alert, "expr": r.Expr}}}}})
	if err == nil {
		err = os.WriteFile(path, body, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// TestGroupedLabelsAreSorted: Loki 3 sorts the names in a grouping in place while it sends the
// query to its other nodes, and a swap in that moment can end the process
// (https://github.com/grafana/loki/issues/23376).
func TestGroupedLabelsAreSorted(t *testing.T) {
	t.Parallel()
	for _, r := range alertrules.Load(t, filepath.Join(alertsDir, "logql.yaml")) {
		for _, m := range regexp.MustCompile(`\b(?:by|without)\s*\(([^)]*)\)`).FindAllStringSubmatch(r.Expr, -1) {
			names := strings.Split(strings.ReplaceAll(m[1], " ", ""), ",")
			if !slices.IsSorted(names) {
				t.Errorf("%s groups by %q, which are not in alphabetical order", r.Alert, names)
			}
		}
	}
}
