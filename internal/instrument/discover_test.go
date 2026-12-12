package instrument_test

import (
	"fmt"
	"go/ast"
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
`

type fakeImporter map[string]*types.Package

func (f fakeImporter) Import(path string) (*types.Package, error) {
	if p, ok := f[path]; ok {
		return p, nil
	}
	return nil, fmt.Errorf("no package %q", path)
}

func importer(t testing.TB) types.Importer {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "strings.go", stringsSource, 0)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := (&types.Config{}).Check("strings", fset, []*ast.File{file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return fakeImporter{"strings": pkg}
}

func pkg(t testing.TB, version string, files ...instrument.File) instrument.Package {
	t.Helper()
	return instrument.Package{
		Module:     "example.com/m",
		ImportPath: "example.com/m/p",
		GoVersion:  version,
		Files:      files,
		Importer:   importer(t),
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
			"6 bitwise/and-to-or & -> |",
			"6 bitwise/or-to-and | -> &",
			"6 bitwise/xor-to-and ^ -> &",
			"6 bitwise/and-not-to-and &^ -> &",
			"6 bitwise/shl-to-shr << -> >>",
			"6 bitwise/shr-to-shl >> -> <<",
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
`,
		operators: []string{"return-zero"},
		want: []string{
			"7 return-zero/zero return b -> return strings.Builder{}",
			"9 return-zero/zero return p -> return pair{}",
			"11 return-zero/zero return a, a -> return 0, 0",
			"13 return-zero/zero return []int{} -> return nil",
			"16 return-zero/zero return func() int { return 1 } -> return nil",
			"16 return-zero/zero return 1 -> return 0",
			"19 return-zero skip: already returns zero values",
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
					t.Errorf("%s: %v", candidate.Key().Fields().Operator, err)
					continue
				}
				if err := typeCheck(t, imp, map[string][]byte{"p.go": patched.Result()}); err != nil {
					f := candidate.Key().Fields()
					t.Errorf("the patch %s/%s at line %d doesn't type-check: %v\n%s", f.Operator, f.Variant, f.Start.Line, err, patched.Diff("p/p.go"))
				}
			}
			if _, err := identity.NewSet(keys); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestEverySkipReasonHasADistinctDescription(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range instrument.SkipReasons() {
		s := r.String()
		if s == "" || seen[s] {
			t.Errorf("skip reason %d has the description %q", int(r), s)
		}
		seen[s] = true
	}
	if len(seen) != 11 {
		t.Errorf("SkipReasons() = %v", instrument.SkipReasons())
	}
}
