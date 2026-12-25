// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

package extract

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// donor holds each shape a Sonarr donor file uses, with values as the C#
// specification defines them, beside text Parse must skip.
const donor = "using System; using System.Collections.Generic; using System.Text.RegularExpressions; using NzbDrone.Core.Parser;\n" + // line 1
	"// static readonly Regex InLineComment = new Regex(@\"no\");\n" +
	"/* static readonly Regex InBlock = new Regex(@\"no\"); */\n" +
	"public class Parser\n" +
	"{\n" + // line 5
	"    void M(Func<string, string> F, string x) { var s = $\"a {F(\"}\")} \\\"b\\\"\"; var v = $@\"c \"\"{x}\"\"\"; } const int Two = 2;\n" +
	"    private static readonly Regex Verbatim = new Regex(@\"a\"\"b\\d+\", RegexOptions.IgnoreCase | RegexOptions.Compiled);\n" +
	"    private static readonly Regex Regular = new Regex(\"t\\t\\\"q\\\"\\u00e0\\\\d\");\n" +
	"    private static readonly RegexReplace Replace = new RegexReplace(@\"x(?<n>\\d)\", \"${n}-$1$$\", RegexOptions.None);\n" +
	"    private static readonly RegexReplace Empty = new RegexReplace(@\"y\", string.Empty, RegexOptions.IgnoreCase);\n" + // line 10
	"    private static readonly Regex[] Many = new[]\n" +
	"        {\n" +
	"            new Regex(@\"one\"),\n" +
	"            new (@\"two\", RegexOptions.IgnorePatternWhitespace)\n" +
	"        };\n" + // line 15
	"    private static readonly string[] Numbers = new[] { \"zero\", \"one\" };\n" +
	"    private static readonly Dictionary<string, int> Map = new(StringComparer.OrdinalIgnoreCase) { { \"a\", 1 }, { \"b\", 2 } };\n" +
	"    private static readonly Dictionary<string, int> Months = new()\n" +
	"        {\n" +
	"            { \"jan\", 1 },\n" + // line 20
	"            { \"feb\", Two },\n" +
	"        };\n" +
	"    public IDictionary<char, string> Provide()\n" +
	"    {\n" + // line 25
	"        return new Dictionary<char, string>\n" +
	"        {\n" +
	"            {'\\u00C1', \"A\"}, {'\\'', \"q\"},\n" +
	"            {'ð', \"d\"}, {'x', \"\"}\n" +
	"        };\n" + // line 30
	"    }\n" +
	"}\n"

func TestParse(t *testing.T) {
	got, err := Parse([]byte(donor))
	if err != nil {
		t.Fatal(err)
	}
	str := func(s string) *string { return &s }
	want := map[string]Decl{
		"Verbatim": {Line: 7, Regexes: []Regex{{Pattern: `a"b\d+`, Options: []string{"IgnoreCase", "Compiled"}, Line: 7}}},
		"Regular":  {Line: 8, Regexes: []Regex{{Pattern: "t\t\"q\"\u00e0\\d", Line: 8}}},
		"Replace":  {Line: 9, Regexes: []Regex{{Pattern: `x(?<n>\d)`, Replacement: str("${n}-$1$$"), Options: []string{"None"}, Line: 9}}},
		"Empty":    {Line: 10, Regexes: []Regex{{Pattern: "y", Replacement: str(""), Options: []string{"IgnoreCase"}, Line: 10}}},
		"Many":     {Line: 11, Regexes: []Regex{{Pattern: "one", Line: 13}, {Pattern: "two", Options: []string{"IgnorePatternWhitespace"}, Line: 14}}},
		"Numbers":  {Line: 16, Strings: []string{"zero", "one"}},
		"Map":      {Line: 17, Strings: []string{"a", "b"}, Values: []string{"1", "2"}, Dict: true, Fold: true},
		"Months":   {Line: 18, Strings: []string{"jan", "feb"}, Values: []string{"1", "Two"}, Dict: true},
		"Provide":  {Line: 23, Strings: []string{"\u00c1", "'", "ð", "x"}, Values: []string{"A", "q", "d", ""}, Dict: true, Chars: true},
	}
	if len(got) != len(want) {
		t.Errorf("declarations %v, want %d", slices.Sorted(maps.Keys(got)), len(want))
	}
	for name, w := range want {
		g, ok := got["Parser."+name]
		if !ok {
			t.Errorf("%s: missing", name)
			continue
		}
		if g.Line != w.Line || !slices.Equal(g.Strings, w.Strings) || !slices.Equal(g.Values, w.Values) || g.Dict != w.Dict || g.Fold != w.Fold || g.Chars != w.Chars || !slices.EqualFunc(g.Regexes, w.Regexes, sameRegex) {
			t.Errorf("%s: got %+v, want %+v", name, g, w)
		}
	}
}

