package cslex

import (
	"errors"
	"strings"
	"testing"
)

// FuzzLex_spans checks that Lex never panics, that a refusal is an *Error
// on a line of the input, and that the tokens of a read file are ordered,
// inside the input, clear of the comments, written as their text where the
// text is the source, and on the line a separate count of line breaks gives.
func FuzzLex_spans(f *testing.F) {
	for _, s := range []string{
		`private static readonly Regex R = new(@"a""b", RegexOptions.IgnoreCase);`,
		"#if DEBUG\nx\n#endif\r\n#region\u2028y",
		`$"{t:hh\'mm}{n:#if}{(a ? b : c)}{'}'}{F("}")}{{x}}"`,
		"/* a */ // b\n@class 0xE+1 .5 1..5 '\\U0001F600' \"\\xD83D\\uDE00\"",
		"List<\n#if X\nint\n#endif\n> L",
		"\uFEFFa\u00a0b\fc\u0085d",
		nested(maxNest), nested(maxNest + 1),
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, src []byte) {
		s, err := Lex(src)
		lines := 1 + breaks(string(src), len(src))
		if err != nil {
			var e *Error
			if !errors.As(err, &e) || e.Line < 1 || e.Line > lines {
				t.Fatalf("refusal %v is not an *Error on a line of the input (%d lines)", err, lines)
			}
			return
		}
		end := 0
		for _, c := range s.Comments {
			if c[0] < end || c[1] <= c[0] || c[1] > len(src) {
				t.Fatalf("comment %v out of order or outside the input", c)
			}
			end = c[1]
		}
		end = 0
		for _, tk := range s.Tokens {
			if tk.Start < end || tk.End <= tk.Start || tk.End > len(src) {
				t.Fatalf("token %+v out of order or outside the input", tk)
			}
			end = tk.End
			for _, c := range s.Comments {
				if tk.Start < c[1] && c[0] < tk.End {
					t.Fatalf("token %+v overlaps comment %v", tk, c)
				}
			}
			raw := string(src[tk.Start:tk.End])
			switch {
			case tk.Kind == Ident && raw != tk.Text && raw != "@"+tk.Text,
				(tk.Kind == Number || tk.Kind == Punct || tk.Kind == Interp) && raw != tk.Text,
				tk.Kind == Directive && raw[0] != '#':
				t.Fatalf("token %+v spans %q", tk, raw)
			}
			if want := 1 + breaks(string(src), tk.Start); tk.Line != want {
				t.Fatalf("token %+v on line %d, want %d", tk, tk.Line, want)
			}
		}
	})
}

// breaks counts the new-line characters that start before off.
func breaks(s string, off int) int {
	n := 0
	for i := 0; i < off && i < len(s); {
		if w := LineBreak(s[i:]); w > 0 {
			n++
			i += w
			continue
		}
		i++
	}
	return n
}

// TestLexStepsGrowLinearly: on inputs built to make a scanner search ahead
// or descend, doubling the input does not more than double the steps.
func TestLexStepsGrowLinearly(t *testing.T) {
	for name, unit := range map[string]string{
		"generic runs":      "a < b < ",
		"delimiters":        "$\"{((((((((((x))))))))))}\" ",
		"nested holes":      nested(maxNest) + " ",
		"open braces":       "{ ( [ ",
		"doubled braces":    `$"{{{{}}}}{x}" `,
		"comments in holes": `$"{/* } */ a // x` + "\n" + `}" `,
		"strings":           `"a\"b" @"c""d" 'e' `,
		"directives":        "#region x\n",
		"numbers and dots":  "1.5e+3 .5 0xE+1 a.b.c ",
	} {
		t.Run(name, func(t *testing.T) {
			small, large := strings.Repeat(unit, 512), strings.Repeat(unit, 1024)
			_, a, errA := lex([]byte(small))
			_, b, errB := lex([]byte(large))
			if errA != nil || errB != nil {
				t.Fatalf("%v, %v", errA, errB)
			}
			if b > 2*a+16 {
				t.Errorf("steps %d at %d bytes, %d at %d bytes: more than double", a, len(small), b, len(large))
			}
		})
	}
	for name, build := range map[string]func(n int) string{
		"one identifier":     func(n int) string { return strings.Repeat("a", n) },
		"one number":         func(n int) string { return strings.Repeat("1", n) + "." + strings.Repeat("2", n) },
		"one hex number":     func(n int) string { return "0x" + strings.Repeat("_", n) + "1" },
		"one string":         func(n int) string { return `"` + strings.Repeat("a", n) + `"` },
		"one verbatim":       func(n int) string { return `@"` + strings.Repeat("a\n", n) + `"` },
		"one comment":        func(n int) string { return "/*" + strings.Repeat("a", n) + "*/" },
		"one hole's depth":   func(n int) string { return `$"{` + strings.Repeat("(", n) + "x" + strings.Repeat(")", n) + `}"` },
		"one format":         func(n int) string { return `$"{x:` + strings.Repeat("a", n) + `}"` },
		"one directive line": func(n int) string { return "#region " + strings.Repeat("a", n) },
	} {
		t.Run(name, func(t *testing.T) {
			_, a, errA := lex([]byte(build(4096)))
			_, b, errB := lex([]byte(build(8192)))
			if errA != nil || errB != nil {
				t.Fatalf("%v, %v", errA, errB)
			}
			if b > 2*a+16 {
				t.Errorf("steps %d, then %d at twice the length: more than double", a, b)
			}
			if b < a+4096 {
				t.Errorf("steps %d, then %d at 4096 more units: the scan is not counted", a, b)
			}
		})
	}
}
