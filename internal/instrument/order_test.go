package instrument

import (
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"go/types"
	"slices"
	"strings"
	"testing"
)

func TestPatchedLexemesKeepTheTokensOnBothSidesSeparate(t *testing.T) {
	tokens := func(source string) []string {
		t.Helper()
		fs := token.NewFileSet()
		file := fs.AddFile("patch.go", -1, len(source))
		var scan scanner.Scanner
		scan.Init(file, []byte(source), func(p token.Position, message string) { t.Fatalf("scan %q at %s: %s", source, p, message) }, scanner.ScanComments)
		var result []string
		for {
			_, tok, lit := scan.Scan()
			if tok == token.EOF {
				return result
			}
			if tok == token.SEMICOLON && lit == "\n" {
				continue
			}
			if lit == "" {
				lit = tok.String()
			}
			result = append(result, lit)
		}
	}
	for _, tc := range []struct{ left, replacement, right string }{
		{"a", "", "z"}, {"_", "", "Z"}, {"λ", "x", "ω"}, {"x", "y", "0"}, {"a0", "A", "9"},
		{"+", "", "+"}, {"&", "^", "="}, {"/", "", "*"}, {"<", "-", "="}, {"!", "", "="},
		{"(", "value", ")"}, {"", "value", ""}, {"", "-", ""}, {"", "", "end"}, {"start", "", ""},
	} {
		const removed = "OLD"
		source := tc.left + removed + tc.right
		fs := token.NewFileSet()
		file := fs.AddFile("src.go", -1, len(source))
		w := walker{fset: fs, file: File{Path: file.Name(), Source: []byte(source)}}
		replacement := w.separated(file.Pos(len(tc.left)), file.Pos(len(tc.left)+len(removed)), tc.replacement)
		patched := tc.left + replacement + tc.right
		want := slices.Concat(tokens(tc.left), tokens(tc.replacement), tokens(tc.right))
		if got := tokens(patched); !slices.Equal(got, want) {
			t.Errorf("%q has tokens %q, want %q", patched, got, want)
		}
	}
}

func TestOperatorPatchesKeepTheirOperandsAndTheEnclosingExpression(t *testing.T) {
	operators := []token.Token{token.LOR, token.LAND, token.EQL, token.ADD, token.MUL, token.SHL}
	var shape func(ast.Expr) string
	shape = func(expr ast.Expr) string {
		switch n := ast.Unparen(expr).(type) {
		case *ast.BinaryExpr:
			return "(" + shape(n.X) + n.Op.String() + shape(n.Y) + ")"
		case *ast.Ident:
			return n.Name
		}
		t.Fatalf("unexpected expression %T", expr)
		return ""
	}
	for _, left := range operators {
		for _, right := range operators {
			for _, source := range []string{
				"a " + left.String() + " b " + right.String() + " c",
				"a " + left.String() + " (b " + right.String() + " c)",
				"(a " + left.String() + " b) " + right.String() + " c",
			} {
				expr, err := parser.ParseExpr(source)
				if err != nil {
					t.Fatal(err)
				}
				read := func(start, end token.Pos) string { return source[start-1 : end-1] }
				var visit func(ast.Expr, ast.Node)
				visit = func(node ast.Expr, parent ast.Node) {
					if p, ok := node.(*ast.ParenExpr); ok {
						visit(p.X, p)
						return
					}
					n, ok := node.(*ast.BinaryExpr)
					if !ok {
						return
					}
					for _, replacement := range operators {
						start, end, patch := operatorPatch(n, parent, replacement.String(), read)
						text := source[:start-1] + patch + source[end-1:]
						changed, err := parser.ParseExpr(text)
						if err != nil {
							t.Fatalf("patch %q for %q: %v", text, source, err)
						}
						original := n.Op
						n.Op = replacement
						want := shape(expr)
						n.Op = original
						if got := shape(changed); got != want {
							t.Fatalf("%q patched to %q has tree %s, want %s", source, text, got, want)
						}
					}
					visit(n.X, n)
					visit(n.Y, n)
				}
				visit(expr, nil)
			}
		}
	}
}

