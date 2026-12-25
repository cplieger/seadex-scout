// Package cslex splits the C# source of arrapi's donor files into tokens
// (Lex) and members (Members). Every refusal is an *Error: a line and fixed
// words, never the source's text.
package cslex

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Kind is a token's kind. The zero Kind is that of the token past the end, so
// that token matches no kind a grammar asks for.
type Kind uint8

// The token kinds.
const (
	_         Kind = iota
	Ident          // an identifier; Text without a leading @, Verbatim set when it had one
	Number         // a numeric literal as written
	String         // a regular or verbatim string; Text is its value
	Char           // a character literal; Text is its value, one UTF-16 unit
	Interp         // an interpolated string as written; its holes emit nothing
	Punct          // one rune of punctuation
	Directive      // a preprocessing directive line; Text is its name
)

// Token is one token; Start and End are its byte offsets in the source.
type Token struct {
	Text       string
	Start, End int
	Line       int // 1-based line of Start
	Kind       Kind
	Verbatim   bool // an Ident written @name: never a keyword
}

// Is reports whether t is of kind k with text text. An identifier matches by
// name, written verbatim or not, as C# compares names.
func (t Token) Is(k Kind, text string) bool { return t.Kind == k && t.Text == text }

// Keyword reports whether t is the keyword word: an identifier with that
// text, not written verbatim.
func (t Token) Keyword(word string) bool { return t.Is(Ident, word) && !t.Verbatim }

// Source is one lexed file.
type Source struct {
	Tokens      []Token
	Comments    [][2]int // byte spans of the // and /* */ comments
	Conditional bool     // the file holds an #if, #elif, #else or #endif directive
}

// Code is the tokens a grammar reads: every token but the directive lines.
// It refuses a file with a conditional directive, since only C#'s
// preprocessor knows which branch builds, and a branch can change any
// declaration in the file.
func (s *Source) Code() ([]Token, error) {
	code := make([]Token, 0, len(s.Tokens))
	for _, t := range s.Tokens {
		switch {
		case t.Kind != Directive:
			code = append(code, t)
		case conditional(t.Text):
			return nil, &Error{Line: t.Line, What: "conditional compilation is not read"}
		}
	}
	return code, nil
}

// Error is a refusal of donor source: a line and fixed words, never the
// source's own bytes.
type Error struct {
	What string
	Line int
}

func (e *Error) Error() string { return "line " + strconv.Itoa(e.Line) + ": " + e.What }

// LineBreak is the length of the C# new-line character at the start of s, or
// 0: CR, LF, CR LF, U+0085, U+2028 or U+2029.
func LineBreak(s string) int {
	switch {
	case strings.HasPrefix(s, "\r\n"):
		return 2
	case s == "":
		return 0
	case s[0] == '\r', s[0] == '\n':
		return 1
	case strings.HasPrefix(s, "\u0085"):
		return 2
	case strings.HasPrefix(s, "\u2028"), strings.HasPrefix(s, "\u2029"):
		return 3
	}
	return 0
}

// Lex reads src or refuses it with an *Error.
func Lex(src []byte) (Source, error) {
	s, _, err := lex(src)
	return s, err
}

// maxNest is how deep interpolated strings nest; the next one is refused
// before the lexer descends into it.
const maxNest = 8

type lexer struct {
	src   string
	out   Source
	pos   int
	line  int // the 1-based line of offset at, which lineOf only moves forward
	at    int // the offset line was counted to
	steps int // loop iterations, each of which consumes at least one byte
	nest  int // interpolated strings open around the hole being read
	bol   bool
}

// lex is Lex that also returns the steps it took.
func lex(src []byte) (Source, int, error) {
	l := &lexer{src: string(src), line: 1, bol: true}
	if err := l.checkUTF8(); err != nil {
		return Source{}, 0, err
	}
	if strings.HasPrefix(l.src, "\uFEFF") {
		l.pos, l.at = 3, 3
	}
	for l.pos < len(l.src) {
		l.steps++
		if err := l.next(); err != nil {
			return Source{}, l.steps, err
		}
	}
	return l.out, l.steps, nil
}

func (l *lexer) checkUTF8() error {
	for i := 0; i < len(l.src); {
		r, w := utf8.DecodeRuneInString(l.src[i:])
		if r == utf8.RuneError && w == 1 {
			return l.fail(i, "the file is not UTF-8")
		}
		i += w
	}
	return nil
}