func sameRegex(a, b Regex) bool {
	return a.Pattern == b.Pattern && a.Line == b.Line && slices.Equal(a.Options, b.Options) &&
		(a.Replacement == nil) == (b.Replacement == nil) && (a.Replacement == nil || *a.Replacement == *b.Replacement)
}

// provide opens the one provider form Parse reads, up to its entries.
const provide = `public IDictionary<char, string> Provide() { return new Dictionary<char, string> `

// TestParseRefuses: a declaration of a read type the table cannot express,
// and a Provide of any other form, is an error, never skipped.
func TestParseRefuses(t *testing.T) {
	for name, src := range map[string]string{
		"pattern variable":  `static readonly Regex R = new Regex(Pattern);`,
		"evaluator":         `static readonly RegexReplace R = new RegexReplace(@"x", m => "y", RegexOptions.None);`,
		"match timeout":     `static readonly Regex R = new Regex(@"x", RegexOptions.None, TimeSpan.FromSeconds(1));`,
		"options variable":  `static readonly Regex R = new Regex(@"x", Options);`,
		"no new":            `static readonly string[] R = Other;`,
		"open verbatim":     `static readonly Regex R = new Regex(@"x);`,
		"declared twice":    `static readonly Regex R = new Regex(@"x"); static readonly Regex R = new Regex(@"y");`,
		"unknown escape":    `static readonly Regex R = new Regex("\q");`,
		"mixed array items": `static readonly string[] R = new[] { "a", new Regex(@"b") };`,
		"derived array":     `static readonly Regex[] R = new DerivedRegex[] { new Regex(@"b") };`,
		"string array type": `static readonly Regex[] R = new string[] { new Regex(@"b") };`,
		"replace array":     `static readonly Regex[] R = new RegexReplace[] { new Regex(@"b") };`,
		"seeded dictionary": `static readonly Dictionary<string, int> R = new (Existing) { { "a", 1 } };`,
		"other comparer":    `static readonly Dictionary<string, int> R = new (StringComparer.Ordinal) { { "a", 1 } };`,
		"entry without ,":   `static readonly Dictionary<string, int> R = new () { { "a" } };`,
		"key added twice":   `static readonly Dictionary<string, int> R = new () { { "a", 1 }, { "a", 2 } };`,
		"folded key twice":  `static readonly Dictionary<string, int> R = new (StringComparer.OrdinalIgnoreCase) { { "a", 1 }, { "A", 2 } };`,
		"char key twice":    provide + `{ {'a', "b"}, {'a', "c"} }; }`,
		"string char key":   provide + `{ {"a", "b"} }; }`,
		"value not literal": provide + `{ {'a', B} }; }`,
		"value and more":    provide + `{ {'a', "b" + "c"} }; }`,
		"rune past the BMP": provide + `{ {'😀', "b"} }; }`,
		"surrogate escape":  provide + `{ {'\uD800', "b"} }; }`,
		"two chars":         provide + `{ {'ab', "b"} }; }`,
		"other key type":    `public IDictionary<char, string> Provide() { return new Dictionary<string, string> { {"a", "b"} }; }`,
		"other return type": `public Dictionary<char, string> Provide() { return new Dictionary<char, string> { {'a', "b"} }; }`,
		"not public":        `IDictionary<char, string> Provide() { return new Dictionary<char, string> { {'a', "b"} }; }`,
		"expression body":   `public IDictionary<char, string> Provide() => new Dictionary<char, string> { {'a', "b"} };`,
		"more after return": provide + `{ {'a', "b"} }; Log(); }`,
		"a second Provide":  provide + `{ {'a', "b"} }; } IDictionary<char, string> IDiacriticProvider.Provide() => new Dictionary<char, string>();`,
		"conditional code":  "#if DEBUG\nstatic readonly Regex R = new Regex(@\"x\");\n#endif\n",
		"raw string":        "static string S = \"\"\"\"\nstatic readonly Regex R = new Regex(@\"x\");\n\"\"\"\";\n",
		"interpolated raw":  "static string S = $\"\"\"\"\nstatic readonly Regex R = new Regex(@\"x\");\n\"\"\"\";\n",
		"three-quote raw":   "static string S = \"\"\"x\"\"\"; static readonly Regex R = new Regex(@\"x\");",
		"raw in a hole":     "static string S = $\"{F(\"\"\"x\"\"\")}\"; static readonly Regex R = new Regex(@\"x\");",
	} {
		if _, err := Parse([]byte(inType(src))); err == nil {
			t.Errorf("%s: Parse accepted %s", name, src)
		}
	}
}

