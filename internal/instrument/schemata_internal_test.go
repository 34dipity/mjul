package instrument

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"go/types"
	"slices"
	"strings"
	"testing"

	"github.com/P4suta/mjul/internal/core/catalog"
)

func TestDiscoveryUsesTheCatalogOrderForVariantsAtTheSameLocation(t *testing.T) {
	for _, operator := range catalog.Operators() {
		for index, variant := range operator.Variants() {
			if got := variantIndex(operator, variant.Name); got != index {
				t.Errorf("order of %s/%s = %d, want %d", operator, variant.Name, got, index)
			}
		}
		if got := variantIndex(operator, ""); got != -1 {
			t.Errorf("operator-wide skip for %s has index %d, want -1", operator, got)
		}
	}
}

func TestTypeDiagnosticsBelongToTheSmallestLiveSpanInTheirFile(t *testing.T) {
	fset := token.NewFileSet()
	a := fset.AddFile("a.go", -1, 40)
	b := fset.AddFile("b.go", -1, 40)
	a.AddLineColumnInfo(7, "redirected.go", 17, 1)
	outer := &site{slots: map[string]int{"outer": 0}, outputs: []span{{2, 20}}}
	inner := &site{slots: map[string]int{"inner": 1}, outputs: []span{{8, 12}}, copies: []span{{19, 25}}}
	unused := &site{dropped: true, outputs: []span{{9, 10}}}
	other := &site{slots: map[string]int{"other": 2}, outputs: []span{{8, 12}}}
	e := &embedder{
		pkg:   Package{Files: []File{{Path: a.Name()}, {Path: b.Name()}}},
		sites: [][]*site{{outer, unused, inner}, {other}}, outcomes: make([]outcome, 3),
	}
	for offset := range 30 {
		var want *site
		switch {
		case offset >= 8 && offset < 12, offset >= 19 && offset < 25:
			want = inner
		case offset >= 2 && offset < 20:
			want = outer
		}
		if got := e.innermost(a.Name(), offset); got != want {
			t.Errorf("guard at %s:%d = %p, want %p", a.Name(), offset, got, want)
		}
	}
	typeError := func(f *token.File, off int, message string) error {
		return types.Error{Fset: fset, Pos: f.Pos(off), Msg: message}
	}
	c := &checked{fset: fset, errors: []error{typeError(b, 10, "other file"), typeError(a, 8, "first byte"), typeError(a, 19, "copied expression")}}
	for _, tc := range []struct {
		file string
		span span
		want bool
	}{
		{a.Name(), span{7, 8}, false}, {a.Name(), span{8, 9}, true}, {a.Name(), span{9, 19}, false},
		{a.Name(), span{19, 20}, true}, {b.Name(), span{8, 9}, false}, {b.Name(), span{10, 11}, true},
	} {
		if got := errorsWithin(c, tc.file)(tc.span); got != tc.want {
			t.Errorf("type error within %s %v = %t, want %t", tc.file, tc.span, got, tc.want)
		}
	}
	general := errors.New("package-level failure")
	another := errors.New("second failure")
	c.errors = append(c.errors, general, another)
	var rejected *EmbedError
	if err := e.failSites(c); !errors.As(err, &rejected) || !slices.Equal(rejected.Errors, []error{general, another}) || inner.dropped || other.dropped {
		t.Fatalf("unmapped diagnostic partially rejected candidates: %v", err)
	}
	c.errors = c.errors[:len(c.errors)-2]
	if err := e.failSites(c); err != nil {
		t.Fatal(err)
	}
	if outer.dropped || !inner.dropped || !other.dropped || !slices.Equal(e.outcomes[1].errors, []string{"first byte", "copied expression"}) ||
		!slices.Equal(e.outcomes[2].errors, []string{"other file"}) {
		t.Fatalf("mapped diagnostics = %+v", e.outcomes)
	}
}

