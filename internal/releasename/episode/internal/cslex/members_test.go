package cslex

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

// member is a member's owner, type count and head text (tokens joined by
// spaces), the parts most rows check.
type member struct {
	owner, head string
	types       int
}

func members(t *testing.T, src string) []member {
	t.Helper()
	code := codeOf(t, src)
	ms, err := Members(code)
	if err != nil {
		t.Fatalf("Members(%q): %v", src, err)
	}
	out := make([]member, len(ms))
	for i, m := range ms {
		texts := make([]string, 0, m.End-m.Head)
		for _, x := range code[m.Head:m.End] {
			texts = append(texts, x.Text)
		}
		out[i] = member{owner: m.Owner, head: strings.Join(texts, " "), types: m.Types}
	}
	return out
}

func codeOf(t *testing.T, src string) []Token {
	t.Helper()
	s, err := Lex([]byte(src))
	if err != nil {
		t.Fatalf("Lex(%q): %v", src, err)
	}
	code, err := s.Code()
	if err != nil {
		t.Fatalf("Code(%q): %v", src, err)
	}
	return code
}

// TestMembers reads compiling C# files: each member's owner path, type count
// and head, in source order.
func TestMembers(t *testing.T) {
	for _, c := range []struct {
		name, src string
		want      []member
	}{
		{"a block namespace, a type and its members", "using System;\nnamespace A.B\n{\n    public class C\n    {\n        static int F = 1;\n        void M() { int x = 2; }\n    }\n}\n", []member{
			{"", "using System", 0}, {"", "namespace A . B", 0}, {"A.B", "public class C", 0}, {"A.B.C", "static int F = 1", 1}, {"A.B.C", "void M ( )", 1},
		}},
		{"a file-scoped namespace owns what follows it", "namespace A;\ninternal static class C { static int F = 1; }\n", []member{
			{"", "namespace A", 0}, {"A", "internal static class C", 0}, {"A.C", "static int F = 1", 1},
		}},
		{"a nested type and an enum at namespace scope", "namespace N { enum E { X, Y } class C { class D { int F = 1; } int G = 2; } }", []member{
			{"", "namespace N", 0}, {"N", "enum E", 0}, {"N", "class C", 0}, {"N.C", "class D", 1}, {"N.C+D", "int F = 1", 2}, {"N.C", "int G = 2", 1},
		}},
		{"a type's parameter count is part of its name", "class Box<T, U> where T : class { int F = 1; }", []member{
			{"", "class Box < T , U > where T : class", 0}, {"Box`2", "int F = 1", 1},
		}},
		{"a record before a name opens a type", "record R(int X) { int F = 1; } record class S { int G = 2; }", []member{
			{"", "record R ( int X )", 0}, {"R", "int F = 1", 1}, {"", "record class S", 0}, {"S", "int G = 2", 1},
		}},
		{"a record after a modifier and before ( is a constructor of a type named record", "class @record { public record() { int F = 1; } int G = 2; }", []member{
			{"", "class record", 0}, {"record", "public record ( )", 1}, {"record", "int G = 2", 1},
		}},
		{"a method whose return type is qualified through record opens no scope", "class @record { public class Result { } }\nclass P\n{\n    static record.Result M() { int x = 2; return null; }\n    static int F = 1;\n}\n", []member{
			{"", "class record", 0}, {"record", "public class Result", 1}, {"", "class P", 0}, {"P", "static record . Result M ( )", 1}, {"P", "static int F = 1", 1},
		}},
		{"block bodied operators end at their blocks", "class Q\n{\n    public static bool operator ==(Q a, Q b) { return true; }\n    public static bool operator !=(Q a, Q b) { return false; }\n    public static bool operator >=(Q a, Q b) { return false; }\n    public static bool operator <=(Q a, Q b) { return false; }\n    public void operator +=(Q b) { }\n    static readonly int F = 1;\n}\n", []member{
			{"", "class Q", 0},
			{"Q", "public static bool operator = = ( Q a , Q b )", 1},
			{"Q", "public static bool operator ! = ( Q a , Q b )", 1},
			{"Q", "public static bool operator > = ( Q a , Q b )", 1},
			{"Q", "public static bool operator < = ( Q a , Q b )", 1},
			{"Q", "public void operator + = ( Q b )", 1},
			{"Q", "static readonly int F = 1", 1},
		}},
		{"an initializer block runs to its ;, an expression body to its ;", "class C\n{\n    static int[] A = new[] { 1, 2 };\n    static System.Func<int> L = () => { return 1; };\n    static int P => A.Length;\n    int Q { get; set; }\n    int R;\n}\n", []member{
			{"", "class C", 0}, {"C", "static int [ ] A = new [ ]", 1}, {"C", "static System . Func < int > L = ( )", 1}, {"C", "static int P", 1}, {"C", "int Q", 1}, {"C", "int R", 1},
		}},
		{"an index after an initializer block is part of the field", "class C { static string K = new[] { \"x\" }[0]; int F = 1; }", []member{
			{"", "class C", 0}, {"C", "static string K = new [ ]", 1}, {"C", "int F = 1", 1},
		}},
		{"attribute lists stay out of the head", "using NUnit.Framework;\n[assembly: Parallelizable]\nnamespace N { [TestFixture] class C { [Test, Category(\"a\")] void M() { } } }", []member{
			{"", "using NUnit . Framework", 0}, {"", "namespace N", 0}, {"N", "class C", 0}, {"N.C", "void M ( )", 1},
		}},
		{"using directives and a delegate outside every type", "global using global::System.Text;\nusing System;\nusing static System.Math;\nusing static G<int>;\nusing static N.Outer<int>.Inner;\nusing R = System.Text.RegularExpressions.Regex;\ndelegate int D(int x);\nclass G<T> { }\nnamespace N { class Outer<T> { public class Inner { } } }", []member{
			{"", "global using global : : System . Text", 0},
			{"", "using System", 0},
			{"", "using static System . Math", 0},
			{"", "using static G < int >", 0},
			{"", "using static N . Outer < int > . Inner", 0},
			{"", "using R = System . Text . RegularExpressions . Regex", 0},
			{"", "delegate int D ( int x )", 0},
			{"", "class G < T >", 0},
			{"", "namespace N", 0},
			{"N", "class Outer < T >", 0},
			{"N.Outer`1", "public class Inner", 1},
		}},
		{"the semicolon after a type or enum body is part of it", "class C { };\nenum E { A };\nclass D { }\n", []member{
			{"", "class C", 0}, {"", "enum E", 0}, {"", "class D", 0},
		}},
		{"a type nested in a type joins with + and a namespace with a dot", "namespace N { class Parser { static int R = 1; } }\nclass M { class Parser { static int R = 2; } }\n", []member{
			{"", "namespace N", 0}, {"N", "class Parser", 0}, {"N.Parser", "static int R = 1", 1}, {"", "class M", 0}, {"M", "class Parser", 1}, {"M+Parser", "static int R = 2", 2},
		}},
		{"an object initializer before a later variable is part of the field", "class C { static object Other = new object() { }, L = new(); int F = 1; }", []member{
			{"", "class C", 0}, {"C", "static object Other = new object ( )", 1}, {"C", "int F = 1", 1},
		}},
		{"a file-local type is its own owner", "namespace N;\nfile static class Parser { static int F = 1; }\n", []member{
			{"", "namespace N", 0}, {"N", "file static class Parser", 0}, {"N.file:Parser", "static int F = 1", 1},
		}},
		{"an auto-property's initializer is part of it", "class C { static int P { get; } = 1; static System.Func<int> Q { get; } = () => { return 2; }; int R; }", []member{
			{"", "class C", 0}, {"C", "static int P", 1}, {"C", "static System . Func < int > Q", 1}, {"C", "int R", 1},
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := members(t, c.src)
			if !slices.Equal(got, c.want) {
				t.Errorf("Members:\n got %+v\nwant %+v", got, c.want)
			}
		})
	}
}