// fail is a refusal at the line of offset off.
func (l *lexer) fail(off int, what string) error {
	line := 1
	for i := 0; i < off && i < len(l.src); {
		if n := LineBreak(l.src[i:]); n > 0 {
			line++
			i += n
			continue
		}
		i++
	}
	return &Error{Line: line, What: what}
}

// lineOf is the line of off, counted on from the last offset asked.
func (l *lexer) lineOf(off int) int {
	for l.at < off {
		if n := LineBreak(l.src[l.at:]); n > 0 {
			l.line++
			l.at += n
			continue
		}
		l.at++
	}
	return l.line
}

func (l *lexer) emit(k Kind, text string, start, end int, verbatim bool) {
	l.out.Tokens = append(l.out.Tokens, Token{Kind: k, Text: text, Start: start, End: end, Line: l.lineOf(start), Verbatim: verbatim})
	l.pos, l.bol = end, false
}

func (l *lexer) next() error {
	rest := l.src[l.pos:]
	if n := LineBreak(rest); n > 0 {
		l.pos, l.bol = l.pos+n, true
		return nil
	}
	r, w := utf8.DecodeRuneInString(rest)
	switch {
	case isSpace(r):
		l.pos += w
		return nil
	case strings.HasPrefix(rest, "//"):
		end := l.lineEnd(l.pos)
		l.out.Comments = append(l.out.Comments, [2]int{l.pos, end})
		l.pos, l.bol = end, false
		return nil
	case strings.HasPrefix(rest, "/*"):
		return l.blockComment()
	case r == '#' && l.bol:
		return l.directive()
	}
	return l.token(rest, r, w)
}

// token reads the token at pos, whose first rune is r of width w.
func (l *lexer) token(rest string, r rune, w int) error {
	if opens, err := l.literal(rest, r); opens {
		return err
	}
	switch {
	case r == '@' && len(rest) > 1 && isIdentStart(rune0(rest[1:])):
		n := l.identLen(rest[1:])
		l.emit(Ident, rest[1:1+n], l.pos, l.pos+1+n, true)
	case isDigit(r) || r == '.' && len(rest) > 1 && isDec(rest[1]) && !l.after('.'):
		n, refusal := l.number(rest)
		if refusal != "" {
			return l.fail(l.pos, refusal)
		}
		l.emit(Number, rest[:n], l.pos, l.pos+n, false)
	case isIdentStart(r):
		n := l.identLen(rest)
		l.emit(Ident, rest[:n], l.pos, l.pos+n, false)
	default:
		return l.punct(rest, r, w)
	}
	return nil
}

func (l *lexer) punct(rest string, r rune, w int) error {
	if what := hidden(rest, r); what != "" {
		return l.fail(l.pos, what)
	}
	l.emit(Punct, rest[:w], l.pos, l.pos+w, false)
	return nil
}

// hidden is the refusal of r at the start of rest in code, a hole's code
// included: a Unicode escape or a formatting character could hide an
// identifier from a reader that matches names. It is "" for any other rune.
func hidden(rest string, r rune) string {
	switch {
	case r == '\\' && len(rest) > 1 && (rest[1] == 'u' || rest[1] == 'U'):
		return "a Unicode escape in an identifier is not read"
	case unicode.Is(unicode.Cf, r):
		return "a formatting character in code is not read"
	}
	return ""
}

// literal reads the string, character or interpolated string literal that
// rest opens; opens is false when it opens none.
func (l *lexer) literal(rest string, r rune) (opens bool, err error) {
	switch {
	case raw(rest):
		return true, l.fail(l.pos, "raw string literals are not read")
	case interpolated(rest):
		return true, l.interp()
	case strings.HasPrefix(rest, `@"`):
		value, end := l.verbatim(l.pos + 1)
		if end < 0 {
			return true, l.fail(l.pos, "unterminated verbatim string")
		}
		return true, l.str(value, end)
	case r == '"':
		value, end, err := l.regular(l.pos)
		if err != nil {
			return true, err
		}
		return true, l.str(value, end)
	case r == '\'':
		return true, l.char()
	}
	return false, nil
}

func interpolated(s string) bool {
	return strings.HasPrefix(s, `$"`) || strings.HasPrefix(s, `$@"`) || strings.HasPrefix(s, `@$"`)
}

func (l *lexer) str(value string, end int) error {
	if _, err := l.stringEnd(literalAt{open: l.pos}, end); err != nil {
		return err
	}
	l.emit(String, value, l.pos, end, false)
	return nil
}

