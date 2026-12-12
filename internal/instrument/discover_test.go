package instrument_test

import (
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/P4suta/mjul/internal/core/catalog"
	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/patch"
	"github.com/P4suta/mjul/internal/instrument"
)

const stringsSource = `package strings

type Builder struct{ buf []byte }

func (b *Builder) WriteString(s string) (int, error) {
	b.buf = append(b.buf, s...)
	return len(s), nil
}

func Repeat(s string, n int) string { return s }

type Count uint64

type Stats struct{ Total int }

type count uint64

func Tally() count { return 0 }

type ready bool

func Ready() ready { return false }
`

type fakeImporter map[string]*types.Package

func (f fakeImporter) Import(path string) (*types.Package, error) {
	if p, ok := f[path]; ok {
		return p, nil
	}
	return nil, fmt.Errorf("no package %q", path)
}

var fakeSources = map[string]string{
	"strings":       stringsSource,
	"os":            "package os\n\ntype File struct{ name string }\n\nfunc (f *File) Close() error { return nil }\n\nfunc Create(name string) (*File, error) { return &File{name}, nil }\n\nfunc Getenv(key string) string { return key }\n",
	"path/filepath": "package filepath\n\nfunc Join(elem ...string) string { return elem[0] }\n",
	"sync/atomic":   "package atomic\n\ntype Bool struct{ v uint32 }\n\nfunc (x *Bool) Load() bool { return x.v != 0 }\n\nfunc (x *Bool) Swap(b bool) bool { return x.v != 0 }\n",
}

func importer(t testing.TB) types.Importer {
	t.Helper()
	return fakes(t)
}

func fakes(t testing.TB) fakeImporter {
	t.Helper()
	imp := fakeImporter{"unsafe": types.Unsafe}
	for path, source := range fakeSources {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path+".go", source, 0)
		if err != nil {
			t.Fatal(err)
		}
		pkg, err := (&types.Config{}).Check(path, fset, []*ast.File{file}, nil)
		if err != nil {
			t.Fatal(err)
		}
		imp[path] = pkg
	}
	return imp
}

func packageImporter(t testing.TB) types.Importer {
	t.Helper()
	imp := fakeImporter{}
	for path, pkg := range fakes(t) {
		if path == "strings" || path == "unsafe" {
			imp[path] = pkg
		}
	}
	return imp
}

func pkg(t testing.TB, version string, files ...instrument.File) instrument.Package {
	t.Helper()
	return instrument.Package{
		Module:     "example.com/m",
		ImportPath: "example.com/m/p",
		GoVersion:  version,
		Files:      files,
		Importer:   packageImporter(t),
	}
}