func TestExpressionDelimitersComeOnlyFromALiveGuardOverTheWholeOperand(t *testing.T) {
	file := token.NewFileSet().AddFile("p.go", -1, 40)
	id := &ast.Ident{NamePos: file.Pos(10), Name: "term"}
	current := &site{start: 8, end: 20}
	live := &site{slots: map[string]int{"add-to-sub": 0}}
	for _, tc := range []struct {
		name  string
		other site
		want  bool
	}{
		{"expression", site{start: 10, end: 14, rank: expressionRank}, true},
		{"common start", site{start: 10, end: 15, rank: expressionRank}, false},
		{"common end", site{start: 9, end: 14, rank: expressionRank}, false},
		{"later expression", site{start: 11, end: 15, rank: expressionRank}, false},
		{"dropped", site{start: 10, end: 14, rank: expressionRank, dropped: true}, false},
		{"fallback", site{start: 10, end: 14, rank: expressionRank, fallback: true}, false},
		{"statement", site{start: 10, end: 14, rank: statementRank}, false},
		{"empty unit", site{start: 10, end: 14, rank: unitRank, unit: &unit{}}, false},
		{"active unit", site{start: 10, end: 14, rank: unitRank, unit: &unit{members: []*site{live}}}, true},
	} {
		r := renderer{tf: file, sites: []*site{current, &tc.other}}
		if got := r.delimited(current, id); got != tc.want {
			t.Errorf("%s delimits the operand = %t, want %t", tc.name, got, tc.want)
		}
	}
}

func TestNestedConversionsIncludeSitesThatShareOneBoundary(t *testing.T) {
	outer := &site{file: 1, start: 8, end: 14}
	for _, tc := range []struct {
		other *site
		want  bool
	}{
		{outer, false},
		{&site{file: 1, start: 8, end: 11}, true},
		{&site{file: 1, start: 10, end: 14}, true},
		{&site{file: 1, start: 8, end: 15}, false},
		{&site{file: 1, start: 7, end: 14}, false},
		{&site{file: 2, start: 8, end: 14}, false},
	} {
		if got := outer.contains(tc.other); got != tc.want {
			t.Errorf("%+v contains %+v = %t, want %t", outer, tc.other, got, tc.want)
		}
	}
}

func TestSpelledGuardTypesResolveToTheOriginalTypeAtTheSite(t *testing.T) {
	const src = "package p\ntype Name int\ntype Alias = Name\ntype Box[T any] struct{ X T }\nfunc probe[T any]() { return }\nfunc shadow(int string) { return }\n"
	p := Package{ImportPath: "example.org/p", GoVersion: "go1.26", Files: []File{{Path: "p.go", Source: []byte(src)}}}
	c, err := check(p, p.Files)
	if err != nil || len(c.errors) != 0 {
		t.Fatalf("parse source types: %v, %v", err, c)
	}
	e := embedder{pkg: p, original: c}
	f := c.fset.File(c.files[0].Pos())
	at := f.Pos(strings.Index(src, "return"))
	eval := func(s string) types.Type {
		t.Helper()
		v, err := types.Eval(c.fset, c.pkg, at, s)
		if err != nil || !v.IsType() {
			t.Fatalf("resolve type %q: %v", s, err)
		}
		return v.Type
	}
	for _, s := range []string{"bool", "byte", "T", "Name", "Alias", "*int", "map[*Name][][3]int", "chan int",
		"chan<- (<-chan int)", "chan (<-chan int)", "<-chan chan<- int", "interface{}", "struct{}",
		"func()", "func(...int) bool", "func(*Name, ...[]T) (int, chan<- bool)"} {
		original := eval(s)
		spelled, ok := e.spell(original, 0, at)
		if !ok || !types.Identical(original, eval(spelled)) {
			t.Errorf("spelling %q for %s does not resolve to the same type", spelled, s)
		}
	}
	for _, s := range []string{"Box[int]", "struct{ X int }", "interface{ M() }", "map[struct{ X int }]int", "func() struct{ X int }", "func(struct{ X int })"} {
		if spelled, ok := e.spell(eval(s), 0, at); ok {
			t.Errorf("unsupported type %s acquired spelling %q", s, spelled)
		}
	}
	if _, ok := e.spell(types.Typ[types.Int], 0, f.Pos(strings.LastIndex(src, "return"))); ok {
		t.Error("a shadowed predeclared integer type was spelled in the local scope")
	}
}

