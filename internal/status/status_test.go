package status_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/status"
)

var (
	at  = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	now = at.Add(time.Hour)
)

func TestCodesAreAValidList(t *testing.T) {
	if err := status.Codes().Validate(); err != nil {
		t.Error(err)
	}
}

// TestConditions: each thing that is wrong is there once, with its code, what it names and
// since when, the problems before the warnings, and each fits the list of codes.
func TestConditions(t *testing.T) {
	stored := func(kind healthstate.Kind, arr string, v healthstate.Verdict) healthstate.Condition {
		return healthstate.Condition{ID: healthstate.ComponentID(kind, arr), Arr: arr, Verdict: v, Since: at}
	}
	failing := func(reason string) healthstate.Verdict {
		return healthstate.Verdict{State: healthstate.Failing, Reason: reason}
	}
	lasting := func(reason string, c degradation.Condition) healthstate.Verdict {
		return healthstate.Verdict{State: healthstate.Failing, Reason: reason, Condition: c}
	}
	warning := health.Condition{Code: "backup_old_stay", Level: health.LevelWarning, Since: at}
	in := &status.Inputs{
		Store:  []health.Condition{warning, {Code: "backup_late", Level: health.LevelProblem, Since: at}},
		Access: []health.Condition{{Code: "accounts_unavailable", Level: health.LevelProblem, Since: at}},
		Components: []healthstate.Condition{
			stored(healthstate.KindScout, "", failing("full_check_stale")),
			stored(healthstate.KindArr, "sonarr", failing("walk_failed")),
			stored(healthstate.KindArr, "radarr", lasting("walk_empty", degradation.LibraryWalkEmpty)),
			stored(healthstate.KindMapping, "", lasting("mapping_stale", degradation.MappingStale)),
			stored(healthstate.KindSeaDex, "", healthstate.Verdict{State: healthstate.Degraded, Reason: "fetch_failed"}),
			stored(healthstate.KindAniList, "", healthstate.Verdict{State: healthstate.OK}),
			stored(healthstate.KindCredentials, "", failing("credential_disabled")),
			stored(healthstate.KindProwlarr, "nyaa", failing("credential_disabled")),
			stored(healthstate.KindStore, "", failing("backup_late")),
		},
		KeysOff: []healthstate.KeyOff{{Name: "prowlarr_key", At: at}, {Name: "sonarr_api_key"}},
	}
	type seen struct {
		code, id string
		since    time.Time
	}
	var got []seen
	all := status.Conditions(in, now)
	for _, c := range all {
		if err := status.Codes().Check(c); err != nil {
			t.Error(err)
		}
		got = append(got, seen{c.Code, c.ID, c.Since})
	}
	want := []seen{
		{"backup_late", "", at},
		{"accounts_unavailable", "", at},
		{"full_check_stale", "", at},
		{"walk_failed", "sonarr", at},
		{"library_walk_empty", "radarr", at},
		{"mapping_stale", "", at},
		{"secret_rejected", "prowlarr_key", at},
		{"secret_rejected", "sonarr_api_key", now},
		{"backup_old_stay", "", at},
	}
	if !slices.Equal(got, want) {
		t.Errorf("conditions =\n%v\nwant\n%v", got, want)
	}
	if none := status.Conditions(&status.Inputs{}, now); len(none) != 0 {
		t.Errorf("with nothing wrong = %v, want none", none)
	}
}