// TestMembersRefuses: a file the walk cannot read whole is refused at a
// line, with fixed words.
func TestMembersRefuses(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"a top-level statement", "System.Console.WriteLine(\"setup\");\nclass C { }", "line 1: a statement or member outside a type"},
		{"a top-level local function with a test attribute", "[TestCase(\"a\")]\nvoid M(string s) { }\n", "line 2: a statement or member outside a type"},
		{"a field outside every type", "namespace N { int F = 1; }", "line 1: a statement or member outside a type"},
		{"a top-level local function that returns a function pointer", "static unsafe delegate*<void> GetPointer() { return null; }\nclass C { }", "line 1: a statement or member outside a type"},
		{"a top-level function pointer variable", "delegate*<void> Pointer;\nclass C { }", "line 1: a statement or member outside a type"},
		{"a delegate with a body outside every type", "delegate void D() { }\nclass C { }", "line 1: a statement or member outside a type"},
		{"a top-level constant of a type named record", "const record value = null;\nclass @record { }", "line 1: a statement or member outside a type"},
		{"a member with no terminator", "class C\n{\n    int F\n}", "line 3: a member with no end"},
		{"attributes with no member after them", "class C\n{\n    [Test]\n}", "line 4: attributes with no member after them"},
		{"a } that closes no block", "class C { }\n}", "line 2: a } that closes no block"},
		{"an unterminated block", "class C {\n void M() { }", "line 2: an unterminated block"},
		{"an unterminated initializer", "class C { int[] A = { 1 }", "line 1: an unterminated expression"},
		{"a head that closes more than it opens", "class C { int F = 1); }", "line 1: a member's head closes more than it opens"},
		{"a file-scoped namespace inside another", "namespace A { namespace B; }", "line 1: a file-scoped namespace inside another namespace"},
		{"two file-scoped namespaces", "namespace A;\nnamespace B;\n", "line 2: a file-scoped namespace inside another namespace"},
		{"a lone semicolon outside every type", ";\nclass C { }", "line 1: a statement or member outside a type"},
		{"a using statement", "using (var s = new System.IO.MemoryStream()) { }\nclass C { }", "line 1: a statement or member outside a type"},
		{"a using declaration", "using var s = new System.IO.MemoryStream();\nclass C { }", "line 1: a statement or member outside a type"},
		{"a using declaration of a qualified type", "using System.IO.MemoryStream stream = new();\nclass C { }", "line 1: a statement or member outside a type"},
		{"a using declaration of a generic type", "using Box<int> x = new Box<int>() as Box<int>;\nclass Box<T> : System.IDisposable { public void Dispose() { } }", "line 1: a statement or member outside a type"},
		{"a using declaration of a global-qualified type", "using global::System.IO.MemoryStream stream = new();\nclass C { }", "line 1: a statement or member outside a type"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := Members(codeOf(t, c.src))
			if err == nil || err.Error() != c.want {
				t.Errorf("Members = %v, want %q", err, c.want)
			}
		})
	}
}