// inType puts src in a class P, its first line on P's line, so the
// declarations in it are members and keep their line numbers.
func inType(src string) string { return "class P { " + src + "\n}\n" }

// TestParseRefusesWithAReason: the separator, argument and option rules,
// nested arrays and a conditional directive anywhere are refused at their
// line, with fixed words.
func TestParseRefusesWithAReason(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"dictionary entries with no comma", "static readonly Dictionary<string, int> R = new()\n{\n    { \"a\", 1 }\n    { \"b\", 2 }\n};", "line 4: want , or } after a dictionary entry"},
		{"a dangling option bar", `static readonly Regex R = new Regex(@"x", RegexOptions.None |);`, "line 1: the options are not RegexOptions members joined by |"},
		{"an options operator that is not |", `static readonly Regex R = new Regex("x", RegexOptions.None & RegexOptions.IgnoreCase);`, "line 1: an options expression that is not read"},
		{"a comma after the last argument", `static readonly Regex R = new Regex("x",);`, "line 1: an empty argument"},
		{"two commas", `static readonly Regex R = new Regex("x",, RegexOptions.None);`, "line 1: an empty argument"},
		{"a nested array", `static readonly Regex[] R = new[] { new[] { new Regex("x") } };`, "line 1: an unsupported array item"},
		{"a dictionary in an array", `static readonly Regex[] R = new[] { new Dictionary<string, int>() };`, "line 1: an unsupported array item"},
		{"a conditional directive far from any declaration", "static readonly Regex R = new Regex(@\"x\");\nvoid M()\n{\n#if DEBUG\n    Log();\n#endif\n}\n", "line 4: conditional compilation is not read"},
		{"a name declared twice", "static readonly Regex R = new Regex(@\"x\");\nstatic readonly Regex R = new Regex(@\"y\");", "line 2: a name declared twice"},
		{"an unsupported constructor", "\nstatic readonly Regex R = new Other(@\"x\");", "line 2: an unsupported constructor"},
		{"a comparer written as a string", `static readonly Dictionary<string, int> R = new("StringComparer.OrdinalIgnoreCase") { { "a", 1 } };`, "line 1: a dictionary takes no argument or only StringComparer.OrdinalIgnoreCase"},
		{"an empty dictionary value", `static readonly Dictionary<string, int> R = new() { { "a", } };`, "line 1: an empty dictionary value"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse([]byte(inType(c.src)))
			if err == nil || err.Error() != c.want {
				t.Errorf("Parse = %v, want %q", err, c.want)
			}
		})
	}
	for _, c := range []struct{ name, src, want string }{
		{"a using alias of a name the grammar reads", "using Regex = Other.Regex;\nclass P { static readonly Regex R = new Regex(@\"x\"); }", "line 1: a using alias of a name the reader interprets"},
		{"an unsafe using alias", "global using unsafe RegexOptions = Other;\nclass P { static readonly Regex R = new Regex(@\"x\"); }", "line 1: a using alias of a name the reader interprets"},
		{"a field outside every type", `static readonly Regex R = new Regex(@"x");`, "line 1: a statement or member outside a type"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse([]byte(c.src))
			if err == nil || err.Error() != c.want {
				t.Errorf("Parse = %v, want %q", err, c.want)
			}
		})
	}
}