func TestExpressionEffectsAccountForGoTypesAndBuiltins(t *testing.T) {
	cases := []struct {
		expression      string
		panics, ordered bool
	}{
		{"n / d", true, false}, {"n % d", true, false}, {"n / 3", false, false}, {"n + d", false, false},
		{"f / float64(d)", false, false}, {"n << d", true, false}, {"n >> u", false, false}, {"n << 3", false, false},
		{"x == y", true, false}, {"x != y", true, false}, {"v == w", true, false}, {"ar == br", true, false}, {"n == d", false, false},
		{"n == x", true, false}, {"y != n", true, false}, {"n < d", false, false},
		{"a1 + a2", false, false}, {"a1 < a2", false, false},
		{"func([]int) int { return 1 }(s)", false, true},
		{"a[n]", true, false}, {"a[1]", false, false}, {"s[n]", true, false}, {"s[:n]", true, false},
		{"m[x]", true, false}, {"simple[n]", false, false}, {"x.(int)", true, false}, {"p.value", true, false}, {"plain.value", false, false},
		{"[2]int(s)", true, false}, {"(*[2]int)(s)", true, false}, {"[]int(s)", false, false}, {"float64(n)", false, false},
		{"max(n, d)", false, false}, {"min(n, d)", false, false}, {"len(s)", false, false}, {"cap(s)", false, false},
		{"new(int)", false, false}, {"real(z)", false, false}, {"imag(z)", false, false}, {"complex(f, f)", false, false},
		{"call()", false, true}, {"<-ch", false, true}, {"append(s, n)", false, true}, {"copy(s, s)", false, true},
	}
	var body strings.Builder
	for _, tc := range cases {
		body.WriteString("_ = " + tc.expression + "\n")
	}
	source := "package sample\ntype rec struct { value int }; type box struct { value any }\n" +
		"func effects[T ~int](a1, a2 T, n, d int, u uint, f float64, z complex128, a [2]int, s []int, m map[any]int, simple map[int]int, x, y any, v, w box, ar, br [1]any, p *rec, plain rec, ch chan int, call func() int) {\n" + body.String() + "}\n"
	p := Package{Module: "example.org/effects", ImportPath: "example.org/effects", GoVersion: "go1.26", Files: []File{{Path: "effects.go", Source: []byte(source)}}}
	checked, err := check(p, p.Files)
	if err != nil || len(checked.errors) != 0 {
		t.Fatalf("check expressions: %v, %v", err, checked)
	}
	file := checked.files[0]
	effects := newOrderAnalysis(checked.info, checked.pkg, file)
	fn, ok := file.Decls[len(file.Decls)-1].(*ast.FuncDecl)
	if !ok || len(fn.Body.List) != len(cases) {
		t.Fatalf("expected a function containing %d expressions", len(cases))
	}
	for i, tc := range cases {
		assign, ok := fn.Body.List[i].(*ast.AssignStmt)
		if !ok || len(assign.Rhs) != 1 {
			t.Fatalf("expected one expression at fixture index %d", i)
		}
		expr := assign.Rhs[0]
		if got := effects.panics(expr); got != tc.panics {
			t.Errorf("panic possible for %s = %t, want %t", tc.expression, got, tc.panics)
		}
		if got := effects.ordered(expr); got != tc.ordered {
			t.Errorf("ordered operation for %s = %t, want %t", tc.expression, got, tc.ordered)
		}
	}
}