// stringEnd is the length of s's string, which ends at end, refusing a UTF-8
// string's suffix after it.
func (l *lexer) stringEnd(s literalAt, end int) (int, error) {
	if strings.HasPrefix(l.src[end:], "u8") || strings.HasPrefix(l.src[end:], "U8") {
		return 0, l.fail(s.open, "UTF-8 string literals are not read")
	}
	return end - s.open, nil
}

// after reports whether the byte before pos is c.
func (l *lexer) after(c byte) bool { return l.pos > 0 && l.src[l.pos-1] == c }

// raw reports whether s opens a raw string literal.
func raw(s string) bool {
	return strings.HasPrefix(s, `"""`) || strings.HasPrefix(s, `$"""`) || strings.HasPrefix(s, "$$")
}

// lineEnd is the offset of the first new-line character at or after i, or
// the end of the source.
func (l *lexer) lineEnd(i int) int {
	for i < len(l.src) && LineBreak(l.src[i:]) == 0 {
		l.steps++
		i++
	}
	return i
}

func (l *lexer) blockComment() error {
	for i := l.pos + 2; i+1 < len(l.src); i++ {
		l.steps++
		if l.src[i] == '*' && l.src[i+1] == '/' {
			l.out.Comments = append(l.out.Comments, [2]int{l.pos, i + 2})
			l.pos, l.bol = i+2, false
			return nil
		}
	}
	return l.fail(l.pos, "unterminated comment")
}

// directives are the directive names C# 12 knows; a conditional one sets
// Source.Conditional.
var directives = map[string]bool{
	"if": true, "elif": true, "else": true, "endif": true,
	"region": false, "endregion": false, "pragma": false, "nullable": false,
	"define": false, "undef": false, "line": false, "error": false, "warning": false,
}

func conditional(name string) bool { return directives[name] }

// directive emits the directive line whose # is at pos: its token spans the
// line, and the lexer goes on at the next line.
func (l *lexer) directive() error {
	i := l.pos + 1
	for i < len(l.src) && LineBreak(l.src[i:]) == 0 {
		r, w := utf8.DecodeRuneInString(l.src[i:])
		if !isSpace(r) {
			break
		}
		i += w
	}
	name := l.src[i : i+l.identLen(l.src[i:])]
	if _, known := directives[name]; !known {
		return l.fail(l.pos, "a directive that is not read")
	}
	l.out.Conditional = l.out.Conditional || conditional(name)
	l.emit(Directive, name, l.pos, l.lineEnd(i), false)
	return nil
}

// regular reads the regular string whose quote is at open; it returns the
// value and the offset after the closing quote.
func (l *lexer) regular(open int) (value string, end int, err error) {
	var units []uint16
	for i := open + 1; i < len(l.src); {
		l.steps++
		switch l.src[i] {
		case '"':
			value, ok := decode(units)
			if !ok {
				return "", 0, l.fail(open, "a string holds a lone surrogate")
			}
			return value, i + 1, nil
		default:
			var n int
			if units, n, err = l.textUnit(literalAt{open: open}, i, units); err != nil {
				return "", 0, err
			}
			i += n
		}
	}
	return "", 0, l.fail(open, "unterminated string")
}

// verbatim reads the verbatim string whose quote is at open, where "" is a
// quote; end is -1 when it is unterminated.
func (l *lexer) verbatim(open int) (value string, end int) {
	var b strings.Builder
	for i := open + 1; i < len(l.src); i++ {
		l.steps++
		switch {
		case l.src[i] != '"':
			b.WriteByte(l.src[i])
		case i+1 < len(l.src) && l.src[i+1] == '"':
			b.WriteByte('"')
			i++
		default:
			return b.String(), i + 1
		}
	}
	return "", -1
}

// simpleEscapes are the one-character escapes of a regular string or a
// character literal.
var simpleEscapes = map[byte]uint16{'\'': '\'', '"': '"', '\\': '\\', '0': 0, 'a': 7, 'b': 8, 'f': 12, 'n': '\n', 'r': '\r', 't': '\t', 'v': 11}