func brokenEmbedder(t *testing.T, source string, form func(r *renderer, s *site)) *embedder {
	t.Helper()
	p := Package{Module: "example.com/m", ImportPath: "example.com/m/p", GoVersion: "go1.26", Files: []File{{Path: "p/p.go", Source: []byte(source)}}}
	selection, err := catalog.Select(catalog.All, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	d, err := Discover(p, selection)
	if err != nil {
		t.Fatal(err)
	}
	original, err := check(p, p.Files)
	if err != nil {
		t.Fatal(err)
	}
	e := &embedder{pkg: p, original: original, candidates: d.Candidates, outcomes: make([]outcome, len(d.Candidates)), prefix: "mjul", runtimePath: "p/mjul_guard.go"}
	if err := e.locate(); err != nil {
		t.Fatal(err)
	}
	for _, s := range e.sites[0] {
		if _, ok := s.slots["add-to-sub"]; ok {
			s.form = form
		}
	}
	return e
}

func TestAFormThatDoesNotTypeCheckFailsOnlyItsOwnCandidates(t *testing.T) {
	e := brokenEmbedder(t, "package p\n\nfunc f(a, b int) (int, int) { return a + b, a * b }\n", func(r *renderer, s *site) {
		r.write(`"broken"`)
	})
	embedding, err := e.converge()
	if err != nil {
		t.Fatal(err)
	}
	if len(embedding.Failures) != 1 || embedding.Failures[0].Key.Fields().Variant != "add-to-sub" || !strings.Contains(strings.Join(embedding.Failures[0].Errors, "\n"), "broken") {
		t.Errorf("failures %+v", embedding.Failures)
	}
	if len(embedding.Guards) == 0 || strings.Contains(string(embedding.Files[0].Source), "broken") {
		t.Errorf("guards %v, file:\n%s", embedding.Guards, embedding.Files[0].Source)
	}
}

func TestAnErrorOutsideEveryGuardRefusesTheEmbedding(t *testing.T) {
	e := brokenEmbedder(t, "package p\n\nfunc f(a, b int) int {\n\tc := a\n\treturn c + b\n}\n", func(r *renderer, s *site) {
		r.write("a + b")
	})
	_, err := e.converge()
	var embedError *EmbedError
	if !errors.As(err, &embedError) || !strings.Contains(err.Error(), "declared and not used") {
		t.Errorf("converge() error = %v", err)
	}
}

func TestAnUnparseableGeneratedExpressionReturnsTheParserDiagnostic(t *testing.T) {
	e := brokenEmbedder(t, "package p\nfunc add(a, b int) int { return a + b }\n", func(r *renderer, s *site) {
		r.write("a + )")
	})
	if _, err := e.converge(); err == nil || !strings.Contains(err.Error(), "p/p.go:2:") || !strings.Contains(err.Error(), "parse") {
		t.Errorf("invalid generated source returned %v", err)
	}
}

func TestTheRuntimeImporterDeclaresOnlyWhatTheGuardImports(t *testing.T) {
	imp := &runtimeImporter{}
	declared := map[string]*types.Package{}
	for path := range runtimeImports {
		first, err := imp.Import(path)
		if err != nil {
			t.Fatal(err)
		}
		declared[path] = first
	}
	for path, first := range declared {
		if again, err := imp.Import(path); err != nil || again != first {
			t.Errorf("Import(%q) twice = %p, %p, %v", path, first, again, err)
		}
	}
	if _, err := imp.Import("net"); err == nil {
		t.Error("the runtime importer declared net")
	}
}

func TestRuntimeImporterRejectsInvalidDeclarationsBeforeCachingThem(t *testing.T) {
	const path = "example.org/invalid"
	t.Cleanup(func() { delete(runtimeImports, path) })
	imp := &runtimeImporter{}
	for _, source := range []string{"package invalid\nfunc (", "package invalid\nvar x unknown\n"} {
		runtimeImports[path] = source
		got, err := imp.Import(path)
		if err == nil || got != nil || imp.declared[path] != nil {
			t.Errorf("accepted invalid declaration %q: %v, %v", source, got, err)
		}
		var syntax scanner.ErrorList
		if errors.As(err, &syntax) != strings.Contains(source, "func (") {
			t.Errorf("unexpected diagnostic for %q: %v", source, err)
		}
	}
}

func TestNestedGuardsPreferTheFirstOfEqualSpansAndRejectUnknownFiles(t *testing.T) {
	first := &site{outputs: []span{{1, 4}}}
	equal := &site{outputs: []span{{1, 4}}}
	last := &site{outputs: []span{{0, 9}}}
	e := embedder{pkg: Package{Files: []File{{Path: "p.go"}}}, sites: [][]*site{{first, equal, last}}}
	if e.innermost("absent.go", 1) != nil || e.innermost("p.go", 1) != first {
		t.Error("diagnostic lost its file or site order")
	}
}

func TestDroppedUnitDropsItsMembersAndNeedsNoRuntime(t *testing.T) {
	const src = "package p\nvar g int\nfunc f(side func() int) int { return g + 1 + side() }\n"
	e := brokenEmbedder(t, src, nil)
	var group *site
	for _, s := range e.sites[0] {
		if s.unit != nil {
			group = s
		} else if !s.fallback {
			e.drop(s, outcome{skipped: true, reason: UnkeepableOrder})
		}
	}
	if group == nil || len(group.unit.members) == 0 {
		t.Fatal("expected a shared unit")
	}
	e.drop(group, outcome{errors: []string{"invalid conversion"}})
	for _, member := range group.unit.members {
		if !member.dropped {
			t.Error("kept a guard in a dropped unit")
		}
	}
	out := e.render()
	if len(out.order) != 0 || len(out.sources) != 1 || out.changed[0] || string(out.sources[0].Source) != src {
		t.Fatalf("dropped unit emitted guards %v or rewrote the original file", out.order)
	}
}

func TestTypeArgumentRequiresADirectGenericCall(t *testing.T) {
	id := ast.NewIdent("plain")
	info := &types.Info{Instances: map[*ast.Ident]types.Instance{id: {}}}
	for _, call := range []*ast.CallExpr{nil, {Fun: id}, {Fun: &ast.SelectorExpr{Sel: id}}, {Fun: ast.NewIdent("unknown")}} {
		if typeArgument(info, call) != nil {
			t.Errorf("found a type argument in %v", call)
		}
	}
}

func TestPrefixAlsoReservesTheLastElementOfAliasedImportPaths(t *testing.T) {
	const src = "package p\nimport other \"example.org/mjulx\"\n"
	file, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := choosePrefix([]*ast.File{file}); got != "mjul0" {
		t.Errorf("chose %q despite the import path", got)
	}
}

func TestGuardTypesUseTheCorrectVisiblePackageAlias(t *testing.T) {
	const src = "package p\nimport pth \"path/filepath\"\nimport files \"os\"\nvar _ = pth.Join\nvar _ files.File\nfunc f() { return }\nfunc shadow(files int) { return }\n"
	imp := &runtimeImporter{}
	p := Package{ImportPath: "example.org/p", Importer: imp, GoVersion: "go1.26", Files: []File{{Path: "p.go", Source: []byte(src)}}}
	c, err := check(p, p.Files)
	if err != nil || len(c.errors) != 0 {
		t.Fatalf("check aliases: %v, %v", err, c)
	}
	e := embedder{pkg: p, original: c}
	file := c.fset.File(c.files[0].Pos())
	typ := imp.declared["os"].Scope().Lookup("File").Type()
	at := file.Pos(strings.Index(src, "return"))
	if name, ok := e.spell(typ, 0, at); !ok || name != "files.File" {
		t.Errorf("resolved imported name as %q, %t", name, ok)
	}
	if name, ok := e.spell(typ, 0, file.Pos(strings.LastIndex(src, "return"))); ok {
		t.Errorf("resolved a shadowed package as %q", name)
	}
	if name, ok := e.spell(typ, 0, token.NoPos); ok {
		t.Errorf("resolved %q outside a source file", name)
	}
}

func TestOnlyIdentifierBytesRequireASeparator(t *testing.T) {
	for i := range 256 {
		byteValue := byte(i)
		want := strings.ContainsRune("_abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789", rune(i)) || i > 127
		if identifierByte(byteValue) != want {
			t.Errorf("identifier byte %d, want %t", i, want)
		}
	}
}

func TestAssignmentUnitsPreserveUntypedBlankAndTupleResults(t *testing.T) {
	const src = `package p
type named int
func pair() (named, bool) { return 0, false }
func f() {
	var _ named = 3
	_, x := pair()
	y, _ := 4, true
	var z int
	var target any
	target, _ = 1, false
	_, _, _, _ = x, y, z, target
}
`
	p := Package{ImportPath: "example.org/p", GoVersion: "go1.26", Files: []File{{Path: "p.go", Source: []byte(src)}}}
	c, err := check(p, p.Files)
	if err != nil || len(c.errors) != 0 {
		t.Fatalf("checking assignment fixture: %v, %v", err, c)
	}
	l := locator{e: &embedder{pkg: p, original: c}}
	var nodes []ast.Node
	ast.Inspect(c.files[0], func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ValueSpec:
			nodes = append(nodes, n)
		case *ast.AssignStmt:
			if n.Tok == token.DEFINE || len(n.Lhs) == 2 {
				nodes = append(nodes, n)
			}
		}
		return true
	})
	if len(nodes) != 6 {
		t.Fatalf("found %d declarations", len(nodes))
	}
	named := c.pkg.Scope().Lookup("named").Type()
	for i, want := range [][]types.Type{{named}, {named, types.Typ[types.Bool]}, {types.Typ[types.Int], types.Typ[types.Bool]}} {
		if _, got, ok := l.assignment(nodes[i]); !ok || !slices.Equal(got, want) {
			t.Errorf("types for assignment %d = %v, %t, want %v", i, got, ok, want)
		}
	}
	if _, _, ok := l.assignment(nodes[3]); ok {
		t.Error("a declaration without an initializer became an assignment unit")
	}
	if _, got, ok := l.assignment(nodes[5]); !ok || len(got) != 2 || !types.Identical(got[0], types.Universe.Lookup("any").Type()) || got[1] != types.Typ[types.Bool] {
		t.Errorf("assigning to an interface and a blank identifier returned %v, %t", got, ok)
	}
	short, ok := nodes[1].(*ast.AssignStmt)
	if !ok {
		t.Fatal("expected a tuple assignment")
	}
	bad := &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("_"), ast.NewIdent("_"), ast.NewIdent("_")}, Rhs: short.Rhs}
	if _, _, ok := l.assignment(bad); ok {
		t.Error("read an extra result from a tuple")
	}
}

