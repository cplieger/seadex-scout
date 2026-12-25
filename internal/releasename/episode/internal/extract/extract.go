// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

// Package extract reads the regular expressions, fixed arrays and
// dictionaries a Sonarr C# donor file declares as static readonly members,
// and a diacritic provider's Provide, and renders them as the Go rule table
// the episode reader runs. A declaration or Provide in a form it does not
// read is an error, so a donor change the table cannot express fails the
// regeneration test.
package extract

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/seadex-scout/internal/releasename/episode/internal/cslex"
)

// Regex is one constructor call: a Regex, or a RegexReplace when Replacement
// is set.
type Regex struct {
	Replacement *string  // the replacement template; nil for a Regex
	Pattern     string   // the pattern as .NET receives it
	Options     []string // RegexOptions member names, in source order
	Line        int      // donor line of the pattern literal
}

// Decl is one static readonly declaration.
type Decl struct {
	Name    string
	Regexes []Regex  // a single constructor or an array of them
	Strings []string // a string array, or a dictionary initializer's keys
	Values  []string // a dictionary initializer's values as written, one per key; a provider's string values
	Line    int
	Dict    bool // a dictionary initializer
	Fold    bool // a dictionary whose keys compare OrdinalIgnoreCase
	Chars   bool // a provider's dictionary, keyed by char
}

const (
	typeRegex        = "Regex"
	typeRegexReplace = "RegexReplace"
	typeString       = "string"
	typeDictionary   = "Dictionary"
)

// readType reports whether t names a read type: string is a keyword, the
// others are names.
func readType(t cslex.Token) bool {
	return t.Keyword(typeString) || t.Is(cslex.Ident, typeRegex) || t.Is(cslex.Ident, typeRegexReplace) || t.Is(cslex.Ident, typeDictionary)
}

// Parse returns the declarations in src whose heads declaration or provider
// read, keyed by their owner (cslex.Member's path), a dot and the name. A
// file with a conditional directive is refused. Every refusal is a line and
// fixed words.
func Parse(src []byte) (map[string]Decl, error) {
	s, err := cslex.Lex(src)
	if err != nil {
		return nil, err
	}
	toks, err := s.Code()
	if err == nil {
		err = refuseForms(toks)
	}
	if err != nil {
		return nil, err
	}
	members, err := cslex.Members(toks)
	if err != nil {
		return nil, err
	}
	out := map[string]Decl{}
	for _, m := range members {
		name, init, provides := opening(toks, m)
		if init == 0 {
			continue
		}
		p := &parser{toks: toks, pos: init}
		d, err := p.initializer()
		if err == nil {
			err = p.end(provides)
		}
		if err != nil {
			return nil, atLine(err, name)
		}
		key := m.Owner + "." + name.Text
		if _, dup := out[key]; dup {
			return nil, failAt(name, "a name declared twice")
		}
		d.Name, d.Line = name.Text, name.Line
		out[key] = d
	}
	return out, nil
}

// refuseForms refuses, among the file's code tokens, a using alias of a name
// the grammar reads and a Provide of any other form than providerForm; an
// interpolated string is one token, so a hole's code is not searched.
func refuseForms(toks []cslex.Token) error {
	for i := range toks {
		if aliasAt(toks, i) {
			return failAt(toks[i], "a using alias of a name the reader interprets")
		}
		if i+1 < len(toks) && toks[i].Is(cslex.Ident, "Provide") && toks[i+1].Is(cslex.Punct, "(") {
			if _, ok := provider(toks, i); !ok {
				return failAt(toks[i], "a Provide that is not `"+providerForm+" ... }`")
			}
		}
	}
	return nil
}

// aliased are the names the grammar reads; a using alias of one would give
// the name another meaning.
var aliased = []string{typeRegex, typeRegexReplace, "RegexOptions", typeDictionary, "IDictionary", "StringComparer"}