// escape reads the escape whose backslash is at i: the UTF-16 units it
// yields and the bytes it takes.
func (l *lexer) escape(i int) (units []uint16, n int, err error) {
	s := l.src[i+1:]
	if s == "" {
		return nil, 0, l.fail(i, "unterminated escape")
	}
	if u, ok := simpleEscapes[s[0]]; ok {
		return []uint16{u}, 2, nil
	}
	digits := 0
	switch s[0] {
	case 'x':
		for digits < 4 && digits+1 < len(s) && isHex(s[digits+1]) {
			digits++
		}
	case 'u':
		digits = 4
	case 'U':
		digits = 8
	}
	if digits == 0 || len(s) <= digits || !allHex(s[1:1+digits]) {
		return nil, 0, l.fail(i, "an escape that is not read")
	}
	v, err := strconv.ParseUint(s[1:1+digits], 16, 32)
	switch {
	case err != nil:
		return nil, 0, l.fail(i, "an escape that is not read")
	case v > unicode.MaxRune:
		return nil, 0, l.fail(i, "an escape past U+10FFFF")
	case v > 0xFFFF:
		return utf16.AppendRune(nil, rune(v)), 2 + digits, nil
	}
	return []uint16{uint16(v)}, 2 + digits, nil
}

// decode joins UTF-16 units into a string; ok is false on a lone surrogate.
func decode(units []uint16) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(units); i++ {
		r := rune(units[i])
		if utf16.IsSurrogate(r) {
			if i+1 == len(units) {
				return "", false
			}
			if r = utf16.DecodeRune(r, rune(units[i+1])); r == unicode.ReplacementChar {
				return "", false
			}
			i++
		}
		b.WriteRune(r)
	}
	return b.String(), true
}

func (l *lexer) char() error {
	value, end, err := l.charAt(l.pos)
	if err != nil {
		return err
	}
	l.emit(Char, value, l.pos, end, false)
	return nil
}

// charAt reads the character literal whose quote is at open: one UTF-16
// unit, written or escaped, that is no surrogate. It returns the value and
// the offset after the closing quote.
func (l *lexer) charAt(open int) (value string, end int, err error) {
	i := open + 1
	var units []uint16
	switch rest := l.src[i:]; {
	case rest == "" || rest[0] == '\'' || LineBreak(rest) > 0:
		return "", 0, l.fail(open, "a character literal holds no character")
	case rest[0] == '\\':
		u, n, err := l.escape(i)
		if err != nil {
			return "", 0, err
		}
		units, i = u, i+n
	default:
		r, w := utf8.DecodeRuneInString(rest)
		units, i = utf16.AppendRune(nil, r), i+w
	}
	if len(units) != 1 || utf16.IsSurrogate(rune(units[0])) {
		return "", 0, l.fail(open, "a character literal that is not one UTF-16 unit")
	}
	if i >= len(l.src) || l.src[i] != '\'' {
		return "", 0, l.fail(open, "unterminated character literal")
	}
	return string(rune(units[0])), i + 1, nil
}

// interp emits the interpolated string at pos.
func (l *lexer) interp() error {
	l.nest = 1
	end, err := l.interpolatedAt(l.pos)
	if err != nil {
		return err
	}
	l.emit(Interp, l.src[l.pos:end], l.pos, end, false)
	return nil
}

// interpolatedAt reads the interpolated string that starts at open ($",
// $@" or @$"); it returns the offset after its closing quote.
func (l *lexer) interpolatedAt(open int) (int, error) {
	s := literalAt{open: open, verbatim: l.src[open+1] == '@' || l.src[open] == '@'}
	i := strings.IndexByte(l.src[open:], '"') + open + 1
	var units []uint16
	for i < len(l.src) {
		l.steps++
		rest := l.src[i:]
		n := 2
		var err error
		switch {
		case strings.HasPrefix(rest, "{{"), strings.HasPrefix(rest, "}}"), s.verbatim && strings.HasPrefix(rest, `""`):
		case rest[0] == '"':
			if _, ok := decode(units); !ok {
				return 0, l.fail(open, "a string holds a lone surrogate")
			}
			return i + 1, nil
		case rest[0] == '{':
			var end int
			end, err = l.hole(s, i+1)
			n = end - i
		case rest[0] == '}':
			return 0, l.fail(i, "an interpolated string holds a lone }")
		default:
			units, n, err = l.textUnit(s, i, units)
			if err == nil && !s.verbatim && rest[0] == '\\' && isBrace(units[len(units)-1]) {
				err = l.fail(i, "an escape in an interpolated string yields a brace")
			}
		}
		if err != nil {
			return 0, err
		}
		i += n
	}
	return 0, l.fail(open, "unterminated interpolated string")
}

// literalAt is the string literal a scan is in: the offset it opens at, for
// the refusals that name its line, and whether it is verbatim.
type literalAt struct {
	open     int
	verbatim bool
}

func isBrace(u uint16) bool { return u == '{' || u == '}' }