// TestParseReadsPastHoles: a } or a quote in a character literal inside an
// interpolation hole neither ends the hole nor hides a declaration after it.
func TestParseReadsPastHoles(t *testing.T) {
	src := "string A() => $\"{'}'}\";\nstring B() => $\"{'\"'}\";\nstatic readonly Regex R = new Regex(@\"x\");\n"
	got, err := Parse([]byte(inType(src)))
	if r := got["P.R"]; err != nil || r.Line != 3 || len(r.Regexes) != 1 || r.Regexes[0].Pattern != "x" {
		t.Errorf("Parse = %+v, %v", got, err)
	}
}

// TestRenderRefuses: Render writes only the options and template forms the
// reader runs.
func TestRenderRefuses(t *testing.T) {
	render := func(r Regex) error {
		_, err := Render(&Table{
			Decls:  map[string]map[string]Decl{"P.cs": {"P.R": {Name: "R", Regexes: []Regex{r}}}},
			Var:    "tbl",
			Set:    "SetX",
			Commit: "c0",
			Fields: []Field{{Go: "f", File: "P.cs", Owner: "P", Decl: "R", Shape: One}},
		})
		return err
	}
	tmpl := func(s string) Regex { return Regex{Pattern: "x", Replacement: &s} }
	for name, r := range map[string]Regex{
		"Multiline":     {Pattern: "x", Options: []string{"Multiline"}},
		"$+":            tmpl("a$+"),
		"$`":            tmpl("$`"),
		"${unclosed":    tmpl("${n"),
		"${not-a-name}": tmpl("${a-b}"),
	} {
		if err := render(r); err == nil {
			t.Errorf("%s: Render accepted %+v", name, r)
		}
	}
	for name, r := range map[string]Regex{
		"IgnoreCase":    {Pattern: "x", Options: []string{"IgnoreCase", "Compiled"}},
		"named, number": tmpl("${n}-$1$$"),
		"literal":       tmpl("plain"),
	} {
		if err := render(r); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestRender writes the table's set, and a pattern as a raw string with its
// donor line.
func TestRender(t *testing.T) {
	out, err := Render(&Table{
		Decls:  map[string]map[string]Decl{"P.cs": {"P.R": {Name: "R", Line: 3, Regexes: []Regex{{Pattern: `a"b\d`, Line: 3}}}}},
		Var:    "tbl",
		Set:    "SetX",
		Commit: "c0",
		Fields: []Field{{Go: "f", File: "P.cs", Owner: "P", Decl: "R", Shape: One}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"set:    SetX,", "f: pattern{line: 3, expr: `a\"b\\d`},"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %s:\n%s", want, out)
		}
	}
}

// TestRenderDictionaries: an ordinal dictionary of decimal int literals
// renders as a map, an OrdinalIgnoreCase one only as its keys, which the
// reader lower-cases, and a provider's char dictionary as a rune map, one
// entry a line; each refuses the others' shapes.
func TestRenderDictionaries(t *testing.T) {
	render := func(d Decl, shape Shape) (string, error) {
		out, err := Render(&Table{
			Decls:  map[string]map[string]Decl{"P.cs": {"P.R": d}},
			Var:    "tbl",
			Set:    "SetX",
			Commit: "c0",
			Fields: []Field{{Go: "f", File: "P.cs", Owner: "P", Decl: "R", Shape: shape}},
		})
		return string(out), err
	}
	months := Decl{Strings: []string{"jan", "feb"}, Values: []string{"1", "2"}, Dict: true}
	folded := Decl{Strings: []string{".mkv"}, Values: []string{"Quality.Unknown"}, Dict: true, Fold: true}
	chars := Decl{Strings: []string{"\u00c1", "'", "x"}, Values: []string{"A", "q", ""}, Dict: true, Chars: true}
	for _, tc := range []struct {
		d     Decl
		shape Shape
		want  string
	}{
		{months, IntMap, `f: map[string]int{"jan": 1, "feb": 2},`},
		{folded, Strings, `f: []string{".mkv"},`},
		{chars, RuneMap, "f: map[rune]string{\n\t\t'Á':  \"A\",\n\t\t'\\'': \"q\",\n\t\t'x':  \"\",\n\t},"},
	} {
		if out, err := render(tc.d, tc.shape); err != nil || !strings.Contains(out, tc.want) {
			t.Errorf("%+v: %v, output lacks %s:\n%s", tc.d, err, tc.want, out)
		}
	}
	for name, tc := range map[string]struct {
		d     Decl
		shape Shape
	}{
		"folded as a map":     {folded, IntMap},
		"ordinal as keys":     {months, Strings},
		"chars as an int map": {Decl{Strings: []string{"a"}, Values: []string{"1"}, Dict: true, Chars: true}, IntMap},
		"chars as keys":       {chars, Strings},
		"strings as runes":    {months, RuneMap},
		"a name as the value": {Decl{Strings: []string{"jan"}, Values: []string{"One"}, Dict: true}, IntMap},
		"a padded int":        {Decl{Strings: []string{"jan"}, Values: []string{"01"}, Dict: true}, IntMap},
	} {
		if _, err := render(tc.d, tc.shape); err == nil {
			t.Errorf("%s: Render accepted it", name)
		}
	}
	parsed, err := Parse([]byte(inType(`static readonly Dictionary<string, int> R = new() { { "jan", "1" }, { "feb", '2' } };`)))
	if err != nil {
		t.Fatal(err)
	}
	if d := parsed["P.R"]; !slices.Equal(d.Values, []string{`"1"`, "'2'"}) {
		t.Errorf("literal values %q, want them in their quotes", d.Values)
	} else if _, err := render(d, IntMap); err == nil {
		t.Error("an int map of string and char literals: Render accepted it")
	}
}

// TestRenderMarked writes a report pattern's marked copy with its sites, and
// refuses one compiled with IgnorePatternWhitespace.
func TestRenderMarked(t *testing.T) {
	render := func(opts ...string) (string, error) {
		out, err := Render(&Table{
			Decls:   map[string]map[string]Decl{"P.cs": {"P.R": {Name: "R", Regexes: []Regex{{Pattern: `S(?<season>\d)`, Line: 3, Options: opts}}}}},
			Var:     "tbl",
			Set:     "SetX",
			Commit:  "c0",
			Markers: map[string]string{`S(?<season>\d)`: `«S»(?<season>\d)`},
			Numbers: []string{"season"},
			Fields:  []Field{{Go: "f", File: "P.cs", Owner: "P", Decl: "R", Shape: ManyMarked}},
		})
		return string(out), err
	}
	out, err := render("IgnoreCase")
	if err != nil {
		t.Fatal(err)
	}
	if want := "marked: `(?<_m0>S)(?<season>\\d)`, spells: []string{\"\"}, sites: []site{{group: \"season\", chain: []int{0}}}"; !strings.Contains(out, want) {
		t.Errorf("output lacks %s:\n%s", want, out)
	}
	if _, err := render("IgnorePatternWhitespace"); err == nil {
		t.Error("a marked pattern with IgnorePatternWhitespace was accepted")
	}
}

// TestParseKeysByOwner: each declaration is keyed by the namespace and type
// that declare it, so a same-named field of a nested or another type is
// never the one a table field names, and the provider is its type's.
func TestParseKeysByOwner(t *testing.T) {
	src := "using System.Collections.Generic;\nusing System.Text.RegularExpressions;\nnamespace N;\n" +
		"public class Parser\n" +
		"{\n" +
		"    public static bool operator ==(Parser a, Parser b) { return true; }\n" +
		"    public static bool operator !=(Parser a, Parser b) { return false; }\n" +
		"    private static readonly Regex R = new Regex(@\"primary\");\n" +
		"    private static class Helper\n" +
		"    {\n" +
		"        private static readonly Regex R = new Regex(@\"helper\");\n" +
		"        private static readonly Regex HelperOnly = new Regex(@\"helper only\");\n" +
		"    }\n" +
		"}\n" +
		"public class Other\n" +
		"{\n" +
		"    private static readonly Regex Moved = new Regex(@\"other\");\n" +
		"    " + provide + "{ {'a', \"b\"} }; }\n" +
		"}\n" +
		"file static class Parser2\n" +
		"{\n" +
		"    private static readonly Regex R = new Regex(@\"file-local\");\n" +
		"}\n"
	got, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"N.Parser.R": "primary", "N.Parser+Helper.R": "helper", "N.Parser+Helper.HelperOnly": "helper only", "N.Other.Moved": "other", "N.file:Parser2.R": "file-local"}
	for key, pattern := range want {
		if r := got[key].Regexes; len(r) != 1 || r[0].Pattern != pattern {
			t.Errorf("%s: %+v, want %q", key, got[key], pattern)
		}
	}
	if _, ok := got["N.Other.Provide"]; !ok || len(got) != len(want)+1 {
		t.Errorf("keys %v, want %v and N.Other.Provide", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
	}
	for name, f := range map[string]Field{
		"a nested helper's field under the outer type": {Go: "f", File: "P.cs", Owner: "N.Parser", Decl: "HelperOnly", Shape: One},
		"a field moved to another type":                {Go: "f", File: "P.cs", Owner: "N.Parser+Helper", Decl: "Moved", Shape: One},
	} {
		if _, err := Render(&Table{Decls: map[string]map[string]Decl{"P.cs": got}, Var: "tbl", Set: "SetX", Commit: "c0", Fields: []Field{f}}); err == nil || !strings.Contains(err.Error(), "declares no "+f.Decl+" in "+f.Owner) {
			t.Errorf("%s: Render = %v", name, err)
		}
	}
}

func TestParseKeepsTheTypeBoundary(t *testing.T) {
	src := "using System.Text.RegularExpressions;\nclass N\n{\n    public class Parser\n    {\n        private static readonly Regex R = new Regex(@\"nested\");\n    }\n}\n"
	got, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if r := got["N+Parser.R"].Regexes; len(r) != 1 || r[0].Pattern != "nested" || len(got) != 1 {
		t.Errorf("keys %v, want N+Parser.R only", slices.Sorted(maps.Keys(got)))
	}
	f := Field{Go: "f", File: "Parser.cs", Owner: "N.Parser", Decl: "R", Shape: One}
	if _, err := Render(&Table{Decls: map[string]map[string]Decl{"Parser.cs": got}, Var: "tbl", Set: "SetX", Commit: "c0", Fields: []Field{f}}); err == nil || !strings.Contains(err.Error(), "declares no R in N.Parser") {
		t.Errorf("Render = %v, want no R in N.Parser", err)
	}
}

func TestParseReadsModifiersInAnyOrder(t *testing.T) {
	src := "using System.Text.RegularExpressions;\nnamespace N;\npublic class Parser\n{\n" +
		"    private readonly static Regex A = new Regex(@\"a\");\n" +
		"    readonly private static Regex B = new Regex(@\"b\");\n" +
		"    private static Regex C = new Regex(@\"c\");\n" +
		"    private readonly Regex D = new Regex(@\"d\");\n" +
		"}\n"
	got, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, []string{"N.Parser.A", "N.Parser.B"}) {
		t.Errorf("keys %v, want N.Parser.A and N.Parser.B", keys)
	}
}

// TestParseFileLocalTypeIsNoOwner: a file-local type (C# 11) of the owner's
// name, in a file while the owner itself moved to another, is never the
// table field's declaration.
func TestParseFileLocalTypeIsNoOwner(t *testing.T) {
	src := "using System.Text.RegularExpressions;\nnamespace N;\nfile static class Parser\n{\n    private static readonly Regex R = new Regex(@\"helper\");\n}\n"
	got, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	f := Field{Go: "f", File: "Parser.cs", Owner: "N.Parser", Decl: "R", Shape: One}
	if _, err := Render(&Table{Decls: map[string]map[string]Decl{"Parser.cs": got}, Var: "tbl", Set: "SetX", Commit: "c0", Fields: []Field{f}}); err == nil || !strings.Contains(err.Error(), "declares no R in N.Parser") {
		t.Errorf("Render = %v, want no R in N.Parser (keys %v)", err, slices.Sorted(maps.Keys(got)))
	}
}
