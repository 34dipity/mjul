package instrument_test

import (
	"cmp"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/P4suta/mjul/internal/instrument"
)

func candidatesOf(t *testing.T, p instrument.Package, operators ...string) []instrument.Candidate {
	t.Helper()
	d, err := instrument.Discover(p, everyOperator(t))
	if err != nil {
		t.Fatal(err)
	}
	var kept []instrument.Candidate
	for _, c := range d.Candidates {
		if slices.Contains(operators, c.Key().Fields().Operator) {
			kept = append(kept, c)
		}
	}
	return kept
}

func embed(t *testing.T, p instrument.Package, operators ...string) instrument.Embedding {
	t.Helper()
	e, err := instrument.Embed(p, candidatesOf(t, p, operators...))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func rewritten(e instrument.Embedding, path string) string {
	for _, f := range e.Files {
		if f.Path == path {
			return string(f.Source)
		}
	}
	return ""
}

type formCase struct {
	name      string
	source    string
	operators []string
	want      string
}

var formCases = []formCase{
	{
		name: "arithmetic operators call generic helpers",
		source: `package p

func f(a, b int) int {
	return a + b*2 - a%b
}
`,
		operators: []string{"arithmetic"},
		want: `package p

func f(a, b int) int {
	return mjulSub(2, mjulAdd(0, a, mjulMul(1, b, 2)), mjulRem(3, a, b))
}
`,
	},
	{
		name: "bitwise operators and shifts call generic helpers",
		source: `package p

func f(a, b int, u uint) (int, int) {
	return a&b | a, a ^ b&^a<<u
}
`,
		operators: []string{"bitwise"},
		want: `package p

func f(a, b int, u uint) (int, int) {
	return mjulOr(1, mjulAnd(0, a, b), a), mjulXor(2, a, mjulShl(4, mjulAndNot(3, b, a), u))
}
`,
	},
	{
		name: "comparisons and connectives keep an untyped Boolean result",
		source: `package p

type flag bool

func f(a, b int, s string, p, q *int) (flag, bool) {
	var x flag = a < b
	return x, s >= "m" && p == q || p != nil
}
`,
		operators: []string{"boundary", "negate-comparison", "logical"},
		want: `package p

type flag bool

func f(a, b int, s string, p, q *int) (flag, bool) {
	var x flag = ((mjulLss(1, a, b) != 0) != mjulOn(0))
	return x, ((((((((mjulGeq(3, s, "m") != 0) != mjulOn(2)) != mjulOn(4)) && (((p == q) != mjulOn(5)) != mjulOn(4))) != mjulOn(4)) != mjulOn(6)) || (((p != nil) != mjulOn(7)) != mjulOn(6))) != mjulOn(6))
}
`,
	},
	{
		name: "conditions evaluate nothing under a constant variant",
		source: `package p

func f(a, b int) int {
	if a > b {
		return a
	}
	for i := 0; i < b; i++ {
		a++
	}
	return b
}
`,
		operators: []string{"negate-condition", "branch-constant"},
		want: `package p

func f(a, b int) int {
	if mjulOn(1) || !mjulOn(2) && ((a > b) != mjulOn(0)) {
		return a
	}
	for i := 0; !mjulOn(4) && ((i < b) != mjulOn(3)); i++ {
		a++
	}
	return b
}
`,
	},
	{
		name: "a named Boolean result keeps its type",
		source: `package p

type B bool

func f(x, y B) (any, B) {
	z := x && y
	return !x, z
}

func g[T ~bool](x T) any { return !x }
`,
		operators: []string{"logical", "negate-condition"},
		want: `package p

type B bool

func f(x, y B) (any, B) {
	z := B((((bool(x) != mjulOn(0)) && (bool(y) != mjulOn(0))) != mjulOn(0)))
	return B((bool(!x) != mjulOn(1))), z
}

func g[T ~bool](x T) any { return T((bool(!x) != mjulOn(2))) }
`,
	},
	{
		name: "a form right after a keyword",
		source: `package p

func f(ch chan int, x int) int {
	if<-ch > 0 {
		return-x
	}
	return x
}
`,
		operators: []string{"negate-condition", "invert-negative"},
		want: `package p

func f(ch chan int, x int) int {
	if ((<-ch > 0) != mjulOn(0)) {
		return mjulNeg(-x, 1)
	}
	return x
}
`,
	},
	{
		name: "Boolean constants and unary operators",
		source: `package p

func f(b bool, x int) (bool, int) {
	return b == true || !b, -x
}
`,
		operators: []string{"boolean", "negate-condition", "invert-negative"},
		want: `package p

func f(b bool, x int) (bool, int) {
	return b == (mjulOn(0) != true) || (!b != mjulOn(1)), mjulNeg(-x, 2)
}
`,
	},
	{
		name: "statements switch between the original and the mutated copy",
		source: `package p

func g(int) {}

func f(a, b int, m map[string]int) int {
	a++
	b -= a
	m["k"] *= 2
	a = b
	g(a)
	return a
}
`,
		operators: []string{"increment", "assignment", "statement-deletion", "call-deletion", "return-zero"},
		want: `package p

func g(int) {}

func f(a, b int, m map[string]int) int {
	if mjulOn(0) { a-- } else { a++ }
	if mjulOn(1) { b += a } else { b -= a }
	if mjulOn(2) { m["k"] /= 2 } else { m["k"] *= 2 }
	if !mjulOn(3) { a = b }
	if !mjulOn(4) { g(a) }
	if mjulOn(5) { return 0 }; return a
}
`,
	},
	{
		name: "simple statements in headers run inside a function literal",
		source: `package p

func f(n int) int {
	s := 0
	for i := 0; i < n; i++ {
		s += i
	}
	for j := n; j > 0; j = j - 1 {
		s--
	}
	return s
}
`,
		operators: []string{"increment", "assignment", "statement-deletion"},
		want: `package p

func f(n int) int {
	s := 0
	for i := 0; i < n; func() { if mjulOn(0) { i-- } else { i++ } }() {
		if mjulOn(1) { s -= i } else { s += i }
	}
	for j := n; j > 0; func() { if !mjulOn(2) { j = j - 1 } }() {
		if mjulOn(3) { s++ } else { s-- }
	}
	return s
}
`,
	},
	{
		name: "loop control and zero returns",
		source: `package p

func f(xs []int) (int, error) {
	for _, x := range xs {
		if x < 0 {
			continue
		}
		if x == 0 {
			break
		}
	}
	return -len(xs), nil
}
`,
		operators: []string{"loop-control", "return-zero", "invert-negative"},
		want: `package p

func f(xs []int) (int, error) {
	for _, x := range xs {
		if x < 0 {
			if mjulOn(0) { break }; continue
		}
		if x == 0 {
			if mjulOn(1) { continue }; break
		}
	}
	if mjulOn(2) { return 0, nil }; return mjulNeg(-len(xs), 3), nil
}
`,
	},
	{
		name: "a copied statement that spans lines restores the line of the original",
		source: `package p

func f(a []int, i int) {
	a[i+
		1]++
}
`,
		operators: []string{"increment", "arithmetic"},
		want: `package p

func f(a []int, i int) {
	if mjulOn(1) { a[mjulAdd(0, i,
		1)]-- } else { /*line :4:2*/a[mjulAdd(0, i,
		1)]++ }
}
`,
	},
	{
		name: "an untyped operand keeps the type that it had",
		source: `package p

type mask uint64

func f(n uint, m mask) (uint64, mask, uint64) {
	var a uint64 = 1 << n
	return a, m & (1 << n), (1 << n) + 1
}

func g(x int) int { return x << 2.0 }
`,
		operators: []string{"arithmetic", "bitwise"},
		want: `package p

type mask uint64

func f(n uint, m mask) (uint64, mask, uint64) {
	var a uint64 = mjulShl(0, uint64(1), n)
	return a, mjulAnd(1, m, (mjulShl(2, mask(1), n))), mjulAdd(4, (mjulShl(3, uint64(1), n)), 1)
}

func g(x int) int { return mjulShl(5, x, uint(2.0)) }
`,
	},
	{
		name: "an untyped operand of a type parameter, an imported type, or an alias",
		source: `package p

import "strings"

type alias = uint64

func g[T ~uint64](n uint) T { return 1 << n }

func h(n uint) strings.Count { return 1 << n }

func k(n uint) alias { return 1 << n }
`,
		operators: []string{"bitwise"},
		want: `package p

import "strings"

type alias = uint64

func g[T ~uint64](n uint) T { return mjulShl(0, T(1), n) }

func h(n uint) strings.Count { return mjulShl(1, strings.Count(1), n) }

func k(n uint) alias { return mjulShl(2, alias(1), n) }
`,
	},
	{
		name: "simple statements in if and switch headers",
		source: `package p

func g(int) {}

func f(s, n int) int {
	if s = s + n; s > n {
		return s
	}
	switch g(s); {
	}
	return n
}
`,
		operators: []string{"statement-deletion", "call-deletion"},
		want: `package p

func g(int) {}

func f(s, n int) int {
	if func() { if !mjulOn(0) { s = s + n } }(); s > n {
		return s
	}
	switch func() { if !mjulOn(1) { g(s) } }(); {
	}
	return n
}
`,
	},
}

var unitCases = []formCase{
	{
		name: "a statement whose operand a later call changes switches as a whole",
		source: `package p

var g int

func bump() int { g++; return 0 }

func sink(x, y int) {}

func f() int {
	sink(g+1, bump())
	if sink(g*2, bump()); g > 0 {
		return g -
			1 + bump()
	}
	return g + 1 + bump()
}
`,
		operators: []string{"arithmetic"},
		want: `package p

var g int

func bump() int { g++; return 0 }

func sink(x, y int) {}

func f() int {
	if mjulOn(0) { sink(g-1, bump()) } else { sink(g+1, bump()) }
	if func() { if mjulOn(1) { sink(g/2, bump()) } else { sink(g*2, bump()) } }(); g > 0 {
		if mjulOn(2) { return g +
			1 + bump() } else { /*line :12:3*/return mjulAdd(3, g -
			1, bump()) }
	}
	if mjulOn(4) { return g - 1 + bump() } else { return mjulAdd(5, g + 1, bump()) }
}
`,
	},
	{
		name: "a definition and a declaration switch their values inside a function literal",
		source: `package p

var g int

func bump() int { g++; return 0 }

var initial = g + 1 + bump()

func f(m map[int]bool) (uint64, bool) {
	x, y := g+1, bump()
	var z uint64 = uint64(g) * 2 + uint64(bump()+x+y)
	_, ok := m[g-1+bump()]
	return z, ok
}
`,
		operators: []string{"arithmetic"},
		want: `package p

var g int

func bump() int { g++; return 0 }

var initial = func() (mjulR0 int) { if mjulOn(0) { mjulR0 = g - 1 + bump(); return }; mjulR0 = mjulAdd(1, g + 1, bump()); return }()

func f(m map[int]bool) (uint64, bool) {
	x, y := func() (mjulR0 int, mjulR1 int) { if mjulOn(2) { mjulR0, mjulR1 = g-1, bump(); return }; mjulR0, mjulR1 = g+1, bump(); return }()
	var z uint64 = func() (mjulR0 uint64) { if mjulOn(3) { mjulR0 = uint64(g) / 2 + uint64(bump()+x+y); return }; mjulR0 = mjulAdd(4, uint64(g) * 2, uint64(mjulAdd(6, mjulAdd(5, bump(), x), y))); return }()
	_, ok := func() (mjulR0 bool, mjulR1 bool) { if mjulOn(7) { mjulR0, mjulR1 = m[g+1+bump()]; return }; mjulR0, mjulR1 = m[mjulAdd(8, g-1, bump())]; return }()
	return z, ok
}
`,
	},
	{
		name: "a switch tag, a case, a range, and a type switch switch inside a function literal",
		source: `package p

var g int

func bump() int { g++; return 0 }

func list(x, y int) []int { return []int{x, y} }

func f() int {
	switch g + 1 + bump() {
	case g * 2 + bump():
	}
	for range list(g-1, bump()) {
	}
	switch v := any(g / 2 + bump()).(type) {
	case int:
		return v
	}
	return 0
}
`,
		operators: []string{"arithmetic"},
		want: `package p

var g int

func bump() int { g++; return 0 }

func list(x, y int) []int { return []int{x, y} }

func f() int {
	switch func() int { if mjulOn(0) { return g - 1 + bump() }; return mjulAdd(1, g + 1, bump()) }() {
	case func() int { if mjulOn(2) { return g / 2 + bump() }; return mjulAdd(3, g * 2, bump()) }():
	}
	for range func() []int { if mjulOn(4) { return list(g+1, bump()) }; return list(g-1, bump()) }() {
	}
	switch v := func() any { if mjulOn(5) { return any(g * 2 + bump()) }; return any(mjulAdd(6, g / 2, bump())) }().(type) {
	case int:
		return v
	}
	return 0
}
`,
	},
	{
		name: "a condition switches as a Boolean chain",
		source: `package p

type B bool

var g int

func bump() int { g++; return 0 }

func both(x bool, y int) B { return B(x && y == 0) }

func f() int {
	if both(g+1 > 0, bump()) {
		return 1
	}
	for g < 10 && g+1 > bump() {
	}
	return 0
}
`,
		operators: []string{"arithmetic", "boundary"},
		want: `package p

type B bool

var g int

func bump() int { g++; return 0 }

func both(x bool, y int) B { return B(x && y == 0) }

func f() int {
	if (mjulOn(1) && bool(both(g+1 >= 0, bump())) || !mjulOn(1) && (mjulOn(0) && bool(both(g-1 > 0, bump())) || !mjulOn(0) && bool(both(g+1 > 0, bump())))) {
		return 1
	}
	for (mjulOn(3) && (g < 10 && g-1 > bump()) || !mjulOn(3) && ((mjulLss(2, g, 10) != 0) && (mjulGtr(4, g+1, bump()) != 0))) {
	}
	return 0
}
`,
	},
}

func TestEmbedSwitchesTheSmallestUnitThatKeepsEvaluationOrder(t *testing.T) {
	for _, c := range unitCases {
		t.Run(c.name, func(t *testing.T) {
			p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(c.source)})
			e := embed(t, p, c.operators...)
			if got := rewritten(e, "p/p.go"); got != c.want {
				t.Errorf("rewritten file:\n%s\nwant:\n%s", got, c.want)
			}
			if len(e.Failures) > 0 || len(e.Skips) > 0 {
				t.Errorf("failures %v, skips %v", e.Failures, e.Skips)
			}
			checkEmbedding(t, p, e)
		})
	}
}