// aliasAt reports whether toks[i:] opens a using alias of a name the
// grammar reads.
func aliasAt(toks []cslex.Token, i int) bool {
	if !toks[i].Keyword("using") {
		return false
	}
	if i+1 < len(toks) && toks[i+1].Keyword("unsafe") {
		i++
	}
	return i+2 < len(toks) && slices.ContainsFunc(aliased, func(n string) bool { return toks[i+1].Is(cslex.Ident, n) }) && cslex.Assignment(toks, i+2)
}

func failAt(t cslex.Token, what string) error { return &cslex.Error{Line: t.Line, What: what} }

// atLine gives err, a refusal in the declaration named by t, a line: its own
// when it has one, else the declaration's.
func atLine(err error, t cslex.Token) error {
	if ce, ok := errors.AsType[*cslex.Error](err); ok {
		return ce
	}
	return failAt(t, err.Error())
}

// opening reads what member m opens: a read declaration or the provider,
// with the name token and the initializer's first index; init is 0 for
// neither.
func opening(toks []cslex.Token, m cslex.Member) (name cslex.Token, init int, provides bool) {
	if name, init, ok := declaration(toks, m); ok {
		return name, init, false
	}
	if at := m.Head + providerName; at < m.End {
		if init, ok := provider(toks, at); ok {
			return toks[at], init, true
		}
	}
	return cslex.Token{}, 0, false
}

// declaration reports whether m's head, after modifiers that include static
// and readonly in any order, opens with a read type and assigns; it returns
// the identifier before the first assigning = (B in `Regex A, B = ...`) and
// the initializer's first index.
func declaration(toks []cslex.Token, m cslex.Member) (cslex.Token, int, bool) {
	i, static, readonly := m.Head, false, false
	for ; i < m.End && cslex.Modifier(toks[i]); i++ {
		static = static || toks[i].Keyword("static")
		readonly = readonly || toks[i].Keyword("readonly")
	}
	j := i
	for j < m.End && !cslex.Assignment(toks, j) {
		j++
	}
	if !static || !readonly || j == m.End || j-i < 2 || toks[j-1].Kind != cslex.Ident || !readType(toks[i]) {
		return cslex.Token{}, 0, false
	}
	return toks[j-1], j + 1, true
}

// providerForm is the one Provide the table reads, up to its initializer.
const providerForm = "public IDictionary<char, string> Provide() { return"

// word is one token of a fixed form; a keyword is an identifier not written
// verbatim.
type word struct {
	text    string
	kind    cslex.Kind
	keyword bool
}

func (w word) matches(t cslex.Token) bool {
	if w.keyword {
		return t.Keyword(w.text)
	}
	return t.Is(w.kind, w.text)
}

// providerOpen is providerForm's tokens; Provide is at providerName.
var providerOpen = []word{
	{kind: cslex.Ident, text: "public", keyword: true},
	{kind: cslex.Ident, text: "IDictionary"},
	{kind: cslex.Punct, text: "<"},
	{kind: cslex.Ident, text: "char", keyword: true},
	{kind: cslex.Punct, text: ","},
	{kind: cslex.Ident, text: typeString, keyword: true},
	{kind: cslex.Punct, text: ">"},
	{kind: cslex.Ident, text: "Provide"},
	{kind: cslex.Punct, text: "("},
	{kind: cslex.Punct, text: ")"},
	{kind: cslex.Punct, text: "{"},
	{kind: cslex.Ident, text: "return", keyword: true},
}

const providerName = 7

// provider reports whether the Provide at toks[i] opens providerForm, with
// the initializer's first index.
func provider(toks []cslex.Token, i int) (int, bool) {
	start := i - providerName
	if start < 0 || start+len(providerOpen) > len(toks) {
		return 0, false
	}
	for k, w := range providerOpen {
		if !w.matches(toks[start+k]) {
			return 0, false
		}
	}
	return start + len(providerOpen), true
}

type parser struct {
	toks []cslex.Token
	pos  int
}

// peek returns the next token; past the last one it returns a token of no
// kind on the last line.
func (p *parser) peek() cslex.Token {
	if p.pos < len(p.toks) {
		return p.toks[p.pos]
	}
	var end cslex.Token
	if len(p.toks) > 0 {
		end.Line = p.toks[len(p.toks)-1].Line
	}
	return end
}