func everyOperator(t testing.TB) catalog.Selection {
	t.Helper()
	s, err := catalog.Select(catalog.All, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func render(d instrument.Discovery) []string {
	var lines []string
	for _, c := range d.Candidates {
		f := c.Key().Fields()
		lines = append(lines, fmt.Sprintf("%d %s/%s %s -> %s", f.Start.Line, f.Operator, f.Variant, f.Original, f.Replacement))
	}
	for _, s := range d.Skips {
		target := s.Operator.String()
		if s.Variant != "" {
			target += "/" + s.Variant
		}
		if s.Operator == 0 {
			target = "file"
		}
		lines = append(lines, fmt.Sprintf("%d %s skip: %s", s.Start.Line, target, s.Reason))
	}
	return lines
}

func only(lines []string, operators ...string) []string {
	var kept []string
	for _, l := range lines {
		for _, o := range operators {
			if strings.Contains(l, " "+o+"/") || strings.Contains(l, " "+o+" skip") || o == "file" && strings.Contains(l, " file skip") {
				kept = append(kept, l)
				break
			}
		}
	}
	return kept
}

type discoveryCase struct {
	name      string
	source    string
	operators []string
	want      []string
}

var discoveryCases = []discoveryCase{
	{
		name: "arithmetic",
		source: `package p

const c = 1 + 2

func f(a, b int, x float64, s string) (int, float64, string) {
	a = a - b
	x = x * 2
	b = a * 0
	x = x * 0
	return a % b, x / 3, s + s
}

type number interface{ ~int | ~float64 }

func sum[T number](a, b T) T { return a + b }
`,
		operators: []string{"arithmetic"},
		want: []string{
			"6 arithmetic/sub-to-add - -> +",
			"7 arithmetic/mul-to-div * -> /",
			"9 arithmetic/mul-to-div * -> /",
			"10 arithmetic/rem-to-mul % -> *",
			"10 arithmetic/div-to-mul / -> *",
			"15 arithmetic/add-to-sub + -> -",
			"3 arithmetic skip: constant expression",
			"8 arithmetic/mul-to-div skip: division by a constant zero",
		},
	},
	{
		name: "bitwise",
		source: `package p

type bits interface{ ~uint8 | ~int }

func b[T bits](x, y T, n uint) T {
	return x&y | x ^ y&^x<<n>>n
}
`,
		operators: []string{"bitwise"},
		want: []string{
			"6 bitwise/xor-to-and x&y | x ^ y&^x<<n>>n -> (x&y | x) & (y&^x<<n>>n)",
			"6 bitwise/and-to-or & -> |",
			"6 bitwise/or-to-and | -> &",
			"6 bitwise/and-not-to-and &^ -> &",
			"6 bitwise/shl-to-shr << -> >>",
			"6 bitwise/shr-to-shl >> -> <<",
		},
	},
	{
		name: "a replacement that binds differently keeps the operands grouped",
		source: `package p

func f(a, b, c int, x, y, z bool) (int, int, bool) {
	return a ^ b&c, a&b | c, x || y && z
}
`,
		operators: []string{"bitwise", "logical"},
		want: []string{
			"4 bitwise/xor-to-and ^ b&c -> & (b&c)",
			"4 bitwise/and-to-or b&c -> (b|c)",
			"4 bitwise/and-to-or & -> |",
			"4 bitwise/or-to-and | -> &",
			"4 logical/or-to-and || y && z -> && (y && z)",
			"4 logical/and-to-or y && z -> (y || z)",
		},
	},
	{
		name: "ordered comparisons of strings and the other connective",
		source: `package p

func c(s, t string) bool { return s <= t && s > t }
`,
		operators: []string{"boundary", "logical"},
		want: []string{
			"3 boundary/le-to-lt <= -> <",
			"3 logical/and-to-or && -> ||",
			"3 boundary/gt-to-ge > -> >=",
		},
	},
	{
		name: "comparisons and connectives",
		source: `package p

func g(a, b int, f float64) bool {
	if a < b || a >= b {
		return a == b
	}
	return f != f
}
`,
		operators: []string{"boundary", "negate-comparison", "logical"},
		want: []string{
			"4 negate-comparison/negate-order a < b -> !(a < b)",
			"4 boundary/lt-to-le < -> <=",
			"4 logical/or-to-and || -> &&",
			"4 negate-comparison/negate-order a >= b -> !(a >= b)",
			"4 boundary/ge-to-gt >= -> >",
			"5 negate-comparison/eq-to-ne == -> !=",
			"7 negate-comparison/ne-to-eq != -> ==",
		},
	},
	{
		name: "conditions",
		source: `package p

func n(ok bool, x int) int {
	if !ok {
		return -x
	}
	for !ok {
		ok = !ok
	}
	return -1
}
`,
		operators: []string{"negate-condition", "invert-negative", "branch-constant"},
		want: []string{
			"4 negate-condition/negate-if !ok -> !(!ok)",
			"4 negate-condition/remove-not ! -> ",
			"4 branch-constant/if-true !ok -> true",
			"4 branch-constant/if-false !ok -> false",
			"5 invert-negative/remove-minus - -> ",
			"7 negate-condition/negate-for !ok -> !(!ok)",
			"7 negate-condition/remove-not ! -> ",
			"7 branch-constant/for-false !ok -> false",
			"8 negate-condition/remove-not ! -> ",
			"10 invert-negative skip: constant expression",
		},
	},
	{
		name: "replacements right after a keyword",
		source: `package p

func f(c bool, x int) int {
	if!c {
		return-x
	}
	return x
}
`,
		operators: []string{"negate-condition", "invert-negative", "branch-constant"},
		want: []string{
			"4 negate-condition/negate-if !c -> !(!c)",
			"4 negate-condition/remove-not ! ->  ",
			"4 branch-constant/if-true !c ->  true",
			"4 branch-constant/if-false !c ->  false",
			"5 invert-negative/remove-minus - ->  ",
		},
	},
	{
		name: "replacements right before another operator",
		source: `package p

func f(a, b int) (int, bool) {
	return 0+-a, a<=-b
}
`,
		operators: []string{"arithmetic", "boundary"},
		want: []string{
			"4 arithmetic/add-to-sub + -> - ",
			"4 boundary/le-to-lt <= -> < ",
		},
	},
	{
		name: "a condition that holds the last read of its variable",
		source: `package p

func v(m map[string]int, k string, n int) int {
	if x, ok := m[k]; ok {
		return x
	}
	for i := 0; i < n; i++ {
		m[k]++
	}
	return 1
}
`,
		operators: []string{"branch-constant"},
		want: []string{
			"7 branch-constant/for-false i < n -> false",
			"4 branch-constant/if-true skip: removes the last use of a variable or import",
			"4 branch-constant/if-false skip: removes the last use of a variable or import",
		},
	},
	{
		name: "Boolean constants",
		source: `package p

const on = true

var flag = false

func h(xs [3]bool) bool { return true && xs[0] }

var both = map[bool]int{true: 1, false: 0}

var one = map[bool]int{true: 1}
`,
		operators: []string{"boolean"},
		want: []string{
			"5 boolean/false-to-true false -> true",
			"7 boolean/true-to-false true -> false",
			"11 boolean/true-to-false true -> false",
			"3 boolean skip: constant expression",
			"9 boolean skip: duplicates a constant map key",
			"9 boolean skip: duplicates a constant map key",
		},
	},
	{
		name: "statements",
		source: `package p

func k(n int, s string) int {
	n++
	n--
	n += 2
	n %= 3
	n *= 0
	s += "x"
	n = len(s)
	_ = s
	return n
}
`,
		operators: []string{"increment", "assignment", "statement-deletion"},
		want: []string{
			"4 increment/incr-to-decr ++ -> --",
			"5 increment/decr-to-incr -- -> ++",
			"6 assignment/add-to-sub += -> -=",
			"7 assignment/rem-to-mul %= -> *=",
			"10 statement-deletion/delete-assignment n = len(s) -> ",
			"8 assignment/mul-to-div skip: division by a constant zero",
			"11 statement-deletion/delete-assignment skip: deletes a statement without an effect",
		},
	},
	{
		name: "the other assignment variants",
		source: `package p

func a(n int, x float64) (int, float64) {
	n -= 1
	n /= 2
	x *= 0
	return n, x
}
`,
		operators: []string{"assignment"},
		want: []string{
			"4 assignment/sub-to-add -= -> +=",
			"5 assignment/div-to-mul /= -> *=",
			"6 assignment/mul-to-div *= -> /=",
		},
	},
	{
		name: "statements in headers and clauses",
		source: `package p

func hd(n int, ch chan int) int {
	i := 0
	for i = 0; i < n; i = i + 1 {
	}
	if n = i; n > 0 {
	}
	select {
	case i = <-ch:
	default:
	}
	return i + n
}
`,
		operators: []string{"statement-deletion"},
		want: []string{
			"5 statement-deletion/delete-assignment i = 0 -> ",
			"5 statement-deletion/delete-assignment i = i + 1 -> ",
			"7 statement-deletion/delete-assignment n = i -> ",
		},
	},
	{
		name: "which reads count as uses",
		source: `package p

func us(xs []int, k int) {
	count := 0
	count++
	println(count)
	var s struct{ a int }
	s.a = 1
	println(s.a)
	var i int
	for i = range xs {
	}
	println(i)
	f := func() int {
		local := k
		return local
	}
	println(f())
}
`,
		operators: []string{"call-deletion"},
		want: []string{
			"6 call-deletion/delete println(count) -> ",
			"9 call-deletion/delete println(s.a) -> ",
			"13 call-deletion/delete skip: removes the last use of a variable or import",
			"18 call-deletion/delete skip: removes the last use of a variable or import",
		},
	},
	{
		name: "a call that holds the last use of a dot import",
		source: `package p

import . "strings"

func dot() {
	Repeat("a", 2)
}
`,
		operators: []string{"call-deletion"},
		want:      []string{"6 call-deletion/delete skip: removes the last use of a variable or import"},
	},
	{
		name: "a deleted statement that declares what it reads",
		source: `package p

func cl(run func(func())) {
	run(func() {
		inner := 1
		println(inner)
	})
}
`,
		operators: []string{"call-deletion"},
		want: []string{
			"4 call-deletion/delete run(func() {\n\t\tinner := 1\n\t\tprintln(inner)\n\t}) -> ",
			"6 call-deletion/delete skip: removes the last use of a variable or import",
		},
	},
	{
		name: "calls",
		source: `package p

import "strings"

func m(b *strings.Builder, xs []int) {
	b.WriteString("a")
	println(len(xs))
	local := 1
	println(local)
	panic("stop")
}

func o(x int) int {
	if x > 0 {
		return 1
	} else {
		panic("negative")
	}
}
`,
		operators: []string{"call-deletion"},
		want: []string{
			"6 call-deletion/delete b.WriteString(\"a\") -> ",
			"7 call-deletion/delete println(len(xs)) -> ",
			"10 call-deletion/delete panic(\"stop\") -> ",
			"9 call-deletion/delete skip: removes the last use of a variable or import",
			"17 call-deletion/delete skip: deletes the statement that ends a function with results",
		},
	},
	{
		name: "a call that holds the last use of an import",
		source: `package p

import "strings"

func z() {
	strings.Repeat("a", 2)
}
`,
		operators: []string{"call-deletion"},
		want:      []string{"6 call-deletion/delete skip: removes the last use of a variable or import"},
	},
	{
		name: "loop control",
		source: `package p

func q(xs []int) int {
	n := 0
	for _, x := range xs {
		switch {
		case x < 0:
			continue
		case x == 0:
			break
		}
		n++
	}
	switch n {
	case 1:
		break
	}
L:
	switch n {
	case 2:
		break L
	}
Outer:
	for range xs {
		for {
			break Outer
		}
	}
	for range xs {
		func() {
			for {
				break
			}
		}()
		go func() {
			select {
			default:
				break
			}
		}()
	}
	return n
}
`,
		operators: []string{"loop-control"},
		want: []string{
			"8 loop-control/continue-to-break continue -> break",
			"10 loop-control/break-to-continue break -> continue",
			"26 loop-control/break-to-continue break -> continue",
			"32 loop-control/break-to-continue break -> continue",
			"16 loop-control/break-to-continue skip: has no loop to continue",
			"21 loop-control/break-to-continue skip: has no loop to continue",
			"38 loop-control/break-to-continue skip: has no loop to continue",
		},
	},
	{
		name: "loop control in a loop that ends a function",
		source: `package p

func next(ch chan int) int {
	for {
		v := <-ch
		if v < 0 {
			continue
		}
		return v
	}
}

func drain(ch chan int) int {
	n := 0
	for {
		if <-ch < 0 {
			continue
		}
		if n++; n > 9 {
			break
		}
	}
	return n
}
`,
		operators: []string{"loop-control"},
		want: []string{
			"17 loop-control/continue-to-break continue -> break",
			"20 loop-control/break-to-continue break -> continue",
			"7 loop-control/continue-to-break skip: breaks the loop that ends a function with results",
		},
	},
	{
		name: "unions of types in constraints",
		source: `package p

type small interface{ int8 | int }

func f[T int8 | uint](x T) T { return x | 1 }
`,
		operators: []string{"bitwise"},
		want: []string{
			"5 bitwise/or-to-and | -> &",
		},
	},
	{
		name: "a replacement must compile for every member of a type set",
		source: `package p

type numbers interface{ ~int | ~float64 }
type mixed interface{ ~int | ~string }
type nested interface{ mixed }
func numeric[T numbers](a, b T) T { return a + b }
func withString[T mixed](a, b T) T { return a + b }
func withInt[T ~string | ~int](a, b T) T { return a + b }
func indirect[T nested](a, b T) T { return a + b }
func compare[T nested](a, b T) bool { return a < b }
`,
		operators: []string{"arithmetic", "boundary"},
		want: []string{
			"6 arithmetic/add-to-sub + -> -",
			"10 boundary/lt-to-le < -> <=",
		},
	},
	{
		name: "sites inside constant expressions that never run",
		source: `package p

import "unsafe"

var a, b int

const n = len([2]int{a + b, 0})

const s = unsafe.Sizeof(a - b)
`,
		operators: []string{"arithmetic"},
		want: []string{
			"7 arithmetic skip: constant expression",
			"9 arithmetic skip: constant expression",
		},
	},
	{
		name: "zero returns",
		source: `package p

type pair struct{ a, b int }

type Celsius float64

func r(n int) (int, error) {
	if n > 0 {
		return n, nil
	}
	return 0, nil
}

func s() pair { return pair{1, 2} }

func t() (c Celsius, err error) {
	c = 1
	return
}

func u[T any](v T) T { return v }

func w() *int { return nil }

func y() int {
	local := 3
	return local
}

func sh() pair {
	p := pair{1, 2}
	pair := 2
	_, _ = pair, p
	return p
}
`,
		operators: []string{"return-zero"},
		want: []string{
			"9 return-zero/zero return n, nil -> return 0, nil",
			"14 return-zero/zero return pair{1, 2} -> return pair{}",
			"18 return-zero/zero return -> return 0, nil",
			"21 return-zero/zero return v -> return *new(T)",
			"11 return-zero skip: already returns zero values",
			"23 return-zero skip: already returns zero values",
			"27 return-zero skip: removes the last use of a variable or import",
			"34 return-zero skip: has a zero value that the return can't spell",
		},
	},
	{
		name: "zero returns of other spellings",
		source: `package p

import "strings"

type pair struct{ a, b int }

func sb(b strings.Builder) strings.Builder { return b }

func pa(p pair) (pair) { return p }

func two(a int) (x, y int) { return a, a }

func empty() []int { return []int{} }

func lit() func() int {
	return func() int { return 1 }
}

func pc() (pair, bool) { return pair{}, false }

func label() string { return "name" }

func blank() string { return "" }
`,
		operators: []string{"return-zero"},
		want: []string{
			"7 return-zero/zero return b -> return strings.Builder{}",
			"9 return-zero/zero return p -> return pair{}",
			"11 return-zero/zero return a, a -> return 0, 0",
			"13 return-zero/zero return []int{} -> return nil",
			"16 return-zero/zero return func() int { return 1 } -> return nil",
			"16 return-zero/zero return 1 -> return 0",
			`21 return-zero/zero return "name" -> return ""`,
			"19 return-zero skip: already returns zero values",
			"23 return-zero skip: already returns zero values",
		},
	},
	{
		name: "a line directive leaves positions on the file's own lines",
		source: `package p

//line other.go:100
func d(a, b int) int { return a + b }
`,
		operators: []string{"arithmetic"},
		want:      []string{"4 arithmetic/add-to-sub + -> -"},
	},
	{
		name: "a generated file",
		source: `// Code generated by a tool. DO NOT EDIT.

package p

func g(a, b int) int { return a + b }
`,
		operators: []string{"file", "arithmetic"},
		want:      []string{"1 file skip: generated file"},
	},
}

func TestDiscoverFindsEveryOperatorSiteAndStatesEachSkip(t *testing.T) {
	for _, c := range discoveryCases {
		t.Run(c.name, func(t *testing.T) {
			d, err := instrument.Discover(pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(c.source)}), everyOperator(t))
			if err != nil {
				t.Fatalf("Discover: %v", err)
			}
			got := only(render(d), c.operators...)
			if !slices.Equal(got, c.want) {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

func TestDiscoverSkipsAFileWhoseLanguageVersionPredatesGenerics(t *testing.T) {
	source := "package p\n\nfunc g(a, b int) int { return a + b }\n"
	d, err := instrument.Discover(pkg(t, "go1.20", instrument.File{Path: "p/p.go", Source: []byte(source)}), everyOperator(t))
	if err != nil {
		t.Fatal(err)
	}
	if got := render(d); !slices.Equal(got, []string{"1 file skip: language version before go1.21"}) {
		t.Errorf("got %q", got)
	}
	atMinimum, err := instrument.Discover(pkg(t, "go1.21", instrument.File{Path: "p/p.go", Source: []byte(source)}), everyOperator(t))
	if err != nil || len(atMinimum.Candidates) == 0 {
		t.Errorf("no candidates at the minimum supported language version: %v", err)
	}
}

func TestReturnZeroSpellsParenthesizedAndPredeclaredResultTypes(t *testing.T) {
	const source = `package p
import "unsafe"
type record struct { N int }
func values() (r (record), s string, b bool, n uint, c complex128, p *int, data []byte, a [2]int, ch chan int) {
	return record{2}, "x", true, 1, 1i, new(int), []byte{2}, [2]int{9,1}, make(chan int)
}
func ptr() unsafe.Pointer { return unsafe.Pointer(new(int)) }
func hidden() bool { false := true; _ = false; return true }
`
	p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(source)})
	d, err := instrument.Discover(p, everyOperator(t))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range d.Candidates {
		f := c.Key().Fields()
		if f.Operator == "return-zero" {
			got = append(got, f.Replacement)
		}
	}
	want := []string{`return record{}, "", false, 0, 0, nil, nil, [2]int{}, nil`, "return nil"}
	if !slices.Equal(got, want) || !slices.ContainsFunc(d.Skips, func(s instrument.Skip) bool {
		return s.Start.Line == 8 && s.Reason == instrument.UnspellableZero
	}) {
		t.Errorf("return-zero replacements %q, skips %v", got, d.Skips)
	}
	checkCandidates(t, importer(t), []byte(source), d)
}

func TestBooleanMapKeysRequireTwoConstantBooleanKeysForADuplicate(t *testing.T) {
	const source = `package p
func keys(dynamic bool) {
	_ = map[any]int{true: 1, 7: 2}
	_ = map[bool]int{true: 1, dynamic: 2}
	_ = map[bool]int{(!false): 1, false: 2}
}
`
	p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(source)})
	d, err := instrument.Discover(p, everyOperator(t))
	if err != nil {
		t.Fatal(err)
	}
	var flips, duplicates []int
	for _, c := range d.Candidates {
		if f := c.Key().Fields(); f.Operator == "boolean" {
			flips = append(flips, f.Start.Line)
		}
	}
	for _, s := range d.Skips {
		if s.Reason == instrument.DuplicateKey {
			duplicates = append(duplicates, s.Start.Line)
		}
	}
	if !slices.Equal(flips, []int{3, 4}) || !slices.Equal(duplicates, []int{5, 5}) {
		t.Errorf("Boolean flips at %v, duplicate keys at %v", flips, duplicates)
	}
}

func TestBooleanMapKeySuppressionAgreesWithTheLiteralPatch(t *testing.T) {
	const mark = "/*target*/"
	for _, tc := range []struct {
		name, literal string
		duplicate     bool
	}{
		{"named and builtin", "map[any]int{B(/*target*/true):1, false:2}", false},
		{"distinct named types", "map[any]int{B(/*target*/true):1, C(false):2}", false},
		{"aliases of one type", "map[any]int{B(/*target*/true):1, A(false):2}", true},
		{"untyped and builtin", "map[any]int{/*target*/true:1, bool(false):2}", true},
		{"contextual conversion", "map[B]int{/*target*/true:1, B(false):2}", true},
		{"constant expression stays true", "map[bool]int{/*target*/true || true:1, false:2}", false},
		{"constant expression changes", "map[bool]int{!/*target*/true:1, true:2}", true},
		{"dynamic key", "map[any]int{flag == /*target*/true:1, true:2, false:3}", false},
		{"elided inner map type", "[]map[any]int{{B(/*target*/true):1, false:2}}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const prefix = "package p\ntype B bool\ntype C bool\ntype A = B\nfunc keys(flag bool) { _ = "
			source := prefix + tc.literal + " }\n"
			start := strings.Index(source, mark) + len(mark)
			p := pkg(t, "go1.26", instrument.File{Path: "p.go", Source: []byte(source)})
			literal := source[:start] + "false" + source[start+len("true"):]
			typeError := typeCheck(t, p.Importer, map[string][]byte{"p.go": []byte(literal)})
			if (typeError != nil) != tc.duplicate || typeError != nil && !strings.Contains(typeError.Error(), "duplicate key") {
				t.Fatalf("unexpected result from the type checker for the literal patch: %v", typeError)
			}
			d, err := instrument.Discover(p, everyOperator(t))
			if err != nil {
				t.Fatal(err)
			}
			pos := identity.Position{Line: 5, Column: start - strings.LastIndex(source[:start], "\n")}
			found := slices.ContainsFunc(d.Candidates, func(c instrument.Candidate) bool {
				f := c.Key().Fields()
				return f.Operator == "boolean" && f.Start == pos
			})
			skipped := slices.ContainsFunc(d.Skips, func(s instrument.Skip) bool {
				return s.Reason == instrument.DuplicateKey && s.Start == pos
			})
			if found == tc.duplicate || skipped != tc.duplicate {
				t.Errorf("candidate %t, duplicate-key skip %t, compiler reports %v", found, skipped, typeError)
			}
		})
	}
}

func TestBooleanAndBranchPatchesStillBuildWhenBooleanNamesAreShadowed(t *testing.T) {
	const source = `package p
func F(x bool) bool {
	true := 7
	_ = true
	if x { return false }
	return x
}
func G(x bool) bool {
	false, true := 3, 4
	_ = false + true
	if x { return x }
	for x { break }
	return x
}
`
	p := pkg(t, "go1.26", instrument.File{Path: "p.go", Source: []byte(source)})
	d, err := instrument.Discover(p, everyOperator(t))
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, c := range d.Candidates {
		k := c.Key()
		f := k.Fields()
		if f.Operator != "boolean" && f.Operator != "branch-constant" {
			continue
		}
		count++
		patched, err := patch.Apply([]byte(source), k)
		if err != nil {
			t.Fatal(err)
		}
		if err := typeCheck(t, p.Importer, map[string][]byte{"p.go": patched.Result()}); err != nil {
			t.Errorf("the literal %s/%s patch does not build at line %d: %v", f.Operator, f.Variant, f.Start.Line, err)
		}
		value, err := types.Eval(token.NewFileSet(), nil, token.NoPos, f.Replacement)
		want := strings.HasSuffix(f.Variant, "true")
		if err != nil || value.Value == nil || value.Value.Kind() != constant.Bool || constant.BoolVal(value.Value) != want {
			t.Errorf("%s/%s replaces the expression with %q, want the Boolean value %t", f.Operator, f.Variant, f.Replacement, want)
		}
	}
	if count != 6 {
		t.Errorf("found %d Boolean and branch replacements, want 6", count)
	}
}

func TestDiscardedConstantExpressionsHaveNoAssignmentEffect(t *testing.T) {
	const source = "package p\nfunc discard(f func() int) {\n _ = 1 + 2\n _ = int(3)\n _, _ = 1 + 2, f()\n _ = f()\n}\n"
	p := pkg(t, "go1.26", instrument.File{Path: "p.go", Source: []byte(source)})
	d, err := instrument.Discover(p, everyOperator(t))
	if err != nil {
		t.Fatal(err)
	}
	var deleted, unchanged []int
	for _, c := range d.Candidates {
		if f := c.Key().Fields(); f.Variant == "delete-assignment" {
			deleted = append(deleted, f.Start.Line)
		}
	}
	for _, s := range d.Skips {
		if s.Variant == "delete-assignment" && s.Reason == instrument.NoEffect {
			unchanged = append(unchanged, s.Start.Line)
		}
	}
	if !slices.Equal(deleted, []int{5, 6}) || !slices.Equal(unchanged, []int{3, 4}) {
		t.Errorf("deleted assignments at %v, unchanged expressions at %v", deleted, unchanged)
	}
}

func TestDiscoverHonorsTheSelection(t *testing.T) {
	source := "package p\n\nfunc g(a, b int) int {\n\ta += b\n\treturn a + b\n}\n"
	selection, err := catalog.Select(catalog.Default, nil, []catalog.Operator{catalog.ReturnZero})
	if err != nil {
		t.Fatal(err)
	}
	d, err := instrument.Discover(pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(source)}), selection)
	if err != nil {
		t.Fatal(err)
	}
	if got := render(d); !slices.Equal(got, []string{"5 arithmetic/add-to-sub + -> -"}) {
		t.Errorf("got %q", got)
	}
}