func TestEmbedPreservesReadsThatAnotherArgumentCanChange(t *testing.T) {
	for _, tc := range []struct {
		name, declarations, body, operand, effect string
		whole                                     bool
	}{
		{"captured local", "", "x := 1; effect := func() int { x++; return 0 }; ", "x", "effect()", true},
		{"explicit address", "func touch(p *int) int { (*p)++; return 0 }", "x := 1; ", "x", "touch(&x)", true},
		{"pointer receiver", "type N int; func (p *N) touch() int { (*p)++; return 0 }", "x := N(1); ", "int(x)", "x.touch()", true},
		{"array slice", "func touch(p []int) int { p[0]++; return 0 }", "x := [1]int{1}; p := x[:]; ", "x[0]", "touch(p)", true},
		{"pure builtin", "var x int", "p := []int{1}; ", "x", "len(p)", false},
		{"unaliased local", "func effect() int { return 0 }", "x := 1; ", "x", "effect()", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "package p\n" + tc.declarations + "\nfunc pair(a, b int) int { return a }\nfunc f() int { " + tc.body + "return pair(" + tc.operand + "+1, " + tc.effect + ") }\n"
			file := instrument.File{Path: "p/" + strings.ReplaceAll(tc.name, " ", "_") + ".go", Source: []byte(source)}
			p := pkg(t, "go1.26", file)
			e := embed(t, p, "arithmetic")
			got := rewritten(e, file.Path)
			if tc.whole {
				branch := "if mjulOn(0) { return pair(" + tc.operand + "-1, " + tc.effect + ") }"
				if !strings.Contains(got, branch) {
					t.Errorf("the argument read moved out of the return statement:\n%s", got)
				}
			} else if !strings.Contains(got, "return pair(mjulAdd(0, "+tc.operand+", 1), "+tc.effect+")") {
				t.Errorf("an independent read did not use the expression helper:\n%s", got)
			}
			checkEmbedding(t, p, e)
		})
	}
}