// TestARefusedKeyIsToldOnce: a full check that could not use the key and the key that is turned
// off are one thing that somebody has to do. The one that was told first stays.
func TestARefusedKeyIsToldOnce(t *testing.T) {
	refused := arrwalk.ArrFailure{Code: arrwalk.FailureUnauthorized, Status: 401}
	unsent := arrwalk.ArrFailure{Code: arrwalk.FailureNotSent, Reason: string(callgate.CodeCredentialDisabled)}
	other := arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "redirect"}
	for name, tc := range map[string]struct {
		failure arrwalk.ArrFailure
		off     healthstate.KeyOff
		want    []string
	}{
		"the check first":              {refused, healthstate.KeyOff{Name: "sonarr_api_key", At: at.Add(35 * time.Minute)}, []string{"walk_failed"}},
		"the key first":                {unsent, healthstate.KeyOff{Name: "sonarr_api_key", At: at.Add(-time.Hour)}, []string{"secret_rejected"}},
		"a check that failed for more": {other, healthstate.KeyOff{Name: "sonarr_api_key", At: at.Add(-time.Hour)}, []string{"walk_failed", "secret_rejected"}},
		"the key of the other app":     {refused, healthstate.KeyOff{Name: "radarr_api_key", At: at.Add(time.Hour)}, []string{"walk_failed", "secret_rejected"}},
	} {
		in := &status.Inputs{
			Components: []healthstate.Condition{{
				ID: "arr:sonarr", Arr: "sonarr", Since: at, Failure: tc.failure,
				Verdict: healthstate.Verdict{State: healthstate.Failing, Reason: "walk_failed"},
			}},
			KeysOff: []healthstate.KeyOff{tc.off},
		}
		var got []string
		for _, c := range status.Conditions(in, now) {
			got = append(got, c.Code)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// TestEachFailingComponentHasACondition: every way to fail that the rules of healthstate write
// down has a condition with a code of the list. Four words are worked out there: a parameter,
// whose callers are read too, twice the state of a key that is off, which the condition of the
// key names, and the code of a condition of the store or of access.
func TestEachFailingComponentHasACondition(t *testing.T) {
	ways, workedOut := waysInto(t, healthstate.Failing)
	if want := []string{"all[i].Code", "reason", "string(k.Code)", "string(s.Code)"}; !slices.Equal(workedOut, want) {
		t.Errorf("the rules work out the reasons %q, want %q: look what stands in the new one", workedOut, want)
	}
	if len(ways) < 13 {
		t.Errorf("%d ways to fail found, %+v; want all of them", len(ways), ways)
	}
	for _, v := range ways {
		in := &status.Inputs{Components: []healthstate.Condition{{ID: "prowlarr:nyaa", Verdict: v, Since: at}}}
		if got := status.Conditions(in, now); len(got) != 1 || !slices.Contains(status.Codes().Names(), got[0].Code) {
			t.Errorf("failing with %+v = %+v, want one condition with a code of the list", v, got)
		}
	}
}

// TestEachDegradedComponentSaysWhatComesOfIt: a component can be degraded for hours and no alert
// tells of it. So the page lists each way, with what happens when it lasts. What a gate says is
// left out: its hold ends by itself, and GET /api/status has until when.
func TestEachDegradedComponentSaysWhatComesOfIt(t *testing.T) {
	ways, workedOut := waysInto(t, healthstate.Degraded)
	if want := []string{"all[0].Code", "gateReason(s.Code)", "reason", "string(callgate.StateCredentialWait)"}; !slices.Equal(workedOut, want) {
		t.Errorf("the rules work out the reasons %q, want %q: look what stands in the new one", workedOut, want)
	}
	page, err := os.ReadFile("../../docs/monitoring.md")
	if err != nil {
		t.Fatal(err)
	}
	_, table, _ := strings.Cut(string(page), "\n#### Parts that are degraded\n")
	table, _, _ = strings.Cut(table, "\n#### ")
	listed := map[string]bool{}
	for _, row := range regexp.MustCompile("(?m)^\\| `([a-z_]+)` \\|[^|]+\\|[^|]+\\| ([^|]*) \\|$").FindAllStringSubmatch(table, -1) {
		listed[row[1]] = strings.TrimSpace(row[2]) != ""
	}
	for _, v := range ways {
		if !listed[v.Reason] {
			t.Errorf("docs/monitoring.md does not say what happens when a component stays degraded with %s", v.Reason)
		}
	}
	for reason := range listed {
		if !slices.ContainsFunc(ways, func(v healthstate.Verdict) bool { return v.Reason == reason }) {
			t.Errorf("docs/monitoring.md lists %s, which no rule gives", reason)
		}
	}
}

// waysInto are the verdicts with this state that the source of the rules has, and the reasons in
// it that are no constant.
func waysInto(t *testing.T, state healthstate.State) (ways []healthstate.Verdict, workedOut []string) {
	t.Helper()
	words := map[string]string{}
	word := func(e ast.Expr) string {
		switch e := e.(type) {
		case *ast.BasicLit:
			s, _ := strconv.Unquote(e.Value)
			return s
		case *ast.Ident:
			return words[e.Name]
		case *ast.SelectorExpr:
			return words[e.Sel.Name]
		}
		return ""
	}
	add := func(reason, condition ast.Expr) {
		v := healthstate.Verdict{State: state, Reason: word(reason), Condition: degradation.Condition(word(condition))}
		if v.Reason == "" {
			workedOut = append(workedOut, types.ExprString(reason))
			return
		}
		ways = append(ways, v)
	}
	var files []*ast.File
	for _, dir := range []string{"../degradation", "../healthstate"} {
		names, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(names) == 0 {
			t.Fatalf("%s has no source: %v", dir, err)
		}
		for _, name := range names {
			f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(name, "_test.go") {
				files = append(files, f)
			}
		}
	}
	each := func(visit func(ast.Node)) {
		for _, f := range files {
			ast.Inspect(f, func(n ast.Node) bool { visit(n); return true })
		}
	}
	each(func(n ast.Node) {
		if c, ok := n.(*ast.ValueSpec); ok && len(c.Values) == 1 {
			words[c.Names[0].Name] = word(c.Values[0])
		}
	})
	each(func(n ast.Node) {
		switch n := n.(type) {
		case *ast.CallExpr:
			if f, ok := n.Fun.(*ast.Ident); ok && f.Name == "escalated" {
				add(n.Args[1], n.Args[2])
			}
		case *ast.CompositeLit:
			fields := map[string]ast.Expr{}
			for _, e := range n.Elts {
				if kv, ok := e.(*ast.KeyValueExpr); ok {
					fields[types.ExprString(kv.Key)] = kv.Value
				}
			}
			if s, ok := fields["State"].(*ast.Ident); ok && strings.EqualFold(s.Name, string(state)) {
				add(fields["Reason"], fields["Condition"])
			}
		}
	})
	slices.Sort(workedOut)
	return ways, slices.Compact(workedOut)
}