func TestDiscoveryReportsOnlySelectedSkipsAndRequiresAModuleIdentity(t *testing.T) {
	const source = "package p\nconst fixed = 1+2\nfunc Add(a, b int) int { return a+b }\n"
	file := instrument.File{Path: "p/p.go", Source: []byte(source)}
	selection, err := catalog.Select(catalog.All, nil, []catalog.Operator{catalog.Arithmetic})
	if err != nil {
		t.Fatal(err)
	}
	d, err := instrument.Discover(pkg(t, "go1.26", file), selection)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range d.Skips {
		if s.Operator == catalog.Arithmetic {
			t.Errorf("recorded an excluded arithmetic operator: %+v", s)
		}
	}
	p := pkg(t, "go1.26", file)
	p.Module = ""
	var invalid *identity.KeyError
	if _, err := instrument.Discover(p, everyOperator(t)); !errors.As(err, &invalid) || invalid.Problem != identity.EmptyModule {
		t.Errorf("discovering candidates without a module identity returned %v", err)
	}
}

func TestControlTransfersAndCallDeletionsAgreeWithTheTypeChecker(t *testing.T) {
	const mark = "/*target*/"
	for _, tc := range []struct {
		name, decl, original, replacement string
		operator                          catalog.Operator
	}{
		{"break to enclosing for", "func f() { Outer: for { switch 1 { case 1: /*target*/break Outer }; return } }", "break", "continue", catalog.LoopControl},
		{"break to enclosing switch", "func f() { Outer: switch { default: for { /*target*/break Outer } } }", "break", "continue", catalog.LoopControl},
		{"unlabeled break under a switch label", "func f(b bool) { S: switch b { case true: /*target*/break; default: break S } }", "break", "continue", catalog.LoopControl},
		{"different inner label from target", "func f(b bool) { L: for { S: switch { default: if b { break S }; /*target*/break L } } }", "break", "continue", catalog.LoopControl},
		{"break inside a closure", "func f() { for { func(){ switch { default: /*target*/break } }(); break } }", "break", "continue", catalog.LoopControl},
		{"break inside a range", "func f(xs []int) { for range xs { switch { default: /*target*/break } } }", "break", "continue", catalog.LoopControl},
		{"continue in a terminating loop", "func f() int { for { if true { /*target*/continue } } }", "continue", "break", catalog.LoopControl},
		{"continue in an inner loop", "func f() int { for { Inner: for { /*target*/continue Inner } } }", "continue", "break", catalog.LoopControl},
		{"continue to a terminating outer loop", "func f() int { Outer: for { switch { default: for { /*target*/continue Outer } } } }", "continue", "break", catalog.LoopControl},
		{"unrelated inner break", "func f() int { Outer: for { for { break }; /*target*/continue Outer } }", "continue", "break", catalog.LoopControl},
		{"intervening inner label", "func f() int { Outer: for { Inner: for { if false { break Inner }; /*target*/continue Outer } } }", "continue", "break", catalog.LoopControl},
		{"terminating then branch", "func f(b bool) int { if b { for { /*target*/continue } } else { return 1 } }", "continue", "break", catalog.LoopControl},
		{"existing break to outer loop", "func f() int { Outer: for { if false { break Outer }; /*target*/continue Outer }; return 7 }", "continue", "break", catalog.LoopControl},
		{"terminating branch", "func f(b bool) int { if b { for { select { default: /*target*/continue } } } else { return 0 } }", "continue", "break", catalog.LoopControl},
		{"nested switch", "func f() int { for { switch { default: /*target*/continue } } }", "continue", "break", catalog.LoopControl},
		{"nested type switch", "func f(x any) int { for { switch x.(type) { default: /*target*/continue } } }", "continue", "break", catalog.LoopControl},
		{"loop followed by a return", "func f(b bool) int { for { if b { break }; /*target*/continue }; return 1 }", "continue", "break", catalog.LoopControl},
		{"loop terminating a labeled select branch", "func f() int { L: select { default: for { if false { goto L }; /*target*/continue } } }", "continue", "break", catalog.LoopControl},
		{"fallthrough followed by a terminating loop", "func f(n int) int { switch n { case 1: fallthrough; default: for { /*target*/continue } } }", "continue", "break", catalog.LoopControl},
		{"single assignment", "func f() { var x int; x = 1; /*target*/println(x) }", "println(x)", "", catalog.CallDeletion},
		{"last read in assignment", "var sink int; func f() { x := 1; /*target*/sink = x }", "sink = x", "", catalog.StatementDeletion},
		{"assignment uses a parameter", "var sink int; func f(x int) { /*target*/sink = x }", "sink = x", "", catalog.StatementDeletion},
		{"shadowed built-in inside a branch", "func f(panic func(int)) int { /*target*/panic(1); return 0 }", "panic(1)", "", catalog.CallDeletion},
		{"type switch variable", "func f(i any) { switch v := i.(type) { case int: /*target*/println(v) } }", "println(v)", "", catalog.CallDeletion},
		{"call beside another input", "func f() { var x int; x = 2; /*target*/println(x); println(0) }", "println(x)", "", catalog.CallDeletion},
		{"tuple assignment", "func f() { var x, y int; x, y = 1, 2; /*target*/println(x, y) }", "println(x, y)", "", catalog.CallDeletion},
		{"partial short declaration", "func f() { x := 1; x, y := 2, 3; _ = y; /*target*/println(x) }", "println(x)", "", catalog.CallDeletion},
		{"compound assignment", "func f() { x := 1; x += 2; /*target*/println(x) }", "println(x)", "", catalog.CallDeletion},
		{"range assignment", "func f(xs []int) { var x int; for x = range xs {}; /*target*/println(x) }", "println(x)", "", catalog.CallDeletion},
		{"named result", "func f() (x int) { /*target*/println(x); return }", "println(x)", "", catalog.CallDeletion},
		{"receiver", "type T int; func (v T) F() { /*target*/println(v) }", "println(v)", "", catalog.CallDeletion},
		{"closed-over local and inner definition", "func f(run func(func())) { x := 2; /*target*/run(func(){ y := 3; println(y, x) }) }", "run(func(){ y := 3; println(y, x) })", "", catalog.CallDeletion},
		{"self-contained inner definitions", "func f(run func(func())) { /*target*/run(func(){ x := 2; println(x) }) }", "run(func(){ x := 2; println(x) })", "", catalog.CallDeletion},
		{"multiple uses", "func f() { x := 1; _ = x; /*target*/println(x, x) }", "println(x, x)", "", catalog.CallDeletion},
		{"shadowed panic", "func f(p int) { panic := func(int){}; /*target*/panic(p) }", "panic(p)", "", catalog.CallDeletion},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "package p\n" + tc.decl + "\n"
			start := strings.Index(source, mark) + len(mark)
			if start < len(mark) || !strings.HasPrefix(source[start:], tc.original) {
				t.Fatal("invalid marked control transfer or call")
			}
			pos := identity.Position{Line: strings.Count(source[:start], "\n") + 1, Column: start - strings.LastIndexByte(source[:start], '\n')}
			p := pkg(t, "go1.26", instrument.File{Path: "p.go", Source: []byte(source)})
			d, err := instrument.Discover(p, everyOperator(t))
			if err != nil {
				t.Fatal(err)
			}
			changed := source[:start] + tc.replacement + source[start+len(tc.original):]
			typeError := typeCheck(t, p.Importer, map[string][]byte{"p.go": []byte(changed)})
			found := slices.ContainsFunc(d.Candidates, func(c instrument.Candidate) bool {
				f := c.Key().Fields()
				return f.Start == pos && f.Operator == tc.operator.String() && f.Replacement == tc.replacement
			})
			explained := slices.ContainsFunc(d.Skips, func(s instrument.Skip) bool {
				return s.Start == pos && s.Operator == tc.operator && (s.Reason == instrument.NoLoop || s.Reason == instrument.BreaksTerminatingLoop || s.Reason == instrument.RemovesLastUse)
			})
			if found != (typeError == nil) || explained != (typeError != nil) {
				t.Errorf("candidate %t, explained skip %t, independently type-checked patch: %v", found, explained, typeError)
			}
		})
	}
}