func TestEmbedSkipsAnOperandWhoseOrderNoUnitCanKeep(t *testing.T) {
	cases := []struct {
		name   string
		source string
		line   string
		reason instrument.SkipReason
	}{
		{
			name: "a select case",
			source: `package p

var g int

func bump() int { g++; return 0 }

func f(c chan int) {
	select {
	case c <- g + 1 + bump():
	}
}
`,
			line:   "case c <- g + 1 + bump():",
			reason: instrument.UnkeepableOrder,
		},
		{
			name: "a range over an array, which a single variable may leave unevaluated",
			source: `package p

var g int

func bump() int { g++; return 0 }

func f() {
	for range [2]int{g + 1, bump()} {
	}
}
`,
			line:   "for range [2]int{g + 1, bump()} {",
			reason: instrument.UnkeepableOrder,
		},
		{
			name: "a definition that calls recover",
			source: `package p

var g int

func bump() int { g++; return 0 }

func f() {
	defer func() {
		x, r := g + 1 + bump(), recover()
		_, _ = x, r
	}()
}
`,
			line:   "x, r := g + 1 + bump(), recover()",
			reason: instrument.RecoverInFunctionLiteral,
		},
		{
			name: "a definition of a type that the closure can't name",
			source: `package p

var g int

func pair(x, y int) struct{ a, b int } { return struct{ a, b int }{x, y} }

func bump() int { g++; return 0 }

func f() {
	p := pair(g + 1, bump())
	_ = p
}
`,
			line:   "p := pair(g + 1, bump())",
			reason: instrument.UnspellableType,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(c.source)})
			e := embed(t, p, "arithmetic")
			lines := strings.Split(c.source, "\n")
			wrong := slices.ContainsFunc(e.Skips, func(s instrument.Skip) bool {
				return s.Reason != c.reason || strings.TrimSpace(lines[s.Start.Line-1]) != c.line
			})
			if len(e.Skips) == 0 || wrong {
				t.Errorf("skips %v", e.Skips)
			}
			checkEmbedding(t, p, e)
		})
	}
}

