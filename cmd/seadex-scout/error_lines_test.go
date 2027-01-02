package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// ends says of an ERROR line that the program, or the command somebody typed, ends with it.
// One that ends so again and again is for a rule over every container of the host.
const ends = "ends the program"

// unhealthy says that /healthz answers 503 from then on, which an outside probe hears.
const unhealthy = "turns the container unhealthy"

// kept says of an ERROR line that a test keeps what it tells from happening, so no alert waits
// for it: it is there for the day somebody changes one of the two sides and not the other.
const kept = "internal/gates.TestTheGateTakesWhatASaveTakes"

// errorLines is every place that can write an ERROR line, by its name or, where the level
// is worked out, by its function, with what tells somebody who does not read the log: the
// code of the condition, or the alert, that stands with it.
var errorLines = map[string]string{
	// cmd/seadex-scout
	"app.sign_in.stop_failed":      ends,
	"store.key.close_failed":       ends,
	"store.file.close_failed":      ends,
	"app.start.failed":             ends,
	"app.command.refused":          ends,
	"app.test_hooks.refused":       ends,
	"app.web_ui.unread":            ends,
	"poll.socket.refused":          ends,
	"poll.socket.unanswered":       ends,
	"poll.connection.lost":         ends,
	"poll.request.unsent":          ends,
	"store.key.unread":             "key_file_unusable",
	"store.key.unchecked":          "key_file_missing",
	"store.key.missing":            "key_file_missing",
	"store.key.create_failed":      "accounts_unavailable",
	"store.key.older":              "key_file_older",
	"store.key.foreign":            "key_file_foreign",
	"store.key.gone":               "key_file_gone",
	"auth.accounts.unavailable":    "accounts_unavailable",
	"envx.value.malformed":         "host_list_refused", // or trusted_proxies_refused
	"store.file.open_failed":       "SeadexScoutStoreUnavailable",
	"backup.list.unread":           "SeadexScoutStoreUnavailable", // it is written beside the line above alone
	"settings.store.unread":        "pass_failed",
	"func sayUnread":               "pass_failed",
	"arr.client.refused":           "walk_failed",
	"arr.key.missing":              "walk_failed",
	"arr.key.unopened":             "walk_failed",
	"connection.address.unchanged": "walk_failed",
	"app.health.stopped":           unhealthy,
	"app.listener.failed":          "SeadexScoutDown",
	// internal
	"arr.gate.code_unknown":   "walk_failed",
	"settings.value.refused":  kept,
	"feed.request.refused":    "no_feed_key",
	"scan.pass.panicked":      "pass_failed",
	"func finishLine":         "pass_failed",
	"app.api.unbound":         ends,
	"store.file.damaged":      "store_damaged",
	"store.data.missing":      "store_lost",
	"store.write.failed":      ends,
	"store.write.no_room":     "pass_failed", // the next check fails for the same reason
	"store.write.disk_failed": "store_saves_failing",
}

// TestEveryErrorLineHasAnAlarm: each ERROR line has a condition or an alert that stands with
// it, or the program ends, or a test keeps it from being written. A new one goes into
// errorLines, or is a WARN.
func TestEveryErrorLineHasAnAlarm(t *testing.T) {
	t.Parallel()
	rules, err := os.ReadFile(filepath.Join(repoRoot, "alerts", "promql.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, dir := range []string{"cmd", "internal"} {
		root := filepath.Join(repoRoot, dir)
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			// testhooks and fakeup are no part of a release.
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.Contains(path, "testhooks_") || strings.Contains(path, "fakeup") {
				return err
			}
			for _, line := range errorLinesOf(t, path) {
				why, ok := "", false
				for text, is := range errorLines {
					if strings.HasPrefix(line, text) {
						why, ok, seen[text] = is, true, true
					}
				}
				switch {
				case !ok:
					t.Errorf("%s: %q has no alarm: put what stands with it into errorLines, or make it a WARN", path, line)
				case why != ends && why != unhealthy && why != kept && !strings.Contains(string(rules), why):
					t.Errorf("%q names %s, which no shipped rule reads", line, why)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for text := range errorLines {
		if !seen[text] {
			t.Errorf("errorLines names %q, which nothing writes", text)
		}
	}
}

// errorLinesOf are the texts of path's calls at ERROR, … for what is worked out in them,
// and "func <name>" for a use of slog.LevelError without a text beside it.
func errorLinesOf(t *testing.T, path string) (out []string) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		withText := map[ast.Node]bool{}
		ast.Inspect(fn, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				sel, ok := n.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if text := nameIn(n.Args); (sel.Sel.Name == "Error" || sel.Sel.Name == "ErrorContext") && text != "" {
					out = append(out, text)
				} else if text != "" {
					for _, arg := range n.Args {
						if isErrorLevel(arg) {
							out, withText[arg] = append(out, text), true
						}
					}
				}
			case *ast.ReturnStmt:
				if text := nameIn(n.Results); text != "" {
					for _, r := range n.Results {
						if isErrorLevel(r) {
							out, withText[r] = append(out, text), true
						}
					}
				}
			case *ast.SelectorExpr:
				if isErrorLevel(n) && !withText[n] {
					out = append(out, "func "+fn.Name.Name)
				}
			}
			return true
		})
	}
	return out
}

func isErrorLevel(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "LevelError"
}

// nameIn is the name of a line among the arguments of its call: the first string in them.
func nameIn(args []ast.Expr) string {
	for _, a := range args {
		if lit, ok := a.(*ast.BasicLit); ok && lit.Kind == token.STRING && lit.Value != `""` {
			s, _ := strconv.Unquote(lit.Value)
			return s
		}
	}
	return ""
}
