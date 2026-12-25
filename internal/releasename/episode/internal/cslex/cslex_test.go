package cslex

import (
	"slices"
	"strings"
	"testing"
)

// tok is a token's kind and text, the part of a token most rows check.
type tok struct {
	text string
	kind Kind
}

func kinds(t *testing.T, src string) []tok {
	t.Helper()
	s, err := Lex([]byte(src))
	if err != nil {
		t.Fatalf("Lex(%q): %v", src, err)
	}
	out := make([]tok, len(s.Tokens))
	for i, x := range s.Tokens {
		out[i] = tok{kind: x.Kind, text: x.Text}
	}
	return out
}

func ident(s string) tok  { return tok{kind: Ident, text: s} }
func num(s string) tok    { return tok{kind: Number, text: s} }
func str(s string) tok    { return tok{kind: String, text: s} }
func chr(s string) tok    { return tok{kind: Char, text: s} }
func interp(s string) tok { return tok{kind: Interp, text: s} }
func punct(s string) tok  { return tok{kind: Punct, text: s} }
func dir(s string) tok    { return tok{kind: Directive, text: s} }

// TestLexTokens checks each rule's tokens on sources whose reading the C#
// specification fixes.
func TestLexTokens(t *testing.T) {
	for _, c := range []struct {
		name, src string
		want      []tok
	}{
		{"a leading byte order mark is skipped", "\uFEFFa", []tok{ident("a")}},
		{"Unicode spacing separates tokens", "a\u00a0\v\f\tb\u3000c", []tok{ident("a"), ident("b"), ident("c")}},
		{"comments are dropped", "a // x \"\nb /* y\n ' */ c", []tok{ident("a"), ident("b"), ident("c")}},
		{"a directive line is one token", " \t#  region R \"x\nA\n#endregion", []tok{dir("region"), ident("A"), dir("endregion")}},
		{"a form feed after # starts a directive", "#\fif X\n#endif", []tok{dir("if"), dir("endif")}},
		{"a # after code is punctuation", "a #if", []tok{ident("a"), punct("#"), ident("if")}},
		{"a # after a comment is punctuation", "/* c */ #if", []tok{punct("#"), ident("if")}},
		{"a directive inside generic arguments", "List<\n#if X\nint\n#endif\n> L", []tok{ident("List"), punct("<"), dir("if"), ident("int"), dir("endif"), punct(">"), ident("L")}},
		{"identifiers take Unicode letters, digits, connectors and marks", "_a é ǅ Ⅻ a1 a_b e\u0301 a\u203fb", []tok{ident("_a"), ident("é"), ident("ǅ"), ident("Ⅻ"), ident("a1"), ident("a_b"), ident("e\u0301"), ident("a\u203fb")}},
		{"dots and generic arguments are their own tokens", "HashSet<string> RegexOptions.IgnoreCase", []tok{ident("HashSet"), punct("<"), ident("string"), punct(">"), ident("RegexOptions"), punct("."), ident("IgnoreCase")}},
		{"numbers", "0x_1Fu 0B1_0 1__000 1.5e-3f .5 2UL 3lu 4m 6E+2 7d", []tok{num("0x_1Fu"), num("0B1_0"), num("1__000"), num("1.5e-3f"), num(".5"), num("2UL"), num("3lu"), num("4m"), num("6E+2"), num("7d")}},
		{"a suffix only where its literal takes one", "0b10f 1.5u 0x1Fm", []tok{num("0b10"), ident("f"), num("1.5"), ident("u"), num("0x1F"), ident("m")}},
		{"a hex number takes no exponent", "0xE+1", []tok{num("0xE"), punct("+"), num("1")}},
		{"a dot before a name or a dot", "a.b 1.ToString 1..5", []tok{ident("a"), punct("."), ident("b"), num("1"), punct("."), ident("ToString"), num("1"), punct("."), punct("."), num("5")}},
		{"simple escapes", `"\'\"\\\0\a\b\f\n\r\t\v"`, []tok{str("'\"\\\x00\a\b\f\n\r\t\v")}},
		{"hex escapes take one to four digits", `"\x4|\x41|\x041|\x00411"`, []tok{str("\x04|A|A|A1")}},
		{"Unicode escapes", `"\u00e9\U0001F600"`, []tok{str("é😀")}},
		{"a surrogate pair from any escapes is one character", `"\xD83D\uDE00\uD83D\xDE00"`, []tok{str("😀😀")}},
		{"a verbatim string keeps backslashes and line breaks", "@\"a\"\"b\\d\n c\"", []tok{str("a\"b\\d\n c")}},
		{"a verbatim string's doubled quotes are no raw string", `@"""x"""`, []tok{str(`"x"`)}},
		{"character literals", `'a' '\'' '\x41' '\u00e9' 'é' '"' '}'`, []tok{chr("a"), chr("'"), chr("A"), chr("é"), chr("é"), chr(`"`), chr("}")}},
		{"an interpolated string is one token, holes and all", `$"tt{id.Replace("tt", "").PadLeft(7, '0')}{{x}}{new[] { "}" }.Length}"`, []tok{interp(`$"tt{id.Replace("tt", "").PadLeft(7, '0')}{{x}}{new[] { "}" }.Length}"`)}},
		{"a format is text: an escaped apostrophe", `$"{t:hh\'mm}"`, []tok{interp(`$"{t:hh\'mm}"`)}},
		{"a format is text: a quoted colon", `$"{t:hh':'mm}"`, []tok{interp(`$"{t:hh':'mm}"`)}},
		{"a format is text: #if", `$"{n:#if}"`, []tok{interp(`$"{n:#if}"`)}},
		{"a format is text: commas and hashes", `$"{n:#,##0}"`, []tok{interp(`$"{n:#,##0}"`)}},
		{"a format ends at its first }", `$"{x:a}}}"`, []tok{interp(`$"{x:a}}}"`)}},
		{"a verbatim format may span lines", "$@\"{x:a\nb}\"", []tok{interp("$@\"{x:a\nb}\"")}},
		{"parenthesized colons stay in the code", `$"{(a ? b : c)}{(global::X.Y)}"`, []tok{interp(`$"{(a ? b : c)}{(global::X.Y)}"`)}},
		{"a brace or a quote in a character in a hole", `$"{'}'}{'"'}"`, []tok{interp(`$"{'}'}{'"'}"`)}},
		{"escapes in an interpolated string's text and in a hole's literals are read", `$"\u00e9{F("\u00e9", '\u00e9')}"`, []tok{interp(`$"\u00e9{F("\u00e9", '\u00e9')}"`)}},
		{"a comment in a hole", "$\"{/* } \" */ x // }\n}\" y", []tok{interp("$\"{/* } \" */ x // }\n}\""), ident("y")}},
		{"a verbatim interpolated string", `$@"c ""{x}""" @$"d{y}"`, []tok{interp(`$@"c ""{x}"""`), interp(`@$"d{y}"`)}},
		{"a verbatim identifier", "@class @Name", []tok{ident("class"), ident("Name")}},
		{"other runes are punctuation", "a€;", []tok{ident("a"), punct("€"), punct(";")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := kinds(t, c.src); !slices.Equal(got, c.want) {
				t.Errorf("Lex(%q) = %v, want %v", c.src, got, c.want)
			}
		})
	}
}