func TestDiscoverRefusesAPackageThatDoesNotTypeCheck(t *testing.T) {
	for _, source := range []string{"package p\n\nfunc g() int { return \"x\" }\n", "package p\n\nfunc g( {\n"} {
		if _, err := instrument.Discover(pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(source)}), everyOperator(t)); err == nil {
			t.Errorf("Discover accepted %q", source)
		}
	}
}

func typeCheck(t *testing.T, imp types.Importer, files map[string][]byte) error {
	t.Helper()
	fset := token.NewFileSet()
	var parsed []*ast.File
	for _, name := range slices.Sorted(maps.Keys(files)) {
		f, err := parser.ParseFile(fset, name, files[name], parser.ParseComments)
		if err != nil {
			return err
		}
		parsed = append(parsed, f)
	}
	_, err := (&types.Config{Importer: imp, GoVersion: "go1.26"}).Check("example.com/m/p", fset, parsed, nil)
	return err
}

func TestEveryCandidatePatchTypeChecksAndEveryKeyIsUnique(t *testing.T) {
	imp := importer(t)
	for _, c := range discoveryCases {
		t.Run(c.name, func(t *testing.T) {
			source := []byte(c.source)
			d, err := instrument.Discover(pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: source}), everyOperator(t))
			if err != nil {
				t.Fatal(err)
			}
			checkCandidates(t, imp, source, d)
		})
	}
}