func (p *parser) at(text string) bool { return p.peek().Is(cslex.Punct, text) }

func (p *parser) expect(text string) error {
	if !p.at(text) {
		return failAt(p.peek(), "want "+strconv.Quote(text))
	}
	p.pos++
	return nil
}

// expectKeyword moves past the keyword word.
func (p *parser) expectKeyword(word string) error {
	if !p.peek().Keyword(word) {
		return failAt(p.peek(), "want "+strconv.Quote(word))
	}
	p.pos++
	return nil
}

// end checks what follows an initializer: its ;, and for a provider the }
// closing its method right after it.
func (p *parser) end(provides bool) error {
	if !p.at(";") {
		return failAt(p.peek(), "want ; after the initializer")
	}
	if provides && (p.pos+1 >= len(p.toks) || !p.toks[p.pos+1].Is(cslex.Punct, "}")) {
		return failAt(p.peek(), "the provider does more than return its dictionary")
	}
	return nil
}

// initializer reads `new ...` up to, not including, the closing ;.
func (p *parser) initializer() (Decl, error) {
	if err := p.expectKeyword("new"); err != nil {
		return Decl{}, err
	}
	typ := p.constructed()
	switch {
	case p.at("["): // new[] { ... } or new T[] { ... }
		return p.array(typ)
	case typ == typeDictionary:
		return p.charDictionary()
	case typ != "" && typ != typeRegex && typ != typeRegexReplace:
		return Decl{}, failAt(p.peek(), "an unsupported constructor")
	}
	args, err := p.args()
	if err != nil {
		return Decl{}, err
	}
	if typ == "" && p.at("{") { // a target-typed dictionary
		return p.dictionary(args)
	}
	r, err := regexCall(typ, args)
	return Decl{Regexes: []Regex{r}}, err
}

// constructed reads the type a new names: "" for a target-typed new, a read
// type's name, or "?" for any other identifier.
func (p *parser) constructed() string {
	t := p.peek()
	if t.Kind != cslex.Ident {
		return ""
	}
	p.pos++
	if readType(t) {
		return t.Text
	}
	return "?"
}

// array reads [] { ... } after new or new T, checking T against the items.
func (p *parser) array(typ string) (Decl, error) {
	p.pos++
	if err := p.expect("]"); err != nil {
		return Decl{}, err
	}
	d, err := p.arrayBody()
	if err == nil {
		err = arrayType(typ, &d)
	}
	return d, err
}

// dictionary reads a target-typed dictionary's { ... } after its arguments:
// none (ordinal keys) or the OrdinalIgnoreCase comparer.
func (p *parser) dictionary(args []arg) (Decl, error) {
	fold := len(args) == 1 && len(args[0]) == 3 && args[0][0].Is(cslex.Ident, "StringComparer") && args[0][1].Is(cslex.Punct, ".") && args[0][2].Is(cslex.Ident, "OrdinalIgnoreCase")
	if len(args) > 0 && !fold {
		return Decl{}, errors.New("a dictionary takes no argument or only " + ordinalIgnoreCase)
	}
	keys, values, err := p.dictionaryBody(cslex.String, false)
	if err == nil {
		err = distinctKeys(keys, fold)
	}
	return Decl{Strings: keys, Values: values, Dict: true, Fold: fold}, err
}

// charDictionary reads `<char, string> { { 'c', "s" }, ... }` after
// `new Dictionary`.
func (p *parser) charDictionary() (Decl, error) {
	for _, w := range []word{{kind: cslex.Punct, text: "<"}, {kind: cslex.Ident, text: "char", keyword: true}, {kind: cslex.Punct, text: ","}, {kind: cslex.Ident, text: typeString, keyword: true}, {kind: cslex.Punct, text: ">"}} {
		if !w.matches(p.peek()) {
			return Decl{}, failAt(p.peek(), "want "+strconv.Quote(w.text))
		}
		p.pos++
	}
	keys, values, err := p.dictionaryBody(cslex.Char, true)
	if err == nil {
		err = distinctKeys(keys, false)
	}
	return Decl{Strings: keys, Values: values, Dict: true, Chars: true}, err
}