func TestExpressionReadsDistinguishMutableStorageFromLocalValues(t *testing.T) {
	cases := []struct {
		expression string
		reads      bool
	}{
		{"global + n", true}, {"captured", true}, {"addressed", true}, {"n", false},
		{"a[n]", false}, {"s[n]", true}, {"m[n]", true}, {"text[n]", false},
		{"(*p).field", true}, {"p.field", true}, {"value.field", false}, {"ap[:]", true},
		{"len(m)", true}, {"len(ch)", true}, {"cap(ch)", true}, {"len(s)", false}, {"cap(s)", false},
		{"func(map[int]int) int { return 0 }(m)", false},
		{"func() int { return global + captured }", false},
	}
	var body strings.Builder
	for _, tc := range cases {
		body.WriteString("_ = " + tc.expression + "\n")
	}
	const prefix = "package p\ntype rec struct{ field int }; var global int\nfunc checkReads(n, captured, addressed int, a [2]int, s []int, m map[int]int, ch chan int, text string, p *rec, value rec, ap *[2]int){\n_ = &addressed\n"
	pkg := Package{ImportPath: "example.org/p", Files: []File{{Path: "reads.go", Source: []byte(prefix + body.String() + "}\n")}}, GoVersion: "go1.26"}
	c, err := check(pkg, pkg.Files)
	if err != nil || len(c.errors) != 0 {
		t.Fatalf("check reads fixture: %v, %v", err, c)
	}
	file := c.files[0]
	a := newOrderAnalysis(c.info, c.pkg, file)
	fn, ok := file.Decls[len(file.Decls)-1].(*ast.FuncDecl)
	if !ok || len(fn.Body.List) != len(cases)+1 {
		t.Fatal("missing marked expressions")
	}
	for i, tc := range cases {
		assign, ok := fn.Body.List[i+1].(*ast.AssignStmt)
		if !ok || len(assign.Rhs) != 1 {
			t.Fatalf("missing expression %s", tc.expression)
		}
		if got := a.effects(assign.Rhs[0], nil, nil).reads; got != tc.reads {
			t.Errorf("%s reads mutable storage = %t, want %t", tc.expression, got, tc.reads)
		}
	}
}

func TestMovingAPossiblePanicPreservesTheOrderOfOtherCallsAndPanics(t *testing.T) {
	cases := []struct {
		expression    string
		variantPanics bool
		movable       bool
	}{
		{"(n / d) + side()", false, false},
		{"(n + d) + side()", false, true},
		{"(n + d) + side()", true, false},
		{"(n / d) + (d / n)", false, false},
		{"(n / d) + (d + n)", false, true},
	}
	var source strings.Builder
	source.WriteString("package p\nfunc probe(n, d int, side func() int) {\n")
	for _, tc := range cases {
		source.WriteString("_ = " + tc.expression + "\n")
	}
	source.WriteString("}\n")
	pkg := Package{ImportPath: "example.org/p", GoVersion: "go1.26", Files: []File{{Path: "order.go", Source: []byte(source.String())}}}
	c, err := check(pkg, pkg.Files)
	if err != nil || len(c.errors) != 0 {
		t.Fatalf("checking order fixture: %v, %v", err, c)
	}
	file := c.files[0]
	analysis := newOrderAnalysis(c.info, c.pkg, file)
	fn, ok := file.Decls[0].(*ast.FuncDecl)
	if !ok || len(fn.Body.List) != len(cases) {
		t.Fatal("fixture lacks the expected function body")
	}
	for i, tc := range cases {
		assign, ok := fn.Body.List[i].(*ast.AssignStmt)
		if !ok || len(assign.Rhs) != 1 {
			t.Fatalf("missing assignment for %s", tc.expression)
		}
		unit, ok := assign.Rhs[0].(*ast.BinaryExpr)
		if !ok {
			t.Fatalf("missing binary expression for %s", tc.expression)
		}
		site := ast.Unparen(unit.X)
		if got := analysis.keepsOrder(unit, site, []ast.Node{unit, unit.X}, tc.variantPanics); got != tc.movable {
			t.Errorf("%s with variant panic %t: movable = %t, want %t", tc.expression, tc.variantPanics, got, tc.movable)
		}
	}
}

func TestImplicitAddressesAndClosuresMarkTheStorageTheyCanChange(t *testing.T) {
	const source = `package p
type value struct{ x int }
func (*value) pointer() {}
func (value) copy() {}
func probe(captured, plain int, receiver, copied value, pointer *value, array [2]value, sliced [3]int) {
	_ = receiver.pointer
	_ = copied.copy
	_ = pointer.pointer
	_ = &((array[1]).x)
	_ = sliced[:]
	_ = func(argument int) int {
		inner := argument
		return inner + captured + later
	}
	_ = -plain
}
var later int
`
	pkg := Package{ImportPath: "example.org/p", Files: []File{{Path: "storage.go", Source: []byte(source)}}, GoVersion: "go1.26"}
	c, err := check(pkg, pkg.Files)
	if err != nil || len(c.errors) > 0 {
		t.Fatalf("checking storage fixture: %v, %v", err, c)
	}
	a := newOrderAnalysis(c.info, c.pkg, c.files[0])
	want := map[string]bool{"captured": true, "plain": false, "receiver": true, "copied": false, "pointer": false,
		"array": true, "sliced": true, "argument": false, "inner": false, "later": true}
	for _, obj := range c.info.Defs {
		v, ok := obj.(*types.Var)
		if !ok {
			continue
		}
		aliased, found := want[v.Name()]
		if !found {
			continue
		}
		if a.aliased[v] != aliased {
			t.Errorf("%s considered aliased = %t, want %t", v.Name(), a.aliased[v], aliased)
		}
		delete(want, v.Name())
	}
	if len(want) > 0 {
		t.Fatalf("fixture lacks variables %v", want)
	}
}