func checkCandidates(t *testing.T, imp types.Importer, source []byte, d instrument.Discovery) {
	t.Helper()
	for _, s := range d.Skips {
		if _, ok := s.Operator.Variant(s.Variant); s.Variant != "" && !ok {
			t.Errorf("a skip names the variant %s/%s that the catalog doesn't declare", s.Operator, s.Variant)
		}
	}
	var keys []identity.Key
	for _, candidate := range d.Candidates {
		keys = append(keys, candidate.Key())
		f := candidate.Key().Fields()
		operator, err := catalog.ParseOperator(f.Operator)
		if err != nil {
			t.Error(err)
		} else if _, ok := operator.Variant(f.Variant); !ok {
			t.Errorf("a candidate names the variant %s/%s that the catalog doesn't declare", f.Operator, f.Variant)
		}
		patched, err := patch.Apply(source, candidate.Key())
		if err != nil {
			t.Errorf("%s: %v", f.Operator, err)
			continue
		}
		if err := typeCheck(t, imp, map[string][]byte{"p.go": patched.Result()}); err != nil {
			t.Errorf("the patch %s/%s at line %d doesn't type-check: %v\n%s", f.Operator, f.Variant, f.Start.Line, err, patched.Diff("p/p.go"))
		}
		if replacesBinaryOperator(f) && !regroupsNothing(t, source, patched.Result()) {
			t.Errorf("the patch %s/%s at line %d regroups its operands:\n%s", f.Operator, f.Variant, f.Start.Line, patched.Diff("p/p.go"))
		}
	}
	if _, err := identity.NewSet(keys); err != nil {
		t.Error(err)
	}
}