// distinctKeys refuses a key the dictionary already holds, on which the
// collection initializer's Add throws; fold compares as OrdinalIgnoreCase.
func distinctKeys(keys []string, fold bool) error {
	seen := map[string]bool{}
	for _, k := range keys {
		if fold {
			k = strings.ToUpper(k)
		}
		if seen[k] {
			return errors.New("a dictionary key added twice")
		}
		seen[k] = true
	}
	return nil
}

// arrayBody reads { item, item, ... } where every item is a constructor or
// every item is a string literal.
func (p *parser) arrayBody() (Decl, error) {
	var d Decl
	if err := p.expect("{"); err != nil {
		return d, err
	}
	for !p.at("}") {
		if err := p.arrayItem(&d); err != nil {
			return d, err
		}
		if p.at(",") {
			p.pos++
		} else if !p.at("}") {
			return d, failAt(p.peek(), "want , or } in an array")
		}
	}
	p.pos++
	return d, nil
}

// arrayItem reads one item: a string literal, or a Regex or RegexReplace
// constructor call, never another array or dictionary.
func (p *parser) arrayItem(d *Decl) error {
	t := p.peek()
	switch {
	case t.Kind == cslex.String && d.Regexes == nil:
		d.Strings = append(d.Strings, t.Text)
		p.pos++
		return nil
	case t.Keyword("new") && d.Strings == nil:
		p.pos++
		typ := p.constructed()
		if typ != "" && typ != typeRegex && typ != typeRegexReplace || !p.at("(") {
			return failAt(t, "an unsupported array item")
		}
		args, err := p.args()
		if err != nil {
			return err
		}
		r, err := regexCall(typ, args)
		if err != nil {
			return atLine(err, t)
		}
		d.Regexes = append(d.Regexes, r)
		return nil
	}
	return failAt(t, "an unsupported array item")
}

// dictionaryBody reads { { key, value }, ... }: each key one literal of the
// key kind, each value one string literal when literal is set, else its
// tokens as written (entryValue); entries are separated by commas, with an
// optional one after the last.
func (p *parser) dictionaryBody(key cslex.Kind, literal bool) (keys, values []string, err error) {
	if err := p.expect("{"); err != nil {
		return nil, nil, err
	}
	for !p.at("}") {
		if err := p.expect("{"); err != nil {
			return nil, nil, err
		}
		if p.peek().Kind != key {
			return nil, nil, failAt(p.peek(), "a dictionary key is not the literal its type takes")
		}
		keys = append(keys, p.peek().Text)
		p.pos++
		if err := p.expect(","); err != nil {
			return nil, nil, err
		}
		value, err := p.entryValue(literal)
		if err != nil {
			return nil, nil, err
		}
		values = append(values, value)
		p.pos++
		switch {
		case p.at(","):
			p.pos++
		case !p.at("}"):
			return nil, nil, failAt(p.peek(), "want , or } after a dictionary entry")
		}
	}
	p.pos++
	return keys, values, nil
}

// entryValue reads a dictionary entry's value up to its closing }: one string
// literal when literal is set, else its tokens as written, a string or char
// literal in its quotes, so an int map refuses "1" and '1'.
func (p *parser) entryValue(literal bool) (string, error) {
	if literal {
		v := p.peek()
		if v.Kind != cslex.String {
			return "", failAt(v, "a dictionary value is not a string literal")
		}
		p.pos++
		if !p.at("}") {
			return "", failAt(p.peek(), "want } after the value")
		}
		return v.Text, nil
	}
	if p.at("}") {
		return "", failAt(p.peek(), "an empty dictionary value")
	}
	var value strings.Builder
	for !p.at("}") {
		switch t := p.peek(); t.Kind {
		case 0:
			return "", failAt(t, "an unterminated dictionary entry")
		case cslex.String:
			value.WriteString(strconv.Quote(t.Text))
		case cslex.Char:
			value.WriteString("'" + t.Text + "'")
		default:
			value.WriteString(t.Text)
		}
		p.pos++
	}
	return value.String(), nil
}

type arg []cslex.Token