func TestOnlyLiveCandidateSlotsCanMakeAUnitSwitch(t *testing.T) {
	for _, s := range []*site{{}, {dropped: true, slots: map[string]int{"add-to-sub": 0}}} {
		l := locator{e: &embedder{original: &checked{}}}
		l.value(s, ast.NewIdent("unused"), false)
		if s.fallback || len(l.sites) > 0 || s.dropped != (len(s.slots) > 0) {
			t.Errorf("added an unused site to a unit: %+v", s)
		}
	}
	r := renderer{}
	empty := &site{dropped: true, slots: map[string]int{"outer": 0}}
	live := &site{slots: map[string]int{"inner": 1}}
	u := &unit{members: []*site{empty, live}}
	if got := r.live(u); len(got) != 1 || got[0].site != live || got[0].variant != "inner" {
		t.Errorf("live members = %+v", got)
	}
	if arrayLength(nil) || !arrayLength(types.NewPointer(types.NewArray(types.Typ[types.Int], 2))) {
		t.Error("array length classification failed")
	}
}

func TestGuardTypeSpellingRejectsMethodsAndGenericSignatures(t *testing.T) {
	const src = "package p\ntype number int\nfunc (number) value() {}\nfunc generic[T any]() {}\n"
	p := Package{ImportPath: "example.org/p", GoVersion: "go1.26", Files: []File{{Path: "p.go", Source: []byte(src)}}}
	c, err := check(p, p.Files)
	if err != nil || len(c.errors) != 0 {
		t.Fatalf("check signatures: %v, %v", err, c)
	}
	e := embedder{original: c}
	for _, def := range c.info.Defs {
		if f, ok := def.(*types.Func); ok {
			if got, ok := e.spell(f.Type(), 0, f.Pos()); ok {
				t.Errorf("resolved %s to %q", f, got)
			}
		}
	}
}