func replacesBinaryOperator(f identity.Fields) bool {
	switch f.Operator {
	case "arithmetic", "bitwise", "logical", "boundary":
		return true
	case "negate-comparison":
		return f.Variant == "eq-to-ne" || f.Variant == "ne-to-eq"
	}
	return false
}

func shape(t *testing.T, source []byte) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "p.go", source, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("the source doesn't parse: %v", err)
	}
	var nodes []string
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case nil, *ast.ParenExpr:
		case *ast.BinaryExpr:
			nodes = append(nodes, "binary "+n.Op.String())
		case *ast.UnaryExpr:
			nodes = append(nodes, "unary "+n.Op.String())
		case *ast.Ident:
			nodes = append(nodes, "identifier "+n.Name)
		case *ast.BasicLit:
			nodes = append(nodes, "literal "+n.Value)
		default:
			nodes = append(nodes, fmt.Sprintf("%T", n))
		}
		return true
	})
	return nodes
}

func regroupsNothing(t *testing.T, original, patched []byte) bool {
	t.Helper()
	before, after := shape(t, original), shape(t, patched)
	if len(before) != len(after) {
		return false
	}
	differences := 0
	for i := range before {
		if before[i] != after[i] {
			differences++
			if !strings.HasPrefix(before[i], "binary ") || !strings.HasPrefix(after[i], "binary ") {
				return false
			}
		}
	}
	return differences == 1
}