func TestTypeArgumentsAreNotIndexReadsOrRuntimeOperations(t *testing.T) {
	src := "package p\ntype List[T any] []T\nvar items List[int]\n"
	p := Package{ImportPath: "example.org/p", GoVersion: "go1.26", Files: []File{{Path: "p.go", Source: []byte(src)}}}
	c, err := check(p, p.Files)
	if err != nil || len(c.errors) != 0 {
		t.Fatalf("check type argument: %v, %v", err, c)
	}
	a := newOrderAnalysis(c.info, c.pkg, c.files[0])
	var examined bool
	ast.Inspect(c.files[0], func(n ast.Node) bool {
		if index, ok := n.(*ast.IndexExpr); ok {
			examined = true
			if a.value(index) || a.panics(index) || a.reads(index) {
				t.Error("type instantiation treated as an index operation")
			}
		}
		return true
	})
	if !examined {
		t.Fatal("missing type instantiation")
	}
	unknown := ast.NewIdent("missing")
	if a.underlying(unknown) != nil || a.value(unknown) {
		t.Error("unresolved expression has a type or value")
	}
}

func TestOperatorChangesReplaceOnlyTheTokensNeededForGrouping(t *testing.T) {
	for _, tc := range []struct{ text, op, original, want string }{
		{"a + b", "-", "+", "-"},
		{"a && b", "||", "&&", "||"},
		{"a | b | c", "&", "a | b |", "(a | b) &"},
		{"a || b && c", "&&", "|| b && c", "&& (b && c)"},
	} {
		expr, err := parser.ParseExpr(tc.text)
		if err != nil {
			t.Fatal(err)
		}
		b, ok := expr.(*ast.BinaryExpr)
		if !ok {
			t.Fatalf("binary expression required: %T", expr)
		}
		read := func(start, end token.Pos) string { return tc.text[start-1 : end-1] }
		start, end, patch := operatorPatch(b, nil, tc.op, read)
		if got := read(start, end); got != tc.original || patch != tc.want {
			t.Errorf("changing %q to %s replaces %q with %q, want %q with %q", tc.text, tc.op, got, patch, tc.original, tc.want)
		}
	}
}

func TestReadIndexRespectsFileAndReplacementBoundaries(t *testing.T) {
	source := "package p\nfunc f() { n := 1; println(n) }\n"
	p := Package{Module: "example.org/p", ImportPath: "example.org/p", GoVersion: "go1.26", Files: []File{{Path: "p.go", Source: []byte(source)}}}
	c, err := check(p, p.Files)
	if err != nil || len(c.errors) != 0 {
		t.Fatalf("type checking read positions: %v, %v", err, c)
	}
	f := c.files[0]
	w := walker{fset: c.fset, typed: c.pkg, ast: f, info: c.info, file: p.Files[0]}
	for _, pos := range []token.Pos{f.FileStart - 1, f.FileStart, f.FileEnd, f.FileEnd + 1} {
		want := pos == f.FileStart || pos == f.FileEnd
		if w.inFile(pos) != want {
			t.Errorf("file [%d, %d] contains %d = %t", f.FileStart, f.FileEnd, pos, !want)
		}
	}
	w.indexUses()
	w.indexUses()
	if len(w.reads) != 1 {
		t.Fatalf("expected one indexed read, got %+v", w.reads)
	}
	r := w.reads[0]
	if w.removesLastUse(r.obj.Pos()+1, r.pos) || !w.removesLastUse(r.pos, r.pos+1) || w.removesLastUse(r.obj.Pos(), r.pos+1) {
		t.Errorf("replacement at the boundaries of declaration %d and read %d", r.obj.Pos(), r.pos)
	}
}

