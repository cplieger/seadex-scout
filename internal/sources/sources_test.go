// Package sources_test reads the repository's text for what it must not hold.
package sources_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// repoRoot is the repository's top folder, seen from this package.
const repoRoot = "../.."

var clientSrc = filepath.Join(repoRoot, "web")

// namedColours is CSS Color 4's named colours and transparent.
const namedColours = `aliceblue|antiquewhite|aqua|aquamarine|azure|beige|bisque|black|blanchedalmond|blue|blueviolet|brown|burlywood|cadetblue|chartreuse|chocolate|coral|cornflowerblue|cornsilk|crimson|cyan|darkblue|darkcyan|darkgoldenrod|darkgray|darkgreen|darkgrey|darkkhaki|darkmagenta|darkolivegreen|darkorange|darkorchid|darkred|darksalmon|darkseagreen|darkslateblue|darkslategray|darkslategrey|darkturquoise|darkviolet|deeppink|deepskyblue|dimgray|dimgrey|dodgerblue|firebrick|floralwhite|forestgreen|fuchsia|gainsboro|ghostwhite|gold|goldenrod|gray|green|greenyellow|grey|honeydew|hotpink|indianred|indigo|ivory|khaki|lavender|lavenderblush|lawngreen|lemonchiffon|lightblue|lightcoral|lightcyan|lightgoldenrodyellow|lightgray|lightgreen|lightgrey|lightpink|lightsalmon|lightseagreen|lightskyblue|lightslategray|lightslategrey|lightsteelblue|lightyellow|lime|limegreen|linen|magenta|maroon|mediumaquamarine|mediumblue|mediumorchid|mediumpurple|mediumseagreen|mediumslateblue|mediumspringgreen|mediumturquoise|mediumvioletred|midnightblue|mintcream|mistyrose|moccasin|navajowhite|navy|oldlace|olive|olivedrab|orange|orangered|orchid|palegoldenrod|palegreen|paleturquoise|palevioletred|papayawhip|peachpuff|peru|pink|plum|powderblue|purple|rebeccapurple|red|rosybrown|royalblue|saddlebrown|salmon|sandybrown|seagreen|seashell|sienna|silver|skyblue|slateblue|slategray|slategrey|snow|springgreen|steelblue|tan|teal|thistle|tomato|transparent|turquoise|violet|wheat|white|whitesmoke|yellow|yellowgreen`

var (
	cssComment    = regexp.MustCompile(`(?s)/\*.*?\*/`)
	colourLiteral = regexp.MustCompile(`(?i)\b(?:oklch|oklab|lch|lab|rgba?|hsla?|hwb|color)\(|#(?:[0-9a-f]{3,4}|[0-9a-f]{6}|[0-9a-f]{8})\b`)
	// A CSS value word, or a whole TypeScript or HTML string: prose such as "red first" is no colour.
	cssNamedColour    = regexp.MustCompile(`(?i)(?:^|[\s:,(])(?:` + namedColours + `)(?:$|[\s;,)!])`)
	quotedNamedColour = regexp.MustCompile("(?i)[\"'`](?:" + namedColours + ")[\"'`]")
)

// colourSkipDirs hold no source of v3's: dependencies, build and test output.
var colourSkipDirs = map[string]bool{"node_modules": true, "test-results": true, "reports": true, ".vitest": true, ".stryker-tmp": true}