// textUnit reads one character of s's text at i, appending its UTF-16
// units: a regular string's escape (its line break is refused), else one
// rune; n is the bytes it took.
func (l *lexer) textUnit(s literalAt, i int, units []uint16) (out []uint16, n int, err error) {
	rest := l.src[i:]
	switch {
	case !s.verbatim && LineBreak(rest) > 0:
		return nil, 0, l.fail(s.open, "a regular string holds a line break")
	case !s.verbatim && rest[0] == '\\':
		u, n, err := l.escape(i)
		return append(units, u...), n, err
	}
	r, w := utf8.DecodeRuneInString(rest)
	return utf16.AppendRune(units, r), w, nil
}

// closers maps each delimiter a hole's code opens to the one that closes it.
var closers = map[byte]byte{'(': ')', '[': ']', '{': '}'}

// hole reads the code of the interpolation hole that starts at i, in s, for
// its boundary, refusing what hidden refuses in code; it returns the offset
// after the } that closes the hole.
func (l *lexer) hole(s literalAt, i int) (int, error) {
	var stack []byte
	for i < len(l.src) {
		l.steps++
		rest := l.src[i:]
		n, err := l.skipInHole(i)
		switch {
		case err != nil:
			return 0, err
		case n > 0:
			i += n
		case strings.IndexByte("([{", rest[0]) >= 0:
			stack, i = append(stack, closers[rest[0]]), i+1
		case strings.IndexByte(")]}", rest[0]) >= 0 && len(stack) > 0:
			if stack[len(stack)-1] != rest[0] {
				return 0, l.fail(i, "an interpolation hole's delimiters do not match")
			}
			stack, i = stack[:len(stack)-1], i+1
		case rest[0] == '}':
			return i + 1, nil
		case rest[0] == ')' || rest[0] == ']':
			return 0, l.fail(i, "an interpolation hole's delimiters do not match")
		case rest[0] == ':' && len(stack) == 0:
			return l.format(s, i+1)
		default:
			r, w := utf8.DecodeRuneInString(rest)
			if what := hidden(rest, r); what != "" {
				return 0, l.fail(i, what)
			}
			i += w
		}
	}
	return 0, l.fail(s.open, "unterminated interpolation hole")
}

// skipInHole skips the space, comment, string, character literal or nested
// interpolated string at i in a hole's code, refusing a raw string and a
// nesting past maxNest; n is 0 when i starts none of them.
func (l *lexer) skipInHole(i int) (n int, err error) {
	rest := l.src[i:]
	r, w := utf8.DecodeRuneInString(rest)
	switch {
	case LineBreak(rest) > 0:
		return LineBreak(rest), nil
	case isSpace(r):
		return w, nil
	case strings.HasPrefix(rest, "//"):
		return l.lineEnd(i) - i, nil
	case strings.HasPrefix(rest, "/*"):
		end := strings.Index(rest[2:], "*/")
		if end < 0 {
			return 0, l.fail(i, "unterminated comment")
		}
		l.steps += end
		return end + 4, nil
	case raw(rest):
		return 0, l.fail(i, "raw string literals are not read")
	case interpolated(rest):
		if l.nest == maxNest {
			return 0, l.fail(i, "interpolated strings nest too deep")
		}
		l.nest++
		end, err := l.interpolatedAt(i)
		l.nest--
		return end - i, err
	case strings.HasPrefix(rest, `@"`):
		_, end := l.verbatim(i + 1)
		if end < 0 {
			return 0, l.fail(i, "unterminated verbatim string")
		}
		return l.stringEnd(literalAt{open: i}, end)
	case r == '"':
		_, end, err := l.regular(i)
		if err != nil {
			return 0, err
		}
		return l.stringEnd(literalAt{open: i}, end)
	case r == '\'':
		_, end, err := l.charAt(i)
		return end - i, err
	}
	return 0, nil
}

// format reads a hole's format text from i to its first }, which closes
// the hole, returning the offset after it; a {, an unescaped quote, a
// regular string's line break and an escape that yields a brace are refused.
func (l *lexer) format(s literalAt, i int) (int, error) {
	for i < len(l.src) {
		l.steps++
		rest := l.src[i:]
		switch {
		case s.verbatim && strings.HasPrefix(rest, `""`):
			i += 2
		case rest[0] == '}':
			return i + 1, nil
		case rest[0] == '{' || rest[0] == '"':
			return 0, l.fail(i, "an interpolation format holds a { or a quote")
		case !s.verbatim && LineBreak(rest) > 0:
			return 0, l.fail(s.open, "a regular string holds a line break")
		case !s.verbatim && rest[0] == '\\':
			u, n, err := l.escape(i)
			if err != nil {
				return 0, err
			}
			if len(u) == 1 && isBrace(u[0]) {
				return 0, l.fail(i, "an escape in an interpolated string yields a brace")
			}
			i += n
		default:
			_, w := utf8.DecodeRuneInString(rest)
			i += w
		}
	}
	return 0, l.fail(s.open, "unterminated interpolation hole")
}

