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
// A restart loop is SeadexScoutRestarting's.
const ends = "ends the program"

// unhealthy says that /healthz answers 503 from then on, which an outside probe hears.
const unhealthy = "turns the container unhealthy"

// errorLines is every place that can write an ERROR line, by its text or, where the level
// is worked out, by its function, with what tells somebody who does not read the log: the
// code of the condition, or the alert, that stands with it.
var errorLines = map[string]string{
	// cmd/seadex-scout
	"the sign-in did not stop cleanly":                          ends,
	"key file close failed":                                     ends,
	"store close failed":                                        ends,
	"seadex-scout failed":                                       ends,
	"invalid invocation":                                        ends,
	"test hooks refused":                                        ends,
	"the web UI's embedded bundle does not read":                ends,
	"the trigger socket … refused this user":                    ends,
	"no seadex-scout daemon is listening on …":                  ends,
	"lost the connection to the seadex-scout daemon before":     ends,
	"poll could not send its request to the daemon":             ends,
	"key file unreadable; sign-in":                              "accounts_unavailable",
	"key file missing and the sealed values unreadable":         "accounts_unavailable",
	"key file missing beside sealed values":                     "accounts_unavailable",
	"key file not created; sign-in is unavailable":              "accounts_unavailable",
	"the key file is not the one the accounts were made with":   "accounts_unavailable",
	"nobody can sign in and no API key works until":             "accounts_unavailable",
	"ignored a trusted proxy that is no address":                "trusted_proxies_refused",
	"ignored an allowed host entry":                             "host_list_refused",
	"the store cannot be opened; stop the container":            "SeadexScoutStoreUnavailable",
	"the backups cannot be listed":                              "SeadexScoutStoreUnavailable", // it is written beside the line above alone
	"the settings could not be read; seadex-scout runs":         "pass_failed",
	"func sayUnread":                                            "pass_failed",
	"sonarr client refused its URL or API key":                  "walk_failed",
	"radarr client refused its URL or API key":                  "walk_failed",
	"… is enabled but its API key is not set":                   "walk_failed",
	"the upstream gates kept their destinations":                "walk_failed",
	"the health status owner stopped; /healthz reads unhealthy": unhealthy,
	"listener stopped":                                          "SeadexScoutDown",
	// internal
	"an arr gate refused a call with a code no arr gate gives": "walk_failed",
	"func problemLine":                                 "SeadexScoutFault", // or another by its code: obs.TestConditionsFromFailingStates
	"indexer request rejected":                         "no_feed_key",
	"pass panicked":                                    "pass_failed",
	"func finishLine":                                  "pass_failed",
	"the product table does not bind":                  ends,
	"the store's check found a fault":                  "store_damaged",
	"the store is damaged; stop the container":         "store_damaged",
	"the accounts are damaged":                         "accounts_unavailable",
	"store write failed":                               ends,
	"the store has no room to save; nothing was saved": "pass_failed", // the next check fails for the same reason
}

// TestEveryErrorLineHasAnAlarm: at the home one rule caught every ERROR line. Here each
// has a condition or an alert that stands with it, or the program ends. A new one goes into
// errorLines, or is a WARN.
func TestEveryErrorLineHasAnAlarm(t *testing.T) {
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
				case why != ends && why != unhealthy && !strings.Contains(string(rules), why):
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
				if text := firstText(n.Args); (sel.Sel.Name == "Error" || sel.Sel.Name == "ErrorContext") && text != "" {
					out = append(out, text)
				} else if text != "" {
					for _, arg := range n.Args {
						if isErrorLevel(arg) {
							out, withText[arg] = append(out, text), true
						}
					}
				}
			case *ast.ReturnStmt:
				if text := firstText(n.Results); text != "" {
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

// firstText is the first of args that holds a string, with … for what is no literal in it.
func firstText(args []ast.Expr) string {
	for _, a := range args {
		if text := textOf(a); strings.Trim(text, "…") != "" {
			return text
		}
	}
	return ""
}

func textOf(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.BasicLit:
		if s, err := strconv.Unquote(e.Value); e.Kind == token.STRING && err == nil {
			return s
		}
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			return textOf(e.X) + textOf(e.Y)
		}
	}
	return "…"
}