func TestEmbeddingReportsEveryUnclaimedCandidateInOrder(t *testing.T) {
	e := brokenEmbedder(t, "package p\nfunc f(x int) int { return x+1 }\nfunc g(y int) int { return y+2 }\n", nil)
	candidates := slices.Clone(e.candidates)
	if len(candidates) < 2 {
		t.Fatal("missing fixture candidates")
	}
	for i := range candidates {
		candidates[i].start++
	}
	slices.Reverse(candidates)
	_, err := Embed(e.pkg, candidates)
	if err == nil || !strings.HasPrefix(err.Error(), "no site holds the candidates ") {
		t.Fatalf("unmatched sites returned %v", err)
	}
	missing := strings.Split(strings.TrimPrefix(err.Error(), "no site holds the candidates "), ", ")
	var want []string
	for _, c := range candidates {
		f := c.Key().Fields()
		want = append(want, fmt.Sprintf("%s:%d:%d %s/%s", f.File, f.Start.Line, f.Start.Column, f.Operator, f.Variant))
	}
	slices.Sort(want)
	if !slices.Equal(missing, want) {
		t.Errorf("missing sites %v, want %v", missing, want)
	}
}

func TestTypedOperatorsRetainTheirOperandTypesAcrossGuardPlacement(t *testing.T) {
	const source = "package p\ntype count uint8\ntype value int16\nfunc f(n value, k count) bool { return -n < n<<k }\n"
	e := brokenEmbedder(t, source, nil)
	expected := map[string]string{"remove-minus": "value", "lt-to-le": "value", "shl-to-shr": "value"}
	for _, s := range e.sites[0] {
		for v := range s.slots {
			name, want := expected[v]
			if !want {
				continue
			}
			if s.want == nil || !strings.HasSuffix(s.want.String(), "."+name) || s.countConvert != "" {
				t.Errorf("%s expected %s and an unchanged count, got %v and %q", v, name, s.want, s.countConvert)
			}
			delete(expected, v)
		}
	}
	if len(expected) != 0 {
		t.Errorf("unseen operators: %v", expected)
	}
}