// TestDeclaresType: a type head, bodied or not, is a type declaration after
// any modifiers; a namespace, a member, a function pointer and a member-only
// head are not.
func TestDeclaresType(t *testing.T) {
	for src, want := range map[string]bool{
		"public class C":               true,
		"static class C":               true,
		"readonly struct S":            true,
		"interface I":                  true,
		"record R":                     true,
		"public enum E":                true,
		"delegate void D ( )":          true,
		"public class C ( int x ) : B": true,
		"namespace N":                  false,
		"int F":                        false,
		"delegate * < void > P":        false,
		"static void M ( )":            false,
		"class":                        false,
		"record . Result M ( )":        false,
		"const record value = null":    false,
		"required record Value":        false,
	} {
		t.Run(src, func(t *testing.T) {
			if got := DeclaresType(codeOf(t, src)); got != want {
				t.Errorf("DeclaresType(%q) = %v, want %v", src, got, want)
			}
		})
	}
}

// TestAssignment: an = assigns only when no operator character is joined to
// it before and no = or > after, which is how C# reads ==, !=, <=, >=, =>,
// ??= and the compound and shift assignments.
func TestAssignment(t *testing.T) {
	for _, c := range []struct {
		src  string
		at   int
		want bool
	}{
		{"x = 1", 1, true},
		{"x=1", 1, true},
		{"Name = \"a\"", 1, true},
		{"} = new()", 1, true},
		{"a == b", 1, false},
		{"a == b", 2, false},
		{"a != b", 2, false},
		{"a <= b", 2, false},
		{"a >= b", 2, false},
		{"x => 1", 1, false},
		{"a ??= b", 3, false},
		{"a += b", 2, false},
		{"a -= b", 2, false},
		{"a *= b", 2, false},
		{"a /= b", 2, false},
		{"a %= b", 2, false},
		{"a &= b", 2, false},
		{"a |= b", 2, false},
		{"a ^= b", 2, false},
		{"a <<= b", 3, false},
		{"a >>= b", 3, false},
		{"a >>>= b", 4, false},
		{"a > = b", 2, true},
		{"a = = b", 1, true},
		{"x", 0, false},
	} {
		t.Run(strings.ReplaceAll(c.src, "/", "slash")+" at "+strconv.Itoa(c.at), func(t *testing.T) {
			if got := Assignment(codeOf(t, c.src), c.at); got != c.want {
				t.Errorf("Assignment(%q, %d) = %v, want %v", c.src, c.at, got, c.want)
			}
		})
	}
}

// TestModifier: the C# modifiers a member's or a type's head opens with
// (the language specification's member and type modifiers), never a
// verbatim name or another keyword.
func TestModifier(t *testing.T) {
	for _, m := range []string{"public", "private", "internal", "protected", "static", "readonly", "new", "const", "volatile", "unsafe", "async", "virtual", "override", "sealed", "abstract", "extern", "partial", "file", "ref", "required"} {
		t.Run(m, func(t *testing.T) {
			if code := codeOf(t, m+" @"+m); !Modifier(code[0]) || Modifier(code[1]) {
				t.Errorf("Modifier %v, @%s %v", Modifier(code[0]), m, Modifier(code[1]))
			}
		})
	}
	for _, w := range []string{"class", "enum", "void", "record", "operator"} {
		t.Run("not "+w, func(t *testing.T) {
			if code := codeOf(t, w); Modifier(code[0]) {
				t.Errorf("%s read as a modifier", w)
			}
		})
	}
}