// TestLexRefuses checks that each construct the rules do not read is
// refused with its line and fixed words.
func TestLexRefuses(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"invalid UTF-8", "a\n\xff", "line 2: the file is not UTF-8"},
		{"an unterminated comment", "a\n/* x", "line 2: unterminated comment"},
		{"an unknown directive", "#ifdef X", "line 1: a directive that is not read"},
		{"a directive with no name", "#\n", "line 1: a directive that is not read"},
		{"a formatting character in an identifier", "Test\u200dCase", "line 1: a formatting character in code is not read"},
		{"a Unicode escape that starts an identifier", `\u0054estCase`, "line 1: a Unicode escape in an identifier is not read"},
		{"a Unicode escape inside an identifier", `Test\u0043ase`, "line 1: a Unicode escape in an identifier is not read"},
		{"a Unicode escape after @", `@\u0054estCase`, "line 1: a Unicode escape in an identifier is not read"},
		{"a formatting character in a hole's identifier", "$\"{Ca\u200dses[0]}\"", "line 1: a formatting character in code is not read"},
		{"a Unicode escape in a hole's identifier", `$"{C\u0061ses[0]}"`, "line 1: a Unicode escape in an identifier is not read"},
		{"a formatting character in a nested hole", "$\"{$\"{a\u200db}\"}\"", "line 1: a formatting character in code is not read"},
		{"an escape that is not C#'s", `"\q"`, "line 1: an escape that is not read"},
		{"a short Unicode escape", `"\u00e"`, "line 1: an escape that is not read"},
		{"a hex escape with no digit", `"\xg"`, "line 1: an escape that is not read"},
		{"a lone high surrogate", `"\uD83D"`, "line 1: a string holds a lone surrogate"},
		{"a lone low surrogate", `"\uDE00x"`, "line 1: a string holds a lone surrogate"},
		{"a high surrogate before another one", `"\uD83D\uD83D\uDE00"`, "line 1: a string holds a lone surrogate"},
		{"an escape past U+10FFFF", `"\U00110000"`, "line 1: an escape past U+10FFFF"},
		{"a line feed in a regular string", "\"a\nb\"", "line 1: a regular string holds a line break"},
		{"a carriage return in a regular string", "\"a\rb\"", "line 1: a regular string holds a line break"},
		{"U+2028 in a regular string", "x\n\"a\u2028b\"", "line 2: a regular string holds a line break"},
		{"an unterminated string", `"abc`, "line 1: unterminated string"},
		{"an unterminated verbatim string", `@"abc`, "line 1: unterminated verbatim string"},
		{"a UTF-8 string", `"x"u8`, "line 1: UTF-8 string literals are not read"},
		{"a UTF-8 verbatim string", `@"x"U8`, "line 1: UTF-8 string literals are not read"},
		{"a raw string", `"""x"""`, "line 1: raw string literals are not read"},
		{"an interpolated raw string", `$"""x"""`, "line 1: raw string literals are not read"},
		{"a raw string with two dollars", `$$"x"`, "line 1: raw string literals are not read"},
		{"a character past U+FFFF", `'😀'`, "line 1: a character literal that is not one UTF-16 unit"},
		{"an escaped character past U+FFFF", `'\U0001F600'`, "line 1: a character literal that is not one UTF-16 unit"},
		{"a surrogate character", `'\uD800'`, "line 1: a character literal that is not one UTF-16 unit"},
		{"an empty character literal", `''`, "line 1: a character literal holds no character"},
		{"two characters", `'ab'`, "line 1: unterminated character literal"},
		{"a lone } in an interpolated string", `$"a}b"`, "line 1: an interpolated string holds a lone }"},
		{"a { in a format", `$"{x:{}"`, "line 1: an interpolation format holds a { or a quote"},
		{"a doubled { in a format", `$"{x:{{a}"`, "line 1: an interpolation format holds a { or a quote"},
		{"a hex literal with no digits", "0x", "line 1: a numeric literal with no digits"},
		{"a binary literal with no digits", "0b_", "line 1: a numeric literal with no digits"},
		{"a quote in a format", `$"{x:a"b}"`, "line 1: an interpolation format holds a { or a quote"},
		{"a } after a format's end", `$"{x:a}}b}"`, "line 1: an interpolated string holds a lone }"},
		{"an escape that yields a brace in a format", `$"{x:\x7B}"`, "line 1: an escape in an interpolated string yields a brace"},
		{"an escape that yields a brace in an interpolated string's text", `$"a\u007Db"`, "line 1: an escape in an interpolated string yields a brace"},
		{"a UTF-8 string in a hole", `$"{F("x"u8)}"`, "line 1: UTF-8 string literals are not read"},
		{"a UTF-8 verbatim string in a hole", `$"{F(@"x"U8)}"`, "line 1: UTF-8 string literals are not read"},
		{"a digit run that ends in _", "1_", "line 1: a numeric literal whose digits end in _"},
		{"a hex digit run that ends in _", "0x1F_u", "line 1: a numeric literal whose digits end in _"},
		{"a fraction that ends in _", "1.5_", "line 1: a numeric literal whose digits end in _"},
		{"a line break in a regular string's format", "$\"{x:a\nb}\"", "line 1: a regular string holds a line break"},
		{"a line break in a regular interpolated string's text", "$\"a\nb\"", "line 1: a regular string holds a line break"},
		{"a hole's delimiters do not match", `$"{(]}"`, "line 1: an interpolation hole's delimiters do not match"},
		{"a hole closes a delimiter it did not open", `$"{)}"`, "line 1: an interpolation hole's delimiters do not match"},
		{"a raw string in a hole", `$"{F("""x""")}"`, "line 1: raw string literals are not read"},
		{"a string in a hole that does not end", `$"{x"`, "line 1: unterminated string"},
		{"an unterminated hole", "$\"{x\n", "line 1: unterminated interpolation hole"},
		{"an unterminated interpolated string", `$"abc`, "line 1: unterminated interpolated string"},
		{"holes nested past the bound", nested(maxNest + 1), "line 1: interpolated strings nest too deep"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := Lex([]byte(c.src))
			if err == nil || err.Error() != c.want {
				t.Errorf("Lex(%q) = %v, want %q", c.src, err, c.want)
			}
		})
	}
}