// colourLiterals lists file:line for each colour literal in the CSS, TypeScript and HTML under
// dir. Tests and e2e specs are skipped: the guard's own fixtures hold literals on purpose.
func colourLiterals(t *testing.T, dir string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if colourSkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(path)
		if (ext != ".css" && ext != ".ts" && ext != ".html") || strings.HasSuffix(path, ".test.ts") || strings.HasSuffix(path, ".spec.ts") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text, named := string(data), quotedNamedColour
		if ext == ".css" {
			// Blank comments keep their newlines, so line numbers stay true.
			text = cssComment.ReplaceAllStringFunc(text, func(c string) string {
				return strings.Repeat("\n", strings.Count(c, "\n"))
			})
			named = cssNamedColour
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(text, "\n") {
			if colourLiteral.MatchString(line) || named.MatchString(line) {
				found = append(found, filepath.ToSlash(rel)+":"+strconv.Itoa(i+1))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func writeSource(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestNoColourLiteral(t *testing.T) {
	t.Parallel()
	t.Run("the client's sources hold none", func(t *testing.T) {
		if found := colourLiterals(t, clientSrc); len(found) > 0 {
			t.Errorf("colour literals in %v", found)
		}
	})
	t.Run("a literal in CSS, TypeScript or HTML is caught", func(t *testing.T) {
		dir := t.TempDir()
		writeSource(t, filepath.Join(dir, "a.ts"), "export const accent = \"#3372bf\";\n")
		writeSource(t, filepath.Join(dir, "b.css"), "/* oklch(1 0 0) */\n:root {\n  --a: oklch(0.55 0.137 255);\n}\n")
		writeSource(t, filepath.Join(dir, "c.html"), "<p>red first</p>\n<i data-x=\"white\"></i>\n")
		writeSource(t, filepath.Join(dir, "d.css"), ":root {\n  --cp-accent-h: 255;\n  --b: navy;\n}\n")
		writeSource(t, filepath.Join(dir, "e.ts"), "// the red-first test\nquerySelector(\"#main\");\n")
		writeSource(t, filepath.Join(dir, "f.test.ts"), "const c = \"#fff\";\n")
		if err := os.MkdirAll(filepath.Join(dir, "node_modules"), 0o750); err != nil {
			t.Fatal(err)
		}
		writeSource(t, filepath.Join(dir, "node_modules", "g.css"), ".a { color: red; }\n")
		found := colourLiterals(t, dir)
		if strings.Join(found, ",") != "a.ts:1,b.css:3,c.html:2,d.css:3" {
			t.Errorf("found %v, want a.ts:1, b.css:3, c.html:2 and d.css:3", found)
		}
	})
}

var interimWord = regexp.MustCompile(`(?i)interim`)

// interims lists every client file under dir, node_modules and tests aside, that holds the
// word "interim": the client builds no stand-in for an element the library has not shipped.
func interims(t *testing.T, dir string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "node_modules" {
			return filepath.SkipDir
		}
		ext := filepath.Ext(path)
		if d.IsDir() || (ext != ".ts" && ext != ".css") || strings.HasSuffix(path, ".test.ts") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if interimWord.Match(data) {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestNoInterimInClient(t *testing.T) {
	t.Parallel()
	t.Run("the client holds none", func(t *testing.T) {
		if found := interims(t, clientSrc); len(found) > 0 {
			t.Errorf("interim code in %v", found)
		}
	})
	t.Run("any case is caught, and tests and node_modules are not walked", func(t *testing.T) {
		dir := t.TempDir()
		writeSource(t, filepath.Join(dir, "a.ts"), "// INTERIM box\n")
		writeSource(t, filepath.Join(dir, "b.css"), "/* Interims */\n")
		writeSource(t, filepath.Join(dir, "c.test.ts"), "// interim\n")
		if err := os.MkdirAll(filepath.Join(dir, "node_modules"), 0o750); err != nil {
			t.Fatal(err)
		}
		writeSource(t, filepath.Join(dir, "node_modules", "d.ts"), "// interim\n")
		writeSource(t, filepath.Join(dir, "e.ts"), "// final\n")
		var names []string
		for _, f := range interims(t, dir) {
			names = append(names, filepath.Base(f))
		}
		if strings.Join(names, ",") != "a.ts,b.css" {
			t.Errorf("found %v, want a.ts and b.css", names)
		}
	})
}

// safeIntegerLiteral matches a hand-spelled 2^53-1 bound. The parts are split so this file
// never matches itself.
var safeIntegerLiteral = regexp.MustCompile(`1\s*<<\s*` + `53\b|\b90071992547` + `40991\b`)

var safeIntegerSkipDirs = map[string]bool{"node_modules": true, "testdata": true, ".worktrees": true, ".git": true}

// safeIntegerLiterals lists file:line for each line of a .go file under dir, tests included,
// that spells the JSON safe-integer bound instead of reading jsonx.MaxSafeInteger.
func safeIntegerLiterals(t *testing.T, dir string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != dir && safeIntegerSkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			if (strings.Contains(line, "<<") || strings.Contains(line, "90071992547"+"40991")) && safeIntegerLiteral.MatchString(line) {
				found = append(found, filepath.ToSlash(rel)+":"+strconv.Itoa(i+1))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestNoSafeIntegerLiteral(t *testing.T) {
	t.Parallel()
	t.Run("the module's Go files hold none", func(t *testing.T) {
		for _, at := range safeIntegerLiterals(t, repoRoot) {
			t.Errorf("%s spells the JSON safe-integer bound; use jsonx.MaxSafeInteger", at)
		}
	})
	t.Run("a shift or the decimal is caught, 2^53 and skipped directories are not", func(t *testing.T) {
		dir := t.TempDir()
		writeSource(t, filepath.Join(dir, "a.go"), "package a\n\nconst x = 1<<"+"53 - 1\n")
		writeSource(t, filepath.Join(dir, "b_test.go"), "package a\n\nconst y = 1 << "+"53\nconst z = 90071992547"+"40991\n")
		writeSource(t, filepath.Join(dir, "c.go"), "package a\n\nconst over = 9007199254740992\nconst w = 1<<530\n")
		writeSource(t, filepath.Join(dir, "d.ts"), "const x = 1<<"+"53;\n")
		for _, skip := range []string{"node_modules", "testdata", ".worktrees"} {
			if err := os.MkdirAll(filepath.Join(dir, skip), 0o750); err != nil {
				t.Fatal(err)
			}
			writeSource(t, filepath.Join(dir, skip, "e.go"), "package e\n\nconst x = 1<<"+"53 - 1\n")
		}
		found := safeIntegerLiterals(t, dir)
		if strings.Join(found, ",") != "a.go:3,b_test.go:3,b_test.go:4" {
			t.Errorf("found %v, want a.go:3, b_test.go:3 and b_test.go:4", found)
		}
	})
}

// keysMount matches a path rooted at /keys, a key mount apart from /data;
// /data/keys and /api/feed/keys do not match.
var keysMount = regexp.MustCompile(`(^|[^\w/.-])/keys\b`)

// TestNoKeysMount: the README, compose file, image and docs name no /keys
// mount and no step that creates a key folder beside ./data.
func TestNoKeysMount(t *testing.T) {
	t.Parallel()
	files := []string{"README.md", "compose.yaml", "Dockerfile", filepath.Join("tests", "image-smoke.conf")}
	for i, f := range files {
		files[i] = filepath.Join(repoRoot, f)
	}
	docs, err := filepath.Glob(filepath.Join(repoRoot, "docs", "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range append(files, docs...) {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if strings.Contains(line, "/keys") && keysMount.MatchString(line) || strings.Contains(line, "mkdir -m 700 keys") {
				t.Errorf("%s:%d names a /keys mount: %s", f, i+1, line)
			}
		}
	}
}