func TestConversionContinuesAfterAnUnspellableSibling(t *testing.T) {
	e := brokenEmbedder(t, "package p\nfunc f(x int) int { return x+1 }\n", nil)
	at := e.original.files[0].Decls[0].Pos()
	first := &site{start: 1, end: 2, at: at, convert: "already converted", want: types.Typ[types.Int], slots: map[string]int{"first": 0}}
	second := &site{start: 3, end: 4, at: at, want: types.Typ[types.Int]}
	e.convert([]*site{first, second}, func(s *site) *string { return &s.convert }, func(s *site) types.Type { return s.want })
	if !first.dropped || !e.outcomes[0].skipped || e.outcomes[0].reason != UnspellableType || second.dropped || second.convert != "int" {
		t.Errorf("conversion results: first %+v, second %+v, outcomes %+v", first, second, e.outcomes)
	}
}

func TestRemovedUnitPreservesTheOriginalExpression(t *testing.T) {
	source := "left + right"
	files := token.NewFileSet()
	node, err := parser.ParseExprFrom(files, "x.go", source, 0)
	if err != nil {
		t.Fatal(err)
	}
	tokens := files.File(node.Pos())
	for _, kind := range []unitKind{statementUnit, conditionUnit, assignmentUnit, expressionUnit} {
		s := &site{unit: &unit{node: node, kind: kind, from: node.Pos(), to: node.End(), members: []*site{{dropped: true}}}}
		r := &renderer{tf: tokens, src: []byte(source), sites: []*site{s}}
		r.unit(s)
		if got := r.b.String(); got != source {
			t.Errorf("unit %d without guards rendered %q", kind, got)
		}
	}
}