func TestEmbedRewritesEverySiteIntoItsForm(t *testing.T) {
	for _, c := range formCases {
		t.Run(c.name, func(t *testing.T) {
			p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(c.source)})
			e := embed(t, p, c.operators...)
			if got := rewritten(e, "p/p.go"); got != c.want {
				t.Errorf("rewritten file:\n%s\nwant:\n%s", got, c.want)
			}
			if len(e.Failures) > 0 || len(e.Skips) > 0 {
				t.Errorf("failures %v, skips %v", e.Failures, e.Skips)
			}
			if len(e.Guards) != len(candidatesOf(t, p, c.operators...)) {
				t.Errorf("%d guards for %d candidates", len(e.Guards), len(candidatesOf(t, p, c.operators...)))
			}
		})
	}
}

func TestEmbedSkipsASiteWhoseTypeItCannotSpell(t *testing.T) {
	cases := []struct {
		name     string
		source   string
		operator string
		line     int
	}{
		{
			name: "the result of a negation of an unexported Boolean type of another package",
			source: `package p

import "strings"

func f() any {
	x := strings.Ready()
	return !x
}
`,
			operator: "negate-condition",
			line:     7,
		},
		{
			name: "a shadowed type",
			source: `package p

type mask uint64

func f(n uint) mask {
	mask := 0
	_ = mask
	return 1 << n
}
`,
			line: 8,
		},
		{
			name: "an unexported type of another package",
			source: `package p

import "strings"

func f(n uint) {
	x := strings.Tally()
	x = 1 << n
	_ = x
}
`,
			line: 7,
		},
		{
			name: "an instantiated generic type",
			source: `package p

type Num[T any] uint64

func f(n uint) Num[int] { return 1 << n }
`,
			line: 5,
		},
		{
			name: "a shift count that needs a shadowed uint",
			source: `package p

func f(x int, uint int) int { return x<<2.0 + uint }
`,
			line: 3,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			operator := cmp.Or(c.operator, "bitwise")
			e := embed(t, pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(c.source)}), operator)
			if len(e.Guards) != 0 || len(e.Files) != 0 {
				t.Errorf("guards %v, files %v", e.Guards, e.Files)
			}
			if len(e.Skips) != 1 || e.Skips[0].Reason != instrument.UnspellableType || e.Skips[0].Start.Line != c.line {
				t.Errorf("skips %v", e.Skips)
			}
		})
	}
}