// ordinalIgnoreCase is the one dictionary comparer the table can express:
// its keys are read lower-cased.
const ordinalIgnoreCase = "StringComparer.OrdinalIgnoreCase"

// arrayType checks an array's declared element type against its items.
func arrayType(typ string, d *Decl) error {
	switch {
	case typ == "":
	case typ == typeString && d.Regexes == nil:
	case typ == typeRegex && d.Strings == nil && !slices.ContainsFunc(d.Regexes, func(r Regex) bool { return r.Replacement != nil }):
	case typ == typeRegexReplace && d.Strings == nil && !slices.ContainsFunc(d.Regexes, func(r Regex) bool { return r.Replacement == nil }):
	default:
		return errors.New("an array of an unsupported type")
	}
	return nil
}

// args reads a parenthesised argument list, one argument between every two
// commas.
func (p *parser) args() ([]arg, error) {
	if err := p.expect("("); err != nil {
		return nil, err
	}
	var out []arg
	var cur arg
	for depth := 0; ; p.pos++ {
		t := p.peek()
		switch {
		case t.Kind == 0:
			return nil, failAt(t, "an unterminated argument list")
		case t.Is(cslex.Punct, ")") && depth == 0:
			p.pos++
			switch {
			case len(cur) > 0:
				out = append(out, cur)
			case len(out) > 0:
				return nil, failAt(t, "an empty argument")
			}
			return out, nil
		case t.Is(cslex.Punct, ",") && depth == 0:
			if len(cur) == 0 {
				return nil, failAt(t, "an empty argument")
			}
			out, cur = append(out, cur), nil
			continue
		case t.Is(cslex.Punct, "("):
			depth++
		case t.Is(cslex.Punct, ")"):
			depth--
		}
		cur = append(cur, t)
	}
}

// regexCall reads a Regex or RegexReplace constructor's arguments; typ is ""
// for a target-typed new, whose arguments decide which it is.
func regexCall(typ string, args []arg) (Regex, error) {
	r, err := regexFromArgs(args)
	if err == nil && typ != "" && (r.Replacement != nil) != (typ == typeRegexReplace) {
		err = fmt.Errorf("a %s with %d arguments", typ, len(args))
	}
	return r, err
}

func regexFromArgs(args []arg) (Regex, error) {
	var r Regex
	if len(args) == 0 || len(args) > 3 {
		return r, fmt.Errorf("a constructor with %d arguments", len(args))
	}
	pat := args[0]
	if len(pat) != 1 || pat[0].Kind != cslex.String {
		return r, errors.New("the pattern is not one string literal")
	}
	r.Line, r.Pattern = pat[0].Line, pat[0].Text
	rest := args[1:]
	if len(rest) == 2 {
		repl, err := replacement(rest[0])
		if err != nil {
			return r, err
		}
		r.Replacement = &repl
		rest = rest[1:]
	}
	if len(rest) == 1 {
		opts, err := options(rest[0])
		if err != nil {
			return r, err
		}
		r.Options = opts
	}
	return r, nil
}

func replacement(a arg) (string, error) {
	switch {
	case len(a) == 1 && a[0].Kind == cslex.String:
		return a[0].Text, nil
	case len(a) == 3 && a[0].Keyword(typeString) && a[1].Is(cslex.Punct, ".") && a[2].Is(cslex.Ident, "Empty"):
		return "", nil
	}
	return "", errors.New("the replacement is neither a string literal nor string.Empty")
}

// options reads RegexOptions members joined by |: at least one, and a member
// after every |.
func options(a arg) ([]string, error) {
	var out []string
	for i := 0; ; i += 4 {
		if i+2 >= len(a) || !a[i].Is(cslex.Ident, "RegexOptions") || !a[i+1].Is(cslex.Punct, ".") || a[i+2].Kind != cslex.Ident {
			return nil, errors.New("the options are not RegexOptions members joined by |")
		}
		out = append(out, a[i+2].Text)
		switch {
		case i+3 == len(a):
			return out, nil
		case !a[i+3].Is(cslex.Punct, "|"):
			return nil, failAt(a[i+3], "an options expression that is not read")
		}
	}
}