func TestDiscoveryPreservesEveryTypeErrorAndItsLocation(t *testing.T) {
	file := instrument.File{Path: "invalid.go", Source: []byte("package p\nvar a = missingA\nvar b = missingB\n")}
	_, err := instrument.Discover(pkg(t, "go1.26", file), everyOperator(t))
	var failure *instrument.TypeError
	if !errors.As(err, &failure) || len(failure.Errors) != 2 {
		t.Fatalf("discovery returned %v", err)
	}
	for _, want := range []string{"invalid.go:2:", "missingA", "invalid.go:3:", "missingB"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %q", want, err)
		}
	}
}

func TestEverySkipReasonHasADistinctDescription(t *testing.T) {
	if got := instrument.SkipReason(-1).String(); got != "SkipReason(-1)" {
		t.Errorf("unknown reason: %q", got)
	}
	seen := map[string]bool{}
	for _, r := range instrument.SkipReasons() {
		s := r.String()
		if s == "" || seen[s] {
			t.Errorf("skip reason %d has the description %q", int(r), s)
		}
		seen[s] = true
	}
	if len(seen) != 17 {
		t.Errorf("SkipReasons() = %v", instrument.SkipReasons())
	}
}

func TestDiscoveryDistinguishesConstantKeysAndMutableValues(t *testing.T) {
	const src = `package p
var keyed = []bool{3: true, 4: false}
var assigned = [5]bool{1: false, 2: true}
var keyedMap = map[bool]bool{true: false}
var computed = map[int]bool{len([1]bool{true}): true, 2: false}
func f(arg bool) map[bool]int { return map[bool]int{arg && true: 1, false: 2} }
var indexed = []int{len([1]bool{true}): 1}
var numbered = [3]int{len([1]bool{false}): 2}
var sized [len([1]map[bool]int{{true: 1, false: 2}})]int
`
	p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(src)})
	d, err := instrument.Discover(p, everyOperator(t))
	if err != nil {
		t.Fatal(err)
	}
	var flips, skipped []int
	for _, candidate := range d.Candidates {
		if f := candidate.Key().Fields(); f.Operator == "boolean" {
			flips = append(flips, f.Start.Line)
		}
	}
	for _, s := range d.Skips {
		if s.Operator == catalog.Boolean && s.Reason == instrument.ConstantExpression {
			skipped = append(skipped, s.Start.Line)
		}
	}
	if !slices.Equal(flips, []int{2, 2, 3, 3, 4, 4, 5, 5, 6, 6}) || !slices.Equal(skipped, []int{5, 7, 8, 9, 9}) {
		t.Errorf("flips %v, constant skips %v", flips, skipped)
	}
	checkCandidates(t, p.Importer, []byte(src), d)
}

func TestSkipsUseSourceOrderAndExactOperatorSpans(t *testing.T) {
	const src = "package p\nconst test = 1 < 2\nfunc f(x int) int { return x * 0 }\n"
	p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(src)})
	d, err := instrument.Discover(p, everyOperator(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Skips) != 3 || d.Skips[0].Operator != catalog.Boundary || d.Skips[1].Operator != catalog.NegateComparison ||
		d.Skips[2].Reason != instrument.DivisionByConstantZero {
		t.Fatalf("unexpected skipped operators: %+v", d.Skips)
	}
	s := d.Skips[2]
	if s.Start.Line != 3 || s.End.Line != 3 || s.End.Column != s.Start.Column+1 || strings.Split(src, "\n")[2][s.Start.Column-1] != '*' {
		t.Errorf("incorrect span for rejected division: %+v", s)
	}
}