func TestEmbedSkipsAHeaderStatementThatCallsRecover(t *testing.T) {
	source := `package p

func f() (err any) {
	defer func() {
		if err = recover(); err != nil {
			err = 1
		}
	}()
	return nil
}
`
	e := embed(t, pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(source)}), "statement-deletion")
	if len(e.Guards) != 1 || e.Guards[0].Fields().Start.Line != 6 {
		t.Errorf("guards %v", e.Guards)
	}
	if len(e.Skips) != 1 || e.Skips[0].Reason != instrument.RecoverInFunctionLiteral || e.Skips[0].Start.Line != 5 {
		t.Errorf("skips %v", e.Skips)
	}
}

func TestEmbedSkipsAPackageThatRedeclaresAPredeclaredIdentifier(t *testing.T) {
	source := `package p

func len(xs []int) int { return 0 }

func f(a, b int) int { return a + b }
`
	e := embed(t, pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(source)}), "arithmetic")
	if len(e.Guards) != 0 || len(e.Files) != 0 || e.Runtime.Path != "" {
		t.Errorf("guards %v, files %v, runtime %q", e.Guards, e.Files, e.Runtime.Path)
	}
	if len(e.Skips) != 1 || e.Skips[0].Reason != instrument.RedeclaredPredeclared {
		t.Errorf("skips %v", e.Skips)
	}
}

func TestEmbeddingUsesTheCurrentPackageAndTestSources(t *testing.T) {
	const original = "package p\nfunc add(a, b int) int {return a+b}\n"
	p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(original)})
	candidates := candidatesOf(t, p, "arithmetic")
	for _, tc := range []struct{ main, test string }{
		{"package p\nfunc bad( {", ""},
		{"package p\nfunc add(a, b int) int {return missing}\n", ""},
		{"package p\nfunc add(a, b int) int {return a*b}\n", ""},
		{original, "package p\nfunc broken( {"},
	} {
		current := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(tc.main)})
		if tc.test != "" {
			current.TestFiles = []instrument.File{{Path: "p/p_test.go", Source: []byte(tc.test)}}
		}
		if _, err := instrument.Embed(current, candidates); err == nil {
			t.Errorf("accepted candidates for incompatible source %q and tests %q", tc.main, tc.test)
		}
	}
	for _, tc := range []struct {
		decl    string
		shadows bool
	}{
		{"type bool uint8", true}, {"var false = 1", true}, {"const len = 1", true}, {"func panic() {}", true},
		{"type Receiver struct{}; func (Receiver) len() {}", false}, {"func example() { len := 1; _ = len }", false},
	} {
		p.TestFiles = []instrument.File{{Path: "p/p_test.go", Source: []byte("package p\n" + tc.decl + "\n")}}
		e, err := instrument.Embed(p, candidates)
		if err != nil {
			t.Fatal(err)
		}
		if tc.shadows {
			if len(e.Guards) != 0 || len(e.Skips) != len(candidates) || e.Skips[0].Reason != instrument.RedeclaredPredeclared {
				t.Errorf("%s produced guards %v, skips %v", tc.decl, e.Guards, e.Skips)
			}
		} else if len(e.Guards) != len(candidates) || len(e.Skips) != 0 {
			t.Errorf("local name %s suppressed a package guard", tc.decl)
		}
	}
}

func TestEmbedChoosesAPrefixAndARuntimeFileThatThePackageDoesNotUse(t *testing.T) {
	p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte("package p\n\nvar mjulCount int\n\nfunc f(a, b int) int { return a + b }\n")})
	if e := embed(t, p, "arithmetic"); e.Prefix != "mjul0" || e.Runtime.Path != "p/mjul0_guard.go" {
		t.Errorf("first free numbered prefix and filename = %q, %q", e.Prefix, e.Runtime.Path)
	}
	p.TestFiles = []instrument.File{{Path: "p/p_test.go", Source: []byte("package p\n\nvar mjul0Seen = 1\n")}}
	p.DirectoryFiles = []string{"p.go", "p_test.go", "mjul1_guard.go", "mjul1_guard2.go"}
	e := embed(t, p, "arithmetic")
	if e.Prefix != "mjul1" || e.Runtime.Path != "p/mjul1_guard3.go" {
		t.Errorf("prefix %q, runtime %q", e.Prefix, e.Runtime.Path)
	}
	if got, want := rewritten(e, "p/p.go"), "package p\n\nvar mjulCount int\n\nfunc f(a, b int) int { return mjul1Add(0, a, b) }\n"; got != want {
		t.Errorf("rewritten file:\n%s\nwant:\n%s", got, want)
	}
}

