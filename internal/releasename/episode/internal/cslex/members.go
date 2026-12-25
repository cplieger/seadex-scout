package cslex

import (
	"slices"
	"strconv"
	"strings"
)

// Member is one member of a C# file outside every method body. In the code
// Members read, [Attrs:Head) are its attribute lists, [Head:End) its head,
// and End the token that ends the head: a {, a ;, or the = of an =>. Owner
// is the path of the namespaces and types that hold it, "" for none, joined
// as the runtime names types (N.Outer+Inner): a type with type parameters
// carries their count (Box`1), a file-local type is file:Name. Types counts
// the types in Owner.
type Member struct {
	Owner                   string
	Attrs, Head, End, Types int
}

var (
	scopeKeywords = []string{"namespace", "class", "struct", "interface", "record"}
	modifiers     = []string{"public", "private", "internal", "protected", "static", "readonly", "new", "const", "volatile", "unsafe", "async", "virtual", "override", "sealed", "abstract", "extern", "partial", "file", "ref", "required"}
	// memberModifiers are the modifiers no namespace or type declaration takes.
	memberModifiers = []string{"const", "volatile", "async", "virtual", "override", "extern", "required"}
)

// Modifier reports whether t is a modifier a member's or a type's head can
// open with.
func Modifier(t Token) bool { return slices.ContainsFunc(modifiers, t.Keyword) }

// Assignment reports whether code[i] is an = that assigns: joined neither to
// an operator character before it (==, !=, <=, >=, ??= or a compound
// assignment) nor to an = or > after it (==, =>).
func Assignment(code []Token, i int) bool {
	if i < 0 || i >= len(code) || !code[i].Is(Punct, "=") {
		return false
	}
	t := code[i]
	if i > 0 && code[i-1].End == t.Start && oneOf(code[i-1], "<>!=+-*/%&|^?") {
		return false
	}
	return i+1 == len(code) || code[i+1].Start != t.End || !code[i+1].Is(Punct, "=") && !code[i+1].Is(Punct, ">")
}

type walk struct {
	code   []Token
	frames []Member // the namespaces and types open at pos, the file first
	pos    int
}