func TestOnlyUntypedNonintegerShiftCountsRequireUint(t *testing.T) {
	const src = `package p
func f(x int) int { return x<<3 + x>>2.0 }
func g(x int, uint int) int { return x<<2.0 + uint }
func h(x float64) float64 { return x*2.0 }
`
	e := brokenEmbedder(t, src, nil)
	seen := 0
	for _, s := range e.sites[0] {
		for variant, slot := range s.slots {
			if variant != "shl-to-shr" && variant != "shr-to-shl" && variant != "mul-to-div" {
				continue
			}
			seen++
			key := e.candidates[slot].key.Fields()
			if key.Start.Line == 3 {
				if !s.dropped || e.outcomes[slot].reason != UnspellableType {
					t.Errorf("shadowed uint left an active shift at %+v", key.Start)
				}
				continue
			}
			want := ""
			if variant == "shr-to-shl" {
				want = "uint"
			}
			if s.dropped || s.countConvert != want {
				t.Errorf("%s count conversion = %q, dropped = %t", variant, s.countConvert, s.dropped)
			}
		}
	}
	if seen != 4 {
		t.Fatalf("checked %d operators", seen)
	}
}

func TestTheEnclosingUnitDistinguishesAssignmentsFromDeclarations(t *testing.T) {
	const src = `package p
var global int
func change() int { global++; return 1 }
func f() {
	x := global + 1 + change()
	x += global + 1 + change()
	x = global + 1 + change()
	_ = any(global + 1 + change()).(int)
	_ = x
}
`
	e := brokenEmbedder(t, src, nil)
	var kinds []unitKind
	for _, s := range e.sites[0] {
		if s.unit != nil {
			kinds = append(kinds, s.unit.kind)
		}
	}
	if !slices.Equal(kinds, []unitKind{assignmentUnit, statementUnit, statementUnit, statementUnit}) {
		t.Errorf("enclosing units = %v", kinds)
	}
}

func TestPureBoundaryComparisonsStayLocalBesideACall(t *testing.T) {
	e := brokenEmbedder(t, "package p\nfunc f(x, y int, call func() int) (bool, int) { return x < y, call() }\n", nil)
	for _, s := range e.sites[0] {
		if _, ok := s.slots["lt-to-le"]; ok {
			if s.dropped || s.fallback || s.unit != nil {
				t.Fatalf("a comparison of local integers required a whole statement switch: %+v", s)
			}
			return
		}
	}
	t.Fatal("no boundary comparison in fixture")
}

func TestDroppedSitesDoNotHideLaterTypeMismatches(t *testing.T) {
	e := brokenEmbedder(t, "package p\nfunc f(x, y int) int { return x+y }\n", nil)
	var sum *site
	for _, s := range e.sites[0] {
		if _, ok := s.slots["add-to-sub"]; ok {
			sum = s
		} else {
			e.drop(s, outcome{skipped: true, reason: UnspellableType})
		}
	}
	if sum == nil || sum.order == 0 || !e.sites[0][0].dropped {
		t.Fatal("expected a skipped return before an addition")
	}
	sum.calls = []span{{sum.start, sum.end}}
	if !e.preserveTypes(e.original) || sum.convert != "int" || sum.dropped {
		t.Errorf("missed a conversion after a dropped site: %+v", sum)
	}
}