func TestTypeChecksRequireActualOrderedAndNumericTypes(t *testing.T) {
	if ordered(nil) || ordered(types.Typ[types.Bool]) || ordered(types.Typ[types.Complex64]) || !ordered(types.Typ[types.String]) {
		t.Error("ordered types must allow ordering comparisons")
	}
	integerOnly := types.NewInterfaceType(nil, []types.Type{types.Typ[types.Int]}).Complete()
	if !interfaceTerms(integerOnly, func(b *types.Basic) bool { return b.Info()&types.IsInteger != 0 }) {
		t.Error("an exact int constraint lost its only term")
	}
	intersection := types.NewInterfaceType(nil, []types.Type{integerOnly, types.Typ[types.String]}).Complete()
	if interfaceTerms(intersection, func(b *types.Basic) bool { return b.Info()&types.IsInteger != 0 }) {
		t.Error("the first embedded interface masked a noninteger term")
	}
}

func TestConstraintsWithoutNumericTermsDoNotProveAnArithmeticProperty(t *testing.T) {
	empty := types.NewInterfaceType(nil, nil).Complete()
	if interfaceTerms(empty, func(*types.Basic) bool { return true }) {
		t.Fatal("assumed an unrestricted constraint contains only numeric terms")
	}
}

func TestOnlyTheLengthOfAnArrayTypeRequiresAConstant(t *testing.T) {
	array := &ast.ArrayType{Len: ast.NewIdent("size"), Elt: ast.NewIdent("element")}
	w := walker{stack: []ast.Node{array, array.Len}}
	if !w.inConstantContext() {
		t.Error("allowed a nonconstant array length")
	}
	w.stack[1] = array.Elt
	if w.inConstantContext() {
		t.Error("required a constant for the element type")
	}
}

func TestIndexedKeysRequireConstantsOnlyForSlicesAndArrays(t *testing.T) {
	key, value := ast.NewIdent("key"), ast.NewIdent("value")
	entry := &ast.KeyValueExpr{Key: key, Value: value}
	lit := &ast.CompositeLit{Elts: []ast.Expr{entry}}
	for _, tc := range []struct {
		typ      types.Type
		constant bool
	}{
		{types.NewArray(types.Typ[types.Int], 1), true},
		{types.NewSlice(types.Typ[types.Int]), true},
		{types.NewMap(types.Typ[types.Int], types.Typ[types.Int]), false},
	} {
		w := walker{info: &types.Info{Types: map[ast.Expr]types.TypeAndValue{lit: {Type: tc.typ}}}}
		w.stack = []ast.Node{lit, entry, key}
		if got := w.inConstantContext(); got != tc.constant {
			t.Errorf("constant index for %s = %t", tc.typ, got)
		}
		w.stack[2] = value
		if w.inConstantContext() {
			t.Errorf("required a constant element in %s", tc.typ)
		}
	}
}

func TestALaterSelectorDoesNotHideAShadowedIdentifier(t *testing.T) {
	const src = `package p
const offset = 1
var config struct{ Size int }
var size = offset + config.Size
func f(offset int) { println(offset) }
`
	p := Package{Module: "example.org/p", ImportPath: "example.org/p", GoVersion: "go1.26", Files: []File{{Path: "p.go", Source: []byte(src)}}}
	c, err := check(p, p.Files)
	if err != nil || len(c.errors) != 0 {
		t.Fatalf("checking names: %v, %v", err, c)
	}
	var expr *ast.BinaryExpr
	var at token.Pos
	for node := range ast.Preorder(c.files[0]) {
		switch n := node.(type) {
		case *ast.BinaryExpr:
			expr = n
		case *ast.CallExpr:
			at = n.Pos()
		}
	}
	if expr == nil || !at.IsValid() {
		t.Fatal("expected an addition and a call in the fixture")
	}
	w := walker{typed: c.pkg, info: c.info}
	if !w.spellable(expr, expr.Pos()) || w.spellable(expr, at) {
		t.Error("the expression should refer to the package constant only outside f")
	}
}