// isSpace reports whether r is C# whitespace other than a new-line
// character: Unicode Zs, tab, vertical tab or form feed.
func isSpace(r rune) bool {
	return r == '\t' || r == '\v' || r == '\f' || unicode.Is(unicode.Zs, r)
}

func isIdentStart(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.Is(unicode.Nl, r) }

func isIdentPart(r rune) bool {
	return isIdentStart(r) || unicode.In(r, unicode.Nd, unicode.Pc, unicode.Mn, unicode.Mc)
}

// identLen is the length of the identifier at the start of s.
func (l *lexer) identLen(s string) int {
	n := 0
	for n < len(s) {
		l.steps++
		r, w := utf8.DecodeRuneInString(s[n:])
		if n == 0 && !isIdentStart(r) || n > 0 && !isIdentPart(r) {
			break
		}
		n += w
	}
	return n
}

func rune0(s string) rune {
	r, _ := utf8.DecodeRuneInString(s)
	return r
}

func isDigit(r rune) bool { return r >= '0' && r <= '9' }

func isDec(c byte) bool { return c >= '0' && c <= '9' }

func isHex(c byte) bool { return isDec(c) || c|0x20 >= 'a' && c|0x20 <= 'f' }

func allHex(s string) bool {
	for i := range len(s) {
		if !isHex(s[i]) {
			return false
		}
	}
	return true
}

// number is the length of the numeric literal at the start of s, which
// starts with an ASCII digit or a dot before one, with a refusal when a
// digit run is empty or ends in _.
func (l *lexer) number(s string) (n int, refusal string) {
	const trailing = "a numeric literal whose digits end in _"
	if len(s) > 1 && s[0] == '0' && strings.IndexByte("xXbB", s[1]) >= 0 {
		digit := isHex
		if s[1]|0x20 == 'b' {
			digit = func(c byte) bool { return c == '0' || c == '1' }
		}
		switch i, seen := l.digits(s, 2, digit); {
		case !seen:
			return 0, "a numeric literal with no digits"
		case s[i-1] == '_':
			return 0, trailing
		default:
			return suffix(s, i, "ul"), ""
		}
	}
	allowed := "uldfm"
	i, _ := l.digits(s, 0, isDec)
	ends := []int{i}
	if i+1 < len(s) && s[i] == '.' && isDec(s[i+1]) {
		i, _ = l.digits(s, i+1, isDec)
		allowed, ends = "dfm", append(ends, i)
	}
	if j := exponent(s, i); j > i {
		i, _ = l.digits(s, j, isDec)
		allowed, ends = "dfm", append(ends, i)
	}
	for _, e := range ends {
		if e > 0 && s[e-1] == '_' {
			return 0, trailing
		}
	}
	return suffix(s, i, allowed), ""
}

func (l *lexer) digits(s string, i int, digit func(byte) bool) (end int, seen bool) {
	for i < len(s) && (digit(s[i]) || s[i] == '_') {
		l.steps++
		seen = seen || s[i] != '_'
		i++
	}
	return i, seen
}

// exponent is the offset of the first exponent digit of the decimal literal
// ending at i, or i when no exponent part follows.
func exponent(s string, i int) int {
	if i >= len(s) || s[i] != 'e' && s[i] != 'E' {
		return i
	}
	j := i + 1
	if j < len(s) && (s[j] == '+' || s[j] == '-') {
		j++
	}
	if j < len(s) && isDec(s[j]) {
		return j
	}
	return i
}

// suffix extends a numeric literal ending at i over one type suffix from
// allowed: a letter, in either case, or with u allowed the pair UL or LU.
func suffix(s string, i int, allowed string) int {
	if strings.Contains(allowed, "u") && i+1 < len(s) {
		if pair := strings.ToLower(s[i : i+2]); pair == "ul" || pair == "lu" {
			return i + 2
		}
	}
	if i < len(s) && strings.IndexByte(allowed, s[i]|0x20) >= 0 {
		return i + 1
	}
	return i
}