func TestExternalTestDeclarationsHaveTheirOwnPackageScope(t *testing.T) {
	p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte("package p\nfunc Add(a, b int) int { return a + b }\n")})
	for _, decl := range []string{"const len = 7", "var mjulCount = 1"} {
		p.TestFiles = []instrument.File{{Path: "p/external_test.go", Source: []byte("package p_test\n" + decl + "\n")}}
		e := embed(t, p, "arithmetic")
		if len(e.Guards) != 1 || len(e.Skips) != 0 || e.Prefix != "mjul" {
			t.Errorf("external declaration %q produced prefix %q, %d guards, and skips %v", decl, e.Prefix, len(e.Guards), e.Skips)
		}
	}
}

func TestEmbedLeavesAPackageWithoutCandidatesAlone(t *testing.T) {
	e, err := instrument.Embed(pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte("package p\n")}), nil)
	if err != nil || len(e.Files) != 0 || e.Runtime.Path != "" || e.Prefix != "" || len(e.Guards) != 0 {
		t.Errorf("Embed(no candidates) = %+v, %v", e, err)
	}
}

func TestTheRuntimeDeclaresOnlyPrefixedNamesAndListsTheGuardsInOrder(t *testing.T) {
	p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte("package p\n\nfunc f(a, b int) int { return a + b - a }\n")})
	e := embed(t, p, "arithmetic")
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, e.Runtime.Path, e.Runtime.Source, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	if !ast.IsGenerated(file) || file.Name.Name != "p" {
		t.Errorf("generated %v, package %s", ast.IsGenerated(file), file.Name.Name)
	}
	if !strings.Contains(string(e.Runtime.Source), "//go:build go1.21\n") {
		t.Error("the runtime doesn't require the language version of generics")
	}
	var ids []string
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if !strings.HasPrefix(d.Name.Name, e.Prefix) {
				t.Errorf("the runtime declares the function %s", d.Name.Name)
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.ImportSpec:
					if s.Name == nil || !strings.HasPrefix(s.Name.Name, e.Prefix) {
						t.Errorf("the runtime imports %s without a prefixed name", s.Path.Value)
					}
				case *ast.TypeSpec:
					if !strings.HasPrefix(s.Name.Name, e.Prefix) {
						t.Errorf("the runtime declares the type %s", s.Name.Name)
					}
				case *ast.ValueSpec:
					for i, name := range s.Names {
						if !strings.HasPrefix(name.Name, e.Prefix) {
							t.Errorf("the runtime declares the value %s", name.Name)
						}
						if name.Name == e.Prefix+"IDs" {
							lit, ok := s.Values[i].(*ast.CompositeLit)
							if !ok {
								t.Fatalf("%sIDs isn't a composite literal", e.Prefix)
							}
							for _, elt := range lit.Elts {
								if b, ok := elt.(*ast.BasicLit); ok {
									id, err := strconv.Unquote(b.Value)
									if err != nil {
										t.Fatal(err)
									}
									ids = append(ids, id)
								}
							}
						}
					}
				}
			}
		}
	}
	var want []string
	for _, k := range e.Guards {
		want = append(want, k.ID().String())
	}
	if !slices.Equal(ids, want) || len(want) != 2 {
		t.Errorf("guard table %v, want %v", ids, want)
	}
}

func embeddedSources(e instrument.Embedding, p instrument.Package) map[string][]byte {
	sources := map[string][]byte{}
	for _, f := range p.Files {
		sources[f.Path] = f.Source
	}
	for _, f := range e.Files {
		sources[f.Path] = f.Source
	}
	if e.Runtime.Path != "" {
		sources[e.Runtime.Path] = e.Runtime.Source
	}
	return sources
}

type span struct {
	file       string
	start, end int
}

func declarationLines(t *testing.T, path string, source []byte) []span {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, source, parser.ParseComments)
	if err != nil {
		t.Fatalf("%s doesn't parse: %v\n%s", path, err, source)
	}
	var lines []span
	for _, d := range file.Decls {
		start, end := fset.PositionFor(d.Pos(), true), fset.PositionFor(d.End(), true)
		lines = append(lines, span{start.Filename, start.Line, end.Line})
	}
	return lines
}

func TestCopiedExpressionsKeepTheSourceLinesOfNestedCalls(t *testing.T) {
	const path = "p/p.go"
	const source = `package p
var global int
func assignmentMarker() int { return global }
func conditionMarker() int { return global }
func tagMarker() int { return global }
func statementMarker() int { return global }
func add(a, b int) int { return a + b }

//line query.go:120:1
func probe() int {
	x := add(global + 1 + global,
		assignmentMarker())
	if global + 2 + global <
		conditionMarker() {
		x++
	}
	switch add(global + 3 + global,
		tagMarker()) {
	case 0:
		x++
	}
	return add(global + 4 + global,
		statementMarker()) + x
}
`
	locations := func(data string) map[string][]token.Position {
		t.Helper()
		fs := token.NewFileSet()
		file, err := parser.ParseFile(fs, path, data, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string][]token.Position{}
		ast.Inspect(file, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if id, ok := call.Fun.(*ast.Ident); ok && strings.HasSuffix(id.Name, "Marker") {
					got[id.Name] = append(got[id.Name], fs.PositionFor(id.Pos(), true))
				}
			}
			return true
		})
		return got
	}
	p := pkg(t, "go1.26", instrument.File{Path: path, Source: []byte(source)})
	embedding := embed(t, p, "arithmetic", "boundary")
	after := locations(rewritten(embedding, path))
	for name, original := range locations(source) {
		copies := after[name]
		if len(copies) < 3 {
			t.Errorf("expected copies of %s in the selected branches, got %v", name, copies)
		}
		for _, at := range copies {
			if at.Filename != original[0].Filename || at.Line != original[0].Line {
				t.Errorf("copy of %s moved from %s to %s", name, original[0], at)
			}
		}
	}
}