// nested is n interpolated strings, each in the hole of the one before.
func nested(n int) string { return strings.Repeat(`$"{`, n) + "x" + strings.Repeat(`}"`, n) }

func TestLexNestsToTheBound(t *testing.T) {
	src := nested(maxNest)
	if got := kinds(t, src); !slices.Equal(got, []tok{interp(src)}) {
		t.Errorf("got %v", got)
	}
}

// TestLexLines checks that every C# new-line character starts a line, CR LF
// counting as one.
func TestLexLines(t *testing.T) {
	src := "a\rb\r\nc\u0085d\u2028e\u2029f\ng @\"h\ni\" j /* \r\n */ k\n#region\nl"
	s, err := Lex([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var got []int
	for _, x := range s.Tokens {
		got = append(got, x.Line)
	}
	if want := []int{1, 2, 3, 4, 5, 6, 7, 7, 8, 9, 10, 11}; !slices.Equal(got, want) {
		t.Errorf("lines %v, want %v", got, want)
	}
	for i, x := range s.Tokens {
		raw := src[x.Start:x.End]
		if x.Kind == Ident && raw != x.Text {
			t.Errorf("token %d spans %q, its text is %q", i, raw, x.Text)
		}
	}
}

func TestLineBreak(t *testing.T) {
	for _, c := range []struct {
		name, s string
		want    int
	}{
		{"CR LF", "\r\nx", 2},
		{"CR", "\rx", 1},
		{"LF", "\nx", 1},
		{"next line", "\u0085x", 2},
		{"line separator", "\u2028x", 3},
		{"paragraph separator", "\u2029x", 3},
		{"a break later", "x\n", 0},
		{"nothing", "", 0},
		{"a neighbour of U+2028", "\u2027", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := LineBreak(c.s); got != c.want {
				t.Errorf("LineBreak(%q) = %d, want %d", c.s, got, c.want)
			}
		})
	}
}

func TestLexSpans(t *testing.T) {
	src := "a /* b */ // c\n@d \"e\""
	s, err := Lex([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if want := [][2]int{{2, 9}, {10, 14}}; !slices.Equal(s.Comments, want) {
		t.Errorf("comments %v, want %v", s.Comments, want)
	}
	if d := s.Tokens[1]; src[d.Start:d.End] != "@d" || !d.Verbatim || d.Keyword("d") || !d.Is(Ident, "d") {
		t.Errorf("verbatim token %+v", d)
	}
	if e := s.Tokens[2]; src[e.Start:e.End] != `"e"` {
		t.Errorf("string token spans %q", src[e.Start:e.End])
	}
}

// TestSourceCode: Code drops directive lines and refuses a file with a
// conditional directive at that directive's line.
func TestSourceCode(t *testing.T) {
	s, err := Lex([]byte("#region R\na\n#pragma warning disable\n#nullable enable\nb"))
	if err != nil {
		t.Fatal(err)
	}
	code, err := s.Code()
	if err != nil || len(code) != 2 || code[0].Text != "a" || code[1].Text != "b" || s.Conditional {
		t.Errorf("code %v, %v, conditional %v", code, err, s.Conditional)
	}
	for _, src := range []string{"a\n#if DEBUG\nb\n#endif", "a\n#elif X", "a\n#else", "a\n#endif"} {
		s, err := Lex([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Code(); !s.Conditional || err == nil || err.Error() != "line 2: conditional compilation is not read" {
			t.Errorf("%q: conditional %v, %v", src, s.Conditional, err)
		}
	}
}