// Members reads code's members in source order. It refuses a block that does
// not close, a } that closes none, a head that runs to a } or to the end of
// the file, and anything outside every type but a using directive, a
// namespace, a type, an enum or a delegate. A file-scoped namespace owns
// every member after it; the ; that may follow a type's body is part of it.
func Members(code []Token) ([]Member, error) {
	w := &walk{code: code, frames: []Member{{}}}
	var out []Member
	for w.pos < len(code) {
		if t := code[w.pos]; t.Is(Punct, "}") {
			if err := w.close(t); err != nil {
				return nil, err
			}
			continue
		}
		m, err := w.member()
		if err == nil {
			err = w.after(&m)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if len(w.frames) > 1 {
		return nil, errorAt(Token{Line: code[len(code)-1].Line}, "an unterminated block")
	}
	return out, nil
}

func errorAt(t Token, what string) error { return &Error{Line: t.Line, What: what} }

// close moves past the } at pos and the ; that may follow it.
func (w *walk) close(t Token) error {
	if len(w.frames) == 1 {
		return errorAt(t, "a } that closes no block")
	}
	w.frames, w.pos = w.frames[:len(w.frames)-1], w.pos+1
	if w.pos < len(w.code) && w.code[w.pos].Is(Punct, ";") {
		w.pos++
	}
	return nil
}

// member moves past the attribute lists and the head at pos.
func (w *walk) member() (Member, error) {
	in := w.frames[len(w.frames)-1]
	m := Member{Owner: in.Owner, Types: in.Types, Attrs: w.pos}
	for w.pos < len(w.code) && w.code[w.pos].Is(Punct, "[") {
		w.pos++
		if err := w.skip("]"); err != nil {
			return m, err
		}
	}
	m.Head = w.pos
	for depth := 0; w.pos < len(w.code); w.pos++ {
		t := w.code[w.pos]
		switch {
		case depth == 0 && (t.Is(Punct, "{") || t.Is(Punct, ";") || t.Is(Punct, "}") || w.arrow(w.pos)):
			m.End = w.pos
			return m, w.check(m)
		case opener(t):
			depth++
		case closer(t):
			depth--
		}
		if depth < 0 {
			return m, errorAt(t, "a member's head closes more than it opens")
		}
	}
	m.End = w.pos
	return m, w.check(m)
}

// check refuses a member that runs to a } or to the end of the file, and
// anything outside every type that holds no members of its own.
func (w *walk) check(m Member) error {
	head := w.code[m.Head:m.End]
	if m.End == len(w.code) || w.code[m.End].Is(Punct, "}") {
		if len(head) == 0 {
			return errorAt(w.code[min(m.End, len(w.code)-1)], "attributes with no member after them")
		}
		return errorAt(head[0], "a member with no end")
	}
	switch {
	case m.Types > 0 || scopeKeyword(head) >= 0 || leading(head, "enum") || delegateDecl(head, w.code[m.End]):
		return nil
	case w.code[m.End].Is(Punct, ";") && directive(head):
		return nil
	case len(head) == 0:
		return errorAt(w.code[m.End], "a statement or member outside a type")
	}
	return errorAt(head[0], "a statement or member outside a type")
}

// directive reports whether head is a using directive: [global] using
// [static | unsafe], then an alias (a name and an assignment) or one
// qualified name that ends the head.
func directive(head []Token) bool {
	i := 0
	if len(head) > 0 && head[0].Keyword("global") {
		i = 1
	}
	if i >= len(head) || !head[i].Keyword("using") {
		return false
	}
	i++
	if i < len(head) && (head[i].Keyword("static") || head[i].Keyword("unsafe")) {
		i++
	}
	if i+1 < len(head) && head[i].Kind == Ident && Assignment(head, i+1) {
		return true
	}
	return qualifiedName(head, i) == len(head)
}

// qualifiedName is the index after the name at i: identifiers joined by .
// or ::, each with optional balanced type arguments; -1 when none is there.
func qualifiedName(toks []Token, i int) int {
	for i < len(toks) && toks[i].Kind == Ident {
		i++
		if i < len(toks) && toks[i].Is(Punct, "<") {
			if i = typeArguments(toks, i); i < 0 {
				return -1
			}
		}
		switch {
		case i+1 < len(toks) && toks[i].Is(Punct, ".") && toks[i+1].Kind == Ident:
			i++
		case i+2 < len(toks) && toks[i].Is(Punct, ":") && toks[i+1].Is(Punct, ":") && toks[i+2].Kind == Ident:
			i += 2
		default:
			return i
		}
	}
	return -1
}

// typeArguments is the index after the > that closes the < at i, or -1.
func typeArguments(toks []Token, i int) int {
	depth := 0
	for ; i < len(toks); i++ {
		switch {
		case toks[i].Is(Punct, "<"):
			depth++
		case toks[i].Is(Punct, ">"):
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

// leading reports whether head opens with word after its modifiers.
func leading(head []Token, word string) bool {
	i := 0
	for i < len(head) && Modifier(head[i]) {
		i++
	}
	return i < len(head) && head[i].Keyword(word)
}

// DeclaresType reports whether head declares a type, with a body or none: a
// class, struct, interface, record or enum before a name, or a delegate type,
// after modifiers a type takes.
func DeclaresType(head []Token) bool {
	i := 0
	for ; i < len(head) && Modifier(head[i]); i++ {
		if slices.ContainsFunc(memberModifiers, head[i].Keyword) {
			return false
		}
	}
	if i+1 >= len(head) {
		return false
	}
	if head[i].Keyword("delegate") {
		return !head[i+1].Is(Punct, "*")
	}
	return (slices.ContainsFunc(scopeKeywords, head[i].Keyword) && !head[i].Keyword("namespace") || head[i].Keyword("enum")) && head[i+1].Kind == Ident
}

func delegateDecl(head []Token, end Token) bool {
	i := 0
	for i < len(head) && Modifier(head[i]) {
		i++
	}
	return i+1 < len(head) && head[i].Keyword("delegate") && !head[i+1].Is(Punct, "*") && end.Is(Punct, ";")
}

// after moves past what follows m's head, or into the body it opens.
func (w *walk) after(m *Member) error {
	head := w.code[m.Head:m.End]
	scope := scopeKeyword(head)
	switch end := w.code[m.End]; {
	case scope >= 0 && head[scope].Keyword("namespace") && end.Is(Punct, ";"):
		if len(w.frames) > 1 || w.frames[0].Owner != "" {
			return errorAt(head[0], "a file-scoped namespace inside another namespace")
		}
		w.frames[0].Owner = scopeName(head, scope)
		w.pos = m.End + 1
	case scope >= 0 && end.Is(Punct, "{"):
		w.pos = m.End + 1
		inner := Member{Owner: qualify(m, scopeName(head, scope)), Types: m.Types}
		if !head[scope].Keyword("namespace") {
			inner.Types++
		}
		w.frames = append(w.frames, inner)
	default:
		if err := w.rest(m); err != nil {
			return err
		}
	}
	return nil
}

func qualify(m *Member, name string) string {
	switch {
	case m.Owner == "":
		return name
	case m.Types > 0:
		return m.Owner + "+" + name
	}
	return m.Owner + "." + name
}

// rest moves past what follows m's head: its ;, its block (an initializer's
// to its ;, an accessor block's through an initializer after it, an enum's
// through an optional ;), or its => expression to its ;.
func (w *walk) rest(m *Member) error {
	head := w.code[m.Head:m.End]
	w.pos = m.End + 1
	switch t := w.code[m.End]; {
	case t.Is(Punct, "{"):
		if err := w.skip("}"); err != nil {
			return err
		}
		switch {
		case assigns(head, w.code[m.Head:]) || Assignment(w.code, w.pos):
			return w.skip(";")
		case leading(head, "enum") && w.pos < len(w.code) && w.code[w.pos].Is(Punct, ";"):
			w.pos++
		}
	case w.arrow(m.End):
		w.pos++
		return w.skip(";")
	}
	return nil
}

func (w *walk) arrow(i int) bool {
	return i+1 < len(w.code) && w.code[i].Is(Punct, "=") && w.code[i+1].Is(Punct, ">") && w.code[i+1].Start == w.code[i].End
}

// skip moves past the closer end of the delimiter open before pos (or the ;
// of an expression), at depth 0 of (, [ and {.
func (w *walk) skip(end string) error {
	for depth := 0; w.pos < len(w.code); {
		t := w.code[w.pos]
		w.pos++
		switch {
		case depth == 0 && t.Is(Punct, end):
			return nil
		case opener(t):
			depth++
		case closer(t):
			depth--
		}
	}
	return errorAt(Token{Line: w.code[len(w.code)-1].Line}, "an unterminated "+map[string]string{"]": "attribute list", "}": "block", ";": "expression"}[end])
}

func opener(t Token) bool { return oneOf(t, "([{") }

func closer(t Token) bool { return oneOf(t, ")]}") }

// oneOf reports whether t is one of the punctuation characters in set.
func oneOf(t Token, set string) bool {
	return t.Kind == Punct && len(t.Text) == 1 && strings.IndexByte(set, t.Text[0]) >= 0
}

// assigns reports whether head holds an assignment = at depth 0, which makes
// it a field's initializer; code is head and what follows it.
func assigns(head, code []Token) bool {
	depth := 0
	for i, t := range head {
		switch {
		case depth == 0 && Assignment(code, i):
			return true
		case opener(t):
			depth++
		case closer(t):
			depth--
		}
	}
	return false
}

// scopeKeyword is the index of the keyword after head's modifiers that opens
// a namespace or a type, or -1. It opens one only before a name (record also
// before class or struct), and never after a modifier only members take.
func scopeKeyword(head []Token) int {
	i := 0
	for ; i < len(head) && Modifier(head[i]); i++ {
		if slices.ContainsFunc(memberModifiers, head[i].Keyword) {
			return -1
		}
	}
	if i+1 < len(head) && slices.ContainsFunc(scopeKeywords, head[i].Keyword) && head[i+1].Kind == Ident {
		return i
	}
	return -1
}

// scopeName is the path segment the head declares with its keyword at k: a
// namespace's dotted name, a type's name with its type parameter count.
func scopeName(head []Token, k int) string {
	i := k + 1
	if head[k].Keyword("record") && (head[i].Keyword("class") || head[i].Keyword("struct")) {
		i++
	}
	var b strings.Builder
	if slices.ContainsFunc(head[:k], func(t Token) bool { return t.Keyword("file") }) {
		b.WriteString("file:")
	}
	for ; i < len(head) && (head[i].Kind == Ident || head[i].Is(Punct, ".")); i++ {
		b.WriteString(head[i].Text)
	}
	if i < len(head) && head[i].Is(Punct, "<") {
		b.WriteString("`" + strconv.Itoa(typeParameters(head[i+1:])))
	}
	return b.String()
}

// typeParameters counts the parameters in toks, which follow a type's <, up
// to its >.
func typeParameters(toks []Token) int {
	n, depth := 1, 0
	for _, t := range toks {
		switch {
		case depth == 0 && t.Is(Punct, ">"):
			return n
		case opener(t) || t.Is(Punct, "<"):
			depth++
		case closer(t) || t.Is(Punct, ">"):
			depth--
		case depth == 0 && t.Is(Punct, ","):
			n++
		}
	}
	return n
}