func TestDiscoveryLeavesFallthroughAndGotoAlone(t *testing.T) {
	const src = "package p\nfunc f(n int) { L: switch n { case 0: fallthrough; default: if n > 1 { goto L } } }\n"
	p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(src)})
	d, err := instrument.Discover(p, everyOperator(t))
	if err != nil {
		t.Fatal(err)
	}
	if got := only(render(d), "loop-control"); len(got) != 0 {
		t.Errorf("unexpected loop transfer: %v", got)
	}
}

func TestSkipOrderFollowsSourcePositionsAcrossInitializersAndConditions(t *testing.T) {
	const source = "package p\nfunc f() { x := 1; if _ = 1+2; x>0 {} }\n"
	d, err := instrument.Discover(pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(source)}), everyOperator(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Skips) != 4 || d.Skips[0].Reason != instrument.NoEffect || d.Skips[1].Reason != instrument.ConstantExpression ||
		d.Skips[2].Reason != instrument.RemovesLastUse || d.Skips[3].Reason != instrument.RemovesLastUse ||
		d.Skips[1].Start.Column >= d.Skips[2].Start.Column || d.Skips[2].Variant != "if-true" || d.Skips[3].Variant != "if-false" {
		t.Errorf("initializer must precede the condition in the diagnostic list: %+v", d.Skips)
	}
}

func TestOnlyUnevaluatedBuiltinOperandsSkipRuntimeChanges(t *testing.T) {
	const source = "package p\nfunc f(x int) {\n_ = len([1]int{x + 1})\n_ = len([]int{x + 1})\n}\n"
	d, err := instrument.Discover(pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(source)}), everyOperator(t))
	if err != nil {
		t.Fatal(err)
	}
	if got := only(render(d), "arithmetic"); !slices.Equal(got, []string{"4 arithmetic/add-to-sub + -> -", "3 arithmetic skip: constant expression"}) {
		t.Errorf("arithmetic sites inside len: %v", got)
	}
}

func TestResultTypesMustStillResolveAtTheReturn(t *testing.T) {
	const src = `package p
import "strings"
type item int
func f(x struct { A item; B strings.Count }) struct { A item; B strings.Count } {
	item := 3
	_ = item
	return x
}
func g[T any](x T) T {
	new := 1
	_ = new
	return x
}
func h[T any](x T) T {
	if true {
		T := 1
		_ = T
		return x
	}
	return x
}
`
	p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(src)})
	d, err := instrument.Discover(p, everyOperator(t))
	if err != nil {
		t.Fatal(err)
	}
	var hidden []int
	for _, s := range d.Skips {
		if s.Operator == catalog.ReturnZero && s.Reason == instrument.UnspellableZero {
			hidden = append(hidden, s.Start.Line)
		}
	}
	if !slices.Equal(hidden, []int{7, 12, 18}) {
		t.Errorf("unspellable return types at %v", hidden)
	}
	checkCandidates(t, p.Importer, []byte(src), d)
}

func TestQualifiedNamesAndFieldsDoNotKeepADotImportInUse(t *testing.T) {
	const src = `package p
import . "strings"
import s "strings"
func use(b *s.Builder) {
	println(Count(1))
	b.WriteString("value")
	_ = s.Stats{Total: 1}
}
`
	p := pkg(t, "go1.26", instrument.File{Path: "p/p.go", Source: []byte(src)})
	d, err := instrument.Discover(p, everyOperator(t))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(d.Skips, func(s instrument.Skip) bool {
		return s.Operator == catalog.CallDeletion && s.Start.Line == 5 && s.Reason == instrument.RemovesLastUse
	}) {
		t.Errorf("missing last use of the dot import: %v", render(d))
	}
	checkCandidates(t, p.Importer, []byte(src), d)
}

func TestCgoBindingsDistinguishCallsPointersAndConstants(t *testing.T) {
	const generated = `package p
type _Ctype_number int
const _Ciconst_step = 2
const _Cfconst_scale = 2.5
const _Csconst_tag = "step"
var _Cvar_current *_Ctype_number
var _Cvar_row *struct{ Field _Ctype_number }
var _Cfpvar_fp_inc *byte
func _Cfunc_inc(_Ctype_number) _Ctype_number
func _C2func_inc(_Ctype_number) (_Ctype_number, error)
func _Cfunc__CMalloc(int) *byte
func _Cmacro_value() _Ctype_number
var _Cother_unused int
var _Cvar *int
var var_hidden *int
var _Cignore int
var ordinary int
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "_cgo_gotypes.go", generated, 0)
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := (&types.Config{}).Check("example.com/m/p", fset, []*ast.File{file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cgo := instrument.CgoBindings(compiled)
	if !cgo.Complete() || len(cgo.Scope().Names()) != 11 {
		t.Fatalf("C declarations: %v", cgo.Scope().Names())
	}
	const source = `package p
import "C"
const step, scale, tag = C.step, C.scale, C.tag
var pointer, allocated *byte = C.inc, C.malloc(1)
var incremented, callErr = ((C.inc(C.current)))
var direct, directErr = C.inc(C.current)
var single = (C.inc(C.current))
var a, b = C.inc(single), C.inc(incremented)
type item struct{ n int }
func add(n int) int {
	box := struct{ value item }{item{n}}
	C.current = C.number(box.value.n) + C.row.Field
	left, right := C.inc(a), C.inc(b)
	_ = C.inc(left)
	_ = C.inc(right)
	next, err := ((C.inc))(C.current)
	if err != nil { return n }
	return int(C.inc(next) + C.value)
}
`
	p := pkg(t, "go1.26", instrument.File{Path: "p.go", Source: []byte(source)})
	p.Cgo, p.Importer = cgo, fakeImporter{"C": cgo}
	d, err := instrument.Discover(p, everyOperator(t))
	if err != nil || len(d.Candidates) == 0 {
		t.Fatalf("discover cgo selectors: %v, %v", err, d.Skips)
	}
	for _, c := range d.Candidates {
		if strings.Contains(c.Key().Fields().Original, "Value_") {
			t.Fatalf("generated name in source: %v", c.Key())
		}
	}
}