func TestEmbeddingRetainsCommentsBetweenAnOperatorAndItsOperands(t *testing.T) {
	const path = "p/p.go"
	const source = "package p\nfunc add(a, b int) int {\n\treturn a /* first operand */ + // second operand\n\t\tb\n}\n"
	p := pkg(t, "go1.26", instrument.File{Path: path, Source: []byte(source)})
	e := embed(t, p, "arithmetic")
	checkEmbedding(t, p, e)
	got := rewritten(e, path)
	if len(e.Guards) != 1 || !strings.Contains(got, "a /* first operand */ , // second operand\n\t\tb") {
		t.Errorf("operator replacement changed its adjacent comments:\n%s", got)
	}
}

func checkEmbedding(t *testing.T, p instrument.Package, e instrument.Embedding) {
	t.Helper()
	if err := typeCheck(t, importer(t), embeddedSources(e, p)); err != nil {
		t.Errorf("the embedding doesn't type-check: %v", err)
	}
	for _, f := range e.Files {
		i := slices.IndexFunc(p.Files, func(o instrument.File) bool { return o.Path == f.Path })
		if i < 0 {
			t.Errorf("the embedding rewrites %s, which the package doesn't hold", f.Path)
			continue
		}
		if got, want := declarationLines(t, f.Path, f.Source), declarationLines(t, f.Path, p.Files[i].Source); !slices.Equal(got, want) {
			t.Errorf("%s moves its declarations from %v to %v:\n%s", f.Path, want, got, f.Source)
		}
	}
}

var validityCases = []discoveryCase{
	{name: "a file whose own line directive renames it", source: `package p

func a(xs []int, i int) {
	xs[i+
		1]++
}

//line other.go:100
func b(xs []int, i int) {
	xs[i+
		1]++
	xs[i]--
}

//line :200
func c(xs []int, i int) {
	xs[i+
		1]++
}
`},
	{name: "loops that end a function in every terminating position", source: `package p

func f(c bool) int {
	if c {
		return 1
	} else {
		for {
			if c {
				continue
			}
		}
	}
}

func g(c bool) int {
	switch {
	case c:
		return 1
	default:
		panic("x")
	}
}

func h() func() int {
	return func() int {
	L:
		for {
			continue L
		}
	}
}

func m(c bool) int {
	{
		for {
			if c {
				continue
			}
		}
	}
}

func n(c bool) int {
	for {
		select {
		default:
			if c {
				continue
			}
		}
	}
}

func q(c bool) int {
L:
	for {
		for {
			if c {
				continue L
			}
			break
		}
	}
}

func r(c bool) int {
	goto L
L:
	for {
		if c {
			continue
		}
	}
}

func s(c bool) int {
	{
		for {
			if c {
				continue
			}
		};
	};;
}
`},
}

func TestEveryEmbeddingTypeChecksAndKeepsEveryDeclarationOnItsLines(t *testing.T) {
	cases := slices.Concat(discoveryCases, validityCases)
	for _, c := range slices.Concat(formCases, unitCases) {
		cases = append(cases, discoveryCase{name: c.name, source: c.source})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(c.source)})
			d, err := instrument.Discover(p, everyOperator(t))
			if err != nil {
				t.Fatal(err)
			}
			e, err := instrument.Embed(p, d.Candidates)
			if err != nil {
				t.Fatal(err)
			}
			if len(e.Failures) > 0 {
				t.Errorf("failures %v", e.Failures)
			}
			if len(e.Guards)+len(e.Skips) != len(d.Candidates) {
				t.Errorf("%d guards and %d skips for %d candidates", len(e.Guards), len(e.Skips), len(d.Candidates))
			}
			checkEmbedding(t, p, e)
		})
	}
}

func FuzzEmbedKeepsAPackageValidAndItsLinesInPlace(f *testing.F) {
	for _, c := range slices.Concat(discoveryCases, validityCases) {
		f.Add(c.source)
	}
	for _, c := range slices.Concat(formCases, unitCases) {
		f.Add(c.source)
	}
	f.Fuzz(func(t *testing.T, source string) {
		p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(source)})
		d, err := instrument.Discover(p, everyOperator(t))
		if err != nil {
			return
		}
		checkCandidates(t, importer(t), []byte(source), d)
		e, err := instrument.Embed(p, d.Candidates)
		if err != nil {
			t.Fatalf("Embed refused a package that Discover accepted: %v\n%s", err, source)
		}
		checkEmbedding(t, p, e)
	})
}

func TestEmbedOnlyRewritesFilesWithLiveGuardsAndAvoidsExistingFileNames(t *testing.T) {
	p := pkg(t, "go1.26",
		instrument.File{Path: "p/main.go", Source: []byte("package p\nfunc add(a,b int) int {return a+b}\n")},
		instrument.File{Path: "p/mjul_guard.go", Source: []byte("package p\nvar version = 1\n")},
	)
	p.TestFiles = []instrument.File{{Path: "p/mjul_guard2.go", Source: []byte("package p\n")}}
	e := embed(t, p, "arithmetic")
	if len(e.Files) != 1 || e.Files[0].Path != "p/main.go" || e.Runtime.Path != "p/mjul_guard3.go" {
		t.Fatalf("rewritten files %v, runtime %q", e.Files, e.Runtime.Path)
	}
	checkEmbedding(t, p, e)
}

func TestEmbedKeepsLabelsAndScopeInLoopAndTypeSwitchHeaders(t *testing.T) {
	const path = "p/p.go"
	src := "package p\nfunc f(n int, v any) { Outer: for { switch n++; v.(type) { case int: break Outer; default: continue Outer } } }\n"
	p := pkg(t, "go1.26", instrument.File{Path: path, Source: []byte(src)})
	e := embed(t, p, "loop-control", "increment")
	checkEmbedding(t, p, e)
	got := rewritten(e, path)
	for _, fragment := range []string{"switch func() { if mjulOn(", " { continue Outer }; break Outer", " { break Outer }; continue Outer"} {
		if !strings.Contains(got, fragment) {
			t.Errorf("missing %q in %s", fragment, got)
		}
	}
}

func TestGuardPlacementAccountsForAnActiveMutantsPanicAndSharedOperands(t *testing.T) {
	for _, tc := range []struct {
		operator, expression, want string
	}{
		{"arithmetic", "n * d", "if mjulOn(0) { return pair(n / d, side()) }"},
		{"arithmetic", "n * 3", "return pair(mjulMul(0, n, 3), side())"},
		{"invert-negative", "-global", "if mjulOn(0) { return pair(global, side()) }"},
		{"invert-negative", "-n", "return pair(mjulNeg(-n, 0), side())"},
	} {
		source := "package p\nvar global int\nfunc f(n,d int, side func() int, pair func(int,int) int) int { return pair(" + tc.expression + ", side()) }\n"
		p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(source)})
		e := embed(t, p, tc.operator)
		checkEmbedding(t, p, e)
		if got := rewritten(e, "p/p.go"); !strings.Contains(got, tc.want) {
			t.Errorf("%s: missing %q in %s", tc.expression, tc.want, got)
		}
	}
}

func TestEmbeddingRefusesStaleOrDuplicateSitesBeforeRendering(t *testing.T) {
	const source = "package p\nfunc add(a,b int) int {return a+b}\n"
	one := func(file, code string) instrument.Package {
		return pkg(t, "go1.26", instrument.File{Path: file, Source: []byte(code)})
	}
	p := one("p/p.go", source)
	sites := candidatesOf(t, p, "arithmetic")
	broken := one("p/p.go", strings.Replace(source, "a+b", "a+x", 1))
	var typeErr *instrument.TypeError
	if _, err := instrument.Embed(broken, sites); !errors.As(err, &typeErr) {
		t.Errorf("invalid original returned %v, want the type error", err)
	}
	foreign := p
	foreign.Module = "example.org/other"
	for name, changed := range map[string]instrument.Package{
		"module":     foreign,
		"renamed":    one("p/q.go", source),
		"shorter":    one("p/p.go", "package p\n"),
		"line moved": one("p/p.go", strings.Replace(source, "\nfunc", ";func", 1)),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := instrument.Embed(changed, sites); err == nil {
				t.Error("accepted a stale candidate")
			}
		})
	}
	if _, err := instrument.Embed(p, slices.Concat(sites, sites)); err == nil {
		t.Error("duplicated one candidate in the runtime")
	}
	two := pkg(t, "go1.26", instrument.File{Path: "p/a.go", Source: []byte("package p\n")}, p.Files[0])
	if _, err := instrument.Embed(p, candidatesOf(t, two, "arithmetic")); err == nil {
		t.Error("accepted a candidate from an absent file")
	}
}

func TestGenericIntegerDivisionKeepsTheCallBeforeThePossiblePanic(t *testing.T) {
	for _, constraint := range []string{"~int", "~int | ~float64"} {
		for _, operator := range []string{"*", "/"} {
			source := "package p\nfunc f[T " + constraint + "](x,y T, next func() int, pair func(T,int) int) int { return pair(x " + operator + " y, next()) }\n"
			p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(source)})
			e := embed(t, p, "arithmetic")
			checkEmbedding(t, p, e)
			if got := rewritten(e, "p/p.go"); !strings.Contains(got, "if mjulOn(0) { return pair(") {
				t.Errorf("division for %s can run before next: %s", constraint, got)
			}
		}
	}
}
