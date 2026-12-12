package instrument

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/P4suta/mjul/internal/core/catalog"
	"github.com/P4suta/mjul/internal/core/identity"
)

type Embedding struct {
	Prefix   string
	Files    []File
	Runtime  File
	Guards   []identity.Key
	Failures []Failure
	Skips    []Skip
}

type Failure struct {
	Key    identity.Key
	Errors []string
}

type EmbedError struct {
	Errors []error
}

func (e *EmbedError) Error() string {
	return fmt.Sprintf("the instrumented package fails to type-check outside every guard: %v", errors.Join(e.Errors...))
}

func Embed(p Package, candidates []Candidate) (Embedding, error) {
	if len(candidates) == 0 {
		return Embedding{}, nil
	}
	original, err := check(p, p.Files)
	if err != nil {
		return Embedding{}, err
	}
	if len(original.errors) > 0 {
		return Embedding{}, &TypeError{Errors: original.errors}
	}
	tests, err := packageTestFiles(p.TestFiles, original.pkg.Name())
	if err != nil {
		return Embedding{}, err
	}
	e := &embedder{
		pkg:        p,
		original:   original,
		candidates: candidates,
		outcomes:   make([]outcome, len(candidates)),
	}
	if redeclaresPredeclared(original.pkg.Scope(), tests) {
		for i := range candidates {
			e.outcomes[i] = outcome{skipped: true, reason: RedeclaredPredeclared}
		}
		return e.result(rendering{}), nil
	}
	e.prefix = choosePrefix(original.files, tests)
	e.runtimePath = runtimePath(p, e.prefix)
	if err := e.locate(); err != nil {
		return Embedding{}, err
	}
	return e.converge()
}

func packageTestFiles(files []File, packageName string) ([]*ast.File, error) {
	fset := token.NewFileSet()
	var parsed []*ast.File
	for _, f := range files {
		file, err := parser.ParseFile(fset, f.Path, f.Source, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		if file.Name.Name == packageName {
			parsed = append(parsed, file)
		}
	}
	return parsed, nil
}

type outcome struct {
	skipped bool
	reason  SkipReason
	errors  []string
}

func (o outcome) dropped() bool {
	return o.skipped || len(o.errors) > 0
}

type embedder struct {
	pkg         Package
	original    *checked
	candidates  []Candidate
	outcomes    []outcome
	sites       [][]*site
	patches     []patchAt
	prefix      string
	runtimePath string
}

type span struct {
	start, end int
}

type siteRank int

const (
	statementRank siteRank = iota
	conditionRank
	unitRank
	expressionRank
)

type site struct {
	file         int
	start, end   int
	rank         siteRank
	order        int
	at           token.Pos
	slots        map[string]int
	form         func(r *renderer, s *site)
	want         types.Type
	convert      string
	countConvert string
	typ          types.Type
	result       string
	dropped      bool
	fallback     bool
	unit         *unit
	outputs      []span
	calls        []span
	copies       []span
}

func (s *site) contains(o *site) bool {
	return s != o && s.file == o.file && s.start <= o.start && o.end <= s.end
}

func (e *embedder) drop(s *site, o outcome) {
	s.dropped = true
	for _, i := range s.slots {
		e.outcomes[i] = o
	}
	if s.unit != nil {
		for _, m := range s.unit.members {
			e.drop(m, o)
		}
	}
}

func (e *embedder) converge() (Embedding, error) {
	instrumented := e.pkg
	instrumented.Importer = &runtimeImporter{base: e.pkg.Importer}
	for {
		out := e.render()
		c, err := check(instrumented, out.sources)
		if err != nil {
			return Embedding{}, fmt.Errorf("the instrumented package doesn't parse: %w", err)
		}
		if e.preserveTypes(c) {
			continue
		}
		if len(c.errors) == 0 {
			return e.result(out), nil
		}
		if err := e.failSites(c); err != nil {
			return Embedding{}, err
		}
	}
}

type rendering struct {
	sources []File
	changed []bool
	order   []int
}

func (e *embedder) render() rendering {
	guards := make([]int, len(e.candidates))
	var out rendering
	for i, o := range e.outcomes {
		guards[i] = -1
		if !o.dropped() {
			guards[i] = len(out.order)
			out.order = append(out.order, i)
		}
	}
	for fi, f := range e.pkg.Files {
		r := &renderer{
			e:      e,
			src:    f.Source,
			tf:     e.original.fset.File(e.original.files[fi].FileStart),
			sites:  e.sites[fi],
			guards: guards,
		}
		changed := false
		for _, s := range r.sites {
			s.outputs, s.calls, s.copies = nil, nil, nil
			changed = changed || !s.dropped
		}
		r.span(0, len(f.Source), -1)
		out.sources = append(out.sources, File{Path: f.Path, Source: []byte(r.b.String())})
		out.changed = append(out.changed, changed)
	}
	if len(out.order) > 0 {
		ids := make([]string, len(out.order))
		for i, c := range out.order {
			ids[i] = e.candidates[c].key.ID().String()
		}
		out.sources = append(out.sources, File{Path: e.runtimePath, Source: runtimeSource(e.prefix, e.original.files[0].Name.Name, ids)})
	}
	return out
}

func (e *embedder) result(out rendering) Embedding {
	embedding := Embedding{Prefix: e.prefix}
	if len(out.order) > 0 {
		for fi, changed := range out.changed {
			if changed {
				embedding.Files = append(embedding.Files, out.sources[fi])
			}
		}
		embedding.Runtime = out.sources[len(out.sources)-1]
	}
	for _, c := range out.order {
		embedding.Guards = append(embedding.Guards, e.candidates[c].key)
	}
	for i, o := range e.outcomes {
		c := e.candidates[i]
		switch {
		case o.skipped:
			f := c.key.Fields()
			embedding.Skips = append(embedding.Skips, Skip{
				File: f.File, Start: f.Start, End: f.End, Operator: c.operator, Variant: f.Variant, Reason: o.reason,
			})
		case len(o.errors) > 0:
			embedding.Failures = append(embedding.Failures, Failure{Key: c.key, Errors: o.errors})
		}
	}
	return embedding
}

func (e *embedder) preserveTypes(c *checked) bool {
	var operands, results []*site
	for fi, sites := range e.sites {
		calls := map[span]*ast.CallExpr{}
		exprs := map[span]ast.Expr{}
		tf := c.fset.File(c.files[fi].FileStart)
		ast.Inspect(c.files[fi], func(n ast.Node) bool {
			x, ok := n.(ast.Expr)
			if !ok {
				return true
			}
			sp := span{tf.Offset(x.Pos()), tf.Offset(x.End())}
			if _, seen := exprs[sp]; !seen {
				exprs[sp] = x
			}
			if call, ok := x.(*ast.CallExpr); ok {
				calls[sp] = call
			}
			return true
		})
		for _, s := range sites {
			if s.dropped {
				continue
			}
			if s.want != nil && slices.ContainsFunc(s.calls, func(sp span) bool { return !sameType(typeArgument(c.info, calls[sp]), s.want) }) {
				operands = append(operands, s)
			}
			if s.typ != nil && !wrapped(s, sites) && !slices.ContainsFunc(s.outputs, errorsWithin(c, e.pkg.Files[fi].Path)) &&
				slices.ContainsFunc(s.outputs, func(sp span) bool { return !sameType(defaulted(c.info.TypeOf(exprs[sp])), defaulted(s.typ)) }) {
				results = append(results, s)
			}
		}
	}
	if len(operands) > 0 {
		e.convert(operands, func(s *site) *string { return &s.convert }, func(s *site) types.Type { return s.want })
		return true
	}
	if len(results) > 0 {
		e.convert(results, func(s *site) *string { return &s.result }, func(s *site) types.Type { return s.typ })
		return true
	}
	return false
}

func wrapped(s *site, sites []*site) bool {
	return slices.ContainsFunc(sites, func(o *site) bool {
		return o.order < s.order && o.start == s.start && o.end == s.end && o.rank == expressionRank && !o.dropped && !o.fallback
	})
}

func (e *embedder) convert(mismatched []*site, conversion func(*site) *string, want func(*site) types.Type) {
	for _, s := range mismatched {
		if slices.ContainsFunc(mismatched, s.contains) {
			continue
		}
		spelled, ok := e.spellConversion(want(s), s.file, s.at)
		if *conversion(s) != "" || !ok {
			e.drop(s, outcome{skipped: true, reason: UnspellableType})
			continue
		}
		*conversion(s) = spelled
	}
}

func (e *embedder) spellConversion(t types.Type, file int, at token.Pos) (string, bool) {
	spelled, ok := e.spell(t, file, at)
	return conversion(spelled), ok
}

func errorsWithin(c *checked, file string) func(span) bool {
	return func(sp span) bool {
		return slices.ContainsFunc(c.errors, func(err error) bool {
			var typeError types.Error
			if !errors.As(err, &typeError) {
				return false
			}
			position := c.fset.PositionFor(typeError.Pos, false)
			return position.Filename == file && sp.start <= position.Offset && position.Offset < sp.end
		})
	}
}

func defaulted(t types.Type) types.Type {
	if t == nil {
		return nil
	}
	return types.Default(t)
}

func sameType(got, want types.Type) bool {
	return got != nil && types.TypeString(got, nil) == types.TypeString(want, nil)
}

func typeArgument(info *types.Info, call *ast.CallExpr) types.Type {
	if call == nil {
		return nil
	}
	name, ok := call.Fun.(*ast.Ident)
	if !ok {
		return nil
	}
	instance, ok := info.Instances[name]
	if !ok || instance.TypeArgs.Len() == 0 {
		return nil
	}
	return instance.TypeArgs.At(0)
}

func (e *embedder) failSites(c *checked) error {
	failed := map[*site][]string{}
	var unmapped []error
	for _, err := range c.errors {
		var typeError types.Error
		if !errors.As(err, &typeError) {
			unmapped = append(unmapped, err)
			continue
		}
		position := c.fset.PositionFor(typeError.Pos, false)
		if s := e.innermost(position.Filename, position.Offset); s != nil {
			failed[s] = append(failed[s], typeError.Msg)
			continue
		}
		unmapped = append(unmapped, err)
	}
	if len(unmapped) > 0 {
		return &EmbedError{Errors: unmapped}
	}
	for s, messages := range failed {
		e.drop(s, outcome{errors: messages})
	}
	return nil
}

func (e *embedder) innermost(file string, offset int) *site {
	fi := slices.IndexFunc(e.pkg.Files, func(f File) bool { return f.Path == file })
	if fi < 0 {
		return nil
	}
	var best *site
	size := 0
	for _, s := range e.sites[fi] {
		if s.dropped {
			continue
		}
		for _, o := range slices.Concat(s.outputs, s.copies) {
			if o.start <= offset && offset < o.end && (best == nil || o.end-o.start < size) {
				best, size = s, o.end-o.start
			}
		}
	}
	return best
}

func (e *embedder) spell(t types.Type, file int, at token.Pos) (string, bool) {
	scope := e.original.pkg.Scope().Innermost(at)
	if scope == nil {
		return "", false
	}
	resolves := func(name string, want types.Object) bool {
		_, got := scope.LookupParent(name, at)
		return got == want
	}
	switch t := t.(type) {
	case *types.Basic:
		return t.Name(), t.Info()&types.IsUntyped == 0 && resolves(t.Name(), types.Universe.Lookup(t.Name()))
	case *types.Alias:
		if spelled, ok := e.spellName(t.Obj(), file, resolves); ok {
			return spelled, true
		}
		return e.spell(types.Unalias(t), file, at)
	case *types.Named:
		if t.TypeArgs().Len() > 0 {
			return "", false
		}
		return e.spellName(t.Obj(), file, resolves)
	case *types.TypeParam:
		return t.Obj().Name(), resolves(t.Obj().Name(), t.Obj())
	case *types.Pointer:
		return e.spellElement("*", t.Elem(), file, at)
	case *types.Slice:
		return e.spellElement("[]", t.Elem(), file, at)
	case *types.Array:
		return e.spellElement("["+strconv.FormatInt(t.Len(), 10)+"]", t.Elem(), file, at)
	case *types.Map:
		key, ok := e.spell(t.Key(), file, at)
		if !ok {
			return "", false
		}
		return e.spellElement("map["+key+"]", t.Elem(), file, at)
	case *types.Chan:
		return e.spellChan(t, file, at)
	case *types.Signature:
		return e.spellSignature(t, file, at)
	case *types.Interface:
		return "interface{}", t.Empty()
	case *types.Struct:
		return "struct{}", t.NumFields() == 0
	}
	return "", false
}

func (e *embedder) spellElement(prefix string, elem types.Type, file int, at token.Pos) (string, bool) {
	spelled, ok := e.spell(elem, file, at)
	return prefix + spelled, ok
}

func (e *embedder) spellChan(t *types.Chan, file int, at token.Pos) (string, bool) {
	elem, ok := e.spell(t.Elem(), file, at)
	if inner, nested := t.Elem().(*types.Chan); nested && inner.Dir() == types.RecvOnly {
		elem = "(" + elem + ")"
	}
	switch t.Dir() {
	case types.SendOnly:
		return "chan<- " + elem, ok
	case types.RecvOnly:
		return "<-chan " + elem, ok
	case types.SendRecv:
	}
	return "chan " + elem, ok
}

func (e *embedder) spellSignature(t *types.Signature, file int, at token.Pos) (string, bool) {
	if t.TypeParams().Len() > 0 || t.Recv() != nil {
		return "", false
	}
	tuple := func(vars *types.Tuple, variadic bool) ([]string, bool) {
		var spelled []string
		for i := range vars.Len() {
			v := vars.At(i).Type()
			prefix := ""
			if variadic && i == vars.Len()-1 {
				slice, ok := v.(*types.Slice)
				if !ok {
					return nil, false
				}
				prefix, v = "...", slice.Elem()
			}
			s, ok := e.spell(v, file, at)
			if !ok {
				return nil, false
			}
			spelled = append(spelled, prefix+s)
		}
		return spelled, true
	}
	params, ok := tuple(t.Params(), t.Variadic())
	if !ok {
		return "", false
	}
	results, ok := tuple(t.Results(), false)
	if !ok {
		return "", false
	}
	spelled := "func(" + strings.Join(params, ", ") + ")"
	switch len(results) {
	case 0:
		return spelled, true
	case 1:
		return spelled + " " + results[0], true
	}
	return spelled + " (" + strings.Join(results, ", ") + ")", true
}

func conversion(spelled string) string {
	for _, prefix := range []string{"*", "<-", "func", "chan"} {
		if strings.HasPrefix(spelled, prefix) {
			return "(" + spelled + ")"
		}
	}
	return spelled
}

func (e *embedder) spellName(obj *types.TypeName, file int, resolves func(string, types.Object) bool) (string, bool) {
	if obj.Pkg() == nil || obj.Pkg() == e.original.pkg {
		return obj.Name(), resolves(obj.Name(), obj)
	}
	if !obj.Exported() {
		return "", false
	}
	for _, spec := range e.original.files[file].Imports {
		name := e.original.info.PkgNameOf(spec)
		if name != nil && name.Imported() == obj.Pkg() && resolves(name.Name(), name) {
			return name.Name() + "." + obj.Name(), true
		}
	}
	return "", false
}

var runtimePredeclared = []string{
	"bool", "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr",
	"float32", "float64", "complex64", "complex128", "string", "len", "panic", "true", "false", "nil",
}

func redeclaresPredeclared(scope *types.Scope, tests []*ast.File) bool {
	declared := map[string]bool{}
	for _, f := range tests {
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil {
					declared[d.Name.Name] = true
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						declared[s.Name.Name] = true
					case *ast.ValueSpec:
						for _, n := range s.Names {
							declared[n.Name] = true
						}
					}
				}
			}
		}
	}
	return slices.ContainsFunc(runtimePredeclared, func(name string) bool {
		return declared[name] || scope.Lookup(name) != nil
	})
}

const basePrefix = "mjul"

func choosePrefix(files ...[]*ast.File) string {
	var names []string
	for _, group := range files {
		for _, f := range group {
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.Ident:
					names = append(names, n.Name)
				case *ast.ImportSpec:
					if p, err := strconv.Unquote(n.Path.Value); err == nil {
						names = append(names, path.Base(p))
					}
				}
				return true
			})
		}
	}
	for k := -1; ; k++ {
		prefix := basePrefix
		if k >= 0 {
			prefix += strconv.Itoa(k)
		}
		if !slices.ContainsFunc(names, func(n string) bool { return strings.HasPrefix(n, prefix) }) {
			return prefix
		}
	}
}

func runtimePath(p Package, prefix string) string {
	taken := map[string]bool{}
	for _, name := range p.DirectoryFiles {
		taken[name] = true
	}
	for _, f := range slices.Concat(p.Files, p.TestFiles) {
		taken[path.Base(f.Path)] = true
	}
	name := prefix + "_guard.go"
	for n := 2; taken[name]; n++ {
		name = prefix + "_guard" + strconv.Itoa(n) + ".go"
	}
	return path.Join(path.Dir(p.Files[0].Path), name)
}

type siteKey struct {
	file       int
	start, end int
	operator   catalog.Operator
	variant    string
}

func (e *embedder) locate() error {
	want := map[siteKey]int{}
	hashes := make([][sha256.Size]byte, len(e.pkg.Files))
	for i, file := range e.pkg.Files {
		hashes[i] = sha256.Sum256(file.Source)
	}
	e.patches = make([]patchAt, len(e.candidates))
	for i, c := range e.candidates {
		f := c.key.Fields()
		if c.file >= len(hashes) || e.pkg.Module != f.Module || e.pkg.Files[c.file].Path != f.File || hashes[c.file] != c.sourceHash {
			return fmt.Errorf("candidate %s no longer matches %s in module %s", c.key.ID(), f.File, f.Module)
		}
		end := c.start + len(f.Original)
		key := siteKey{file: c.file, start: c.start, end: end, operator: c.operator, variant: f.Variant}
		if _, found := want[key]; found {
			return fmt.Errorf("duplicate candidate %s in %s", c.key.ID(), f.File)
		}
		want[key] = i
		e.patches[i] = patchAt{start: c.start, end: end, replacement: f.Replacement}
	}
	e.sites = make([][]*site, len(e.original.files))
	for fi, file := range e.original.files {
		l := &locator{
			e: e, file: fi, tf: e.original.fset.File(file.FileStart), want: want,
			order: newOrderAnalysis(e.original.info, e.original.pkg, file), units: map[ast.Node]placement{},
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if n == nil {
				l.stack = l.stack[:len(l.stack)-1]
				return false
			}
			var parent ast.Node
			if len(l.stack) > 0 {
				parent = l.stack[len(l.stack)-1]
			}
			l.stack = append(l.stack, n)
			l.visit(n, parent)
			return true
		})
		slices.SortStableFunc(l.sites, func(a, b *site) int {
			return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(b.end, a.end), cmp.Compare(a.rank, b.rank))
		})
		for i, s := range l.sites {
			s.order = i
		}
		for _, s := range l.sites {
			if s.unit != nil {
				slices.SortFunc(s.unit.members, func(a, b *site) int { return cmp.Compare(a.order, b.order) })
			}
		}
		e.sites[fi] = l.sites
	}
	if len(want) > 0 {
		var missing []string
		for _, i := range want {
			f := e.candidates[i].key.Fields()
			missing = append(missing, fmt.Sprintf("%s:%d:%d %s/%s", f.File, f.Start.Line, f.Start.Column, f.Operator, f.Variant))
		}
		slices.Sort(missing)
		return fmt.Errorf("no site holds the candidates %s", strings.Join(missing, ", "))
	}
	return nil
}

type locator struct {
	e     *embedder
	file  int
	tf    *token.File
	want  map[siteKey]int
	sites []*site
	stack []ast.Node
	order *orderAnalysis
	units map[ast.Node]placement
}

func (l *locator) newSite(start, end token.Pos, rank siteRank) *site {
	return &site{file: l.file, start: l.tf.Offset(start), end: l.tf.Offset(end), rank: rank, at: start, slots: map[string]int{}}
}

func (l *locator) expressionSite(x ast.Expr) *site {
	s := l.newSite(x.Pos(), x.End(), expressionRank)
	s.typ = l.e.original.info.TypeOf(x)
	return s
}

func (l *locator) claim(s *site, start, end token.Pos, o catalog.Operator, variant string) {
	k := siteKey{file: l.file, start: l.tf.Offset(start), end: l.tf.Offset(end), operator: o, variant: variant}
	if i, ok := l.want[k]; ok {
		s.slots[variant] = i
		delete(l.want, k)
	}
}

func (l *locator) keep(s *site) {
	if len(s.slots) > 0 {
		l.sites = append(l.sites, s)
	}
}

func (l *locator) keepStatement(s *site, n ast.Stmt, parent ast.Node) {
	if header(n, parent) && l.callsRecover(n) {
		l.e.drop(s, outcome{skipped: true, reason: RecoverInFunctionLiteral})
	}
	l.keep(s)
}

func (l *locator) callsRecover(n ast.Node) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			if id, ok := ast.Unparen(n.Fun).(*ast.Ident); ok && l.e.original.info.Uses[id] == types.Universe.Lookup("recover") {
				found = true
			}
		}
		return !found
	})
	return found
}

func (l *locator) replacement(s *site, variant string) string {
	return l.e.candidates[s.slots[variant]].key.Fields().Replacement
}

func header(n ast.Node, parent ast.Node) bool {
	switch p := parent.(type) {
	case *ast.ForStmt:
		return n == p.Init || n == p.Post
	case *ast.IfStmt:
		return n == p.Init
	case *ast.SwitchStmt:
		return n == p.Init
	case *ast.TypeSwitchStmt:
		return n == p.Init
	}
	return false
}

var helperNames = map[token.Token]string{
	token.ADD: "Add", token.SUB: "Sub", token.MUL: "Mul", token.QUO: "Quo", token.REM: "Rem",
	token.AND: "And", token.OR: "Or", token.XOR: "Xor", token.AND_NOT: "AndNot", token.SHL: "Shl", token.SHR: "Shr",
}

var orderedComparisons = map[token.Token]struct{ helper, boundary string }{
	token.LSS: {"Lss", "lt-to-le"},
	token.LEQ: {"Leq", "le-to-lt"},
	token.GTR: {"Gtr", "gt-to-ge"},
	token.GEQ: {"Geq", "ge-to-gt"},
}

func (l *locator) visit(n ast.Node, parent ast.Node) {
	info := l.e.original.info
	switch n := n.(type) {
	case *ast.BinaryExpr:
		l.binary(n)
	case *ast.UnaryExpr:
		s := l.expressionSite(n)
		u, ok := unaryOperators[n.Op]
		if !ok {
			return
		}
		l.claim(s, n.OpPos, n.OpPos+1, u.operator, u.variant)
		if n.Op == token.SUB {
			s.want = info.Types[n].Type
			s.form = func(r *renderer, s *site) { r.minus(s, n, u.variant) }
			l.value(s, n, false)
		} else {
			convert := l.flipConversion(s, n)
			s.form = func(r *renderer, s *site) { r.flip(s, n, convert, u.variant) }
		}
		l.keep(s)
	case *ast.Ident:
		variant := map[string]string{"true": "true-to-false", "false": "false-to-true"}[n.Name]
		if variant == "" || info.Uses[n] != types.Universe.Lookup(n.Name) {
			return
		}
		s := l.expressionSite(n)
		l.claim(s, n.Pos(), n.End(), catalog.Boolean, variant)
		s.form = func(r *renderer, s *site) { r.boolean(s, n, variant) }
		l.keep(s)
	case *ast.IfStmt:
		l.condition(n.Cond, "negate-if", "if-true", "if-false")
	case *ast.ForStmt:
		if n.Cond != nil {
			l.condition(n.Cond, "negate-for", "", "for-false")
		}
	case *ast.IncDecStmt:
		variant := map[token.Token]string{token.INC: "incr-to-decr", token.DEC: "decr-to-incr"}[n.Tok]
		s := l.newSite(n.Pos(), n.End(), statementRank)
		l.claim(s, n.TokPos, n.TokPos+2, catalog.Increment, variant)
		if len(s.slots) > 0 {
			replacement, inHeader := l.replacement(s, variant), header(n, parent)
			s.form = func(r *renderer, s *site) { r.swap(s, n, n.TokPos, n.TokPos+2, variant, replacement, inHeader) }
		}
		l.keepStatement(s, n, parent)
	case *ast.AssignStmt:
		l.assign(n, parent)
	case *ast.ExprStmt:
		s := l.newSite(n.Pos(), n.End(), statementRank)
		l.claim(s, n.Pos(), n.End(), catalog.CallDeletion, "delete")
		inHeader := header(n, parent)
		s.form = func(r *renderer, s *site) { r.remove(s, n, "delete", inHeader) }
		l.keepStatement(s, n, parent)
	case *ast.ReturnStmt:
		s := l.newSite(n.Pos(), n.End(), statementRank)
		l.claim(s, n.Pos(), n.End(), catalog.ReturnZero, "zero")
		if len(s.slots) > 0 {
			replacement := l.replacement(s, "zero")
			s.form = func(r *renderer, s *site) { r.ret(s, n, replacement) }
		}
		l.keep(s)
	case *ast.BranchStmt:
		variant := map[token.Token]string{token.CONTINUE: "continue-to-break", token.BREAK: "break-to-continue"}[n.Tok]
		if variant == "" {
			return
		}
		end := n.TokPos + token.Pos(len(n.Tok.String()))
		s := l.newSite(n.Pos(), n.End(), statementRank)
		l.claim(s, n.TokPos, end, catalog.LoopControl, variant)
		if len(s.slots) > 0 {
			replacement := l.replacement(s, variant)
			s.form = func(r *renderer, s *site) { r.branch(s, n, end, variant, replacement) }
		}
		l.keep(s)
	}
}

func (l *locator) flipConversion(s *site, x ast.Expr) string {
	if len(s.slots) == 0 {
		return ""
	}
	convert, ok := l.asBool(x)
	if !ok {
		l.e.drop(s, outcome{skipped: true, reason: UnspellableType})
	}
	return convert
}

func (l *locator) binary(n *ast.BinaryExpr) {
	info := l.e.original.info
	opEnd := n.OpPos + token.Pos(len(n.Op.String()))
	if c, ok := orderedComparisons[n.Op]; ok {
		negation := l.expressionSite(n)
		l.claim(negation, n.Pos(), n.End(), catalog.NegateComparison, "negate-order")
		negation.form = func(r *renderer, s *site) { r.flip(s, n, "", "negate-order") }
		l.keep(negation)
		s := l.expressionSite(n)
		l.claim(s, n.OpPos, opEnd, catalog.Boundary, c.boundary)
		s.want = info.Types[n.X].Type
		s.form = func(r *renderer, s *site) { r.ordered(s, n, c.helper, c.boundary) }
		l.value(s, n, false)
		l.keep(s)
		return
	}
	s := l.expressionSite(n)
	variantPanics := false
	text := func(start, end token.Pos) string {
		return string(l.e.pkg.Files[l.file].Source[l.tf.Offset(start):l.tf.Offset(end)])
	}
	for _, b := range binaryOperators[n.Op] {
		start, end, _ := operatorPatch(n, l.stack[len(l.stack)-2], b.replacement, text)
		l.claim(s, start, end, b.operator, b.variant)
		switch equality, logical := n.Op == token.EQL || n.Op == token.NEQ, n.Op == token.LAND || n.Op == token.LOR; {
		case equality:
			s.form = func(r *renderer, s *site) { r.flip(s, n, "", b.variant) }
		case logical:
			convert := l.flipConversion(s, n)
			s.form = func(r *renderer, s *site) { r.logical(s, n, convert, b.variant) }
		default:
			s.want = info.Types[n.X].Type
			name := helperNames[n.Op]
			s.form = func(r *renderer, s *site) { r.helper(s, n, name, b.variant) }
			variantPanics = variantPanics || (b.replacement == "/" || b.replacement == "%") && l.order.divisionMayPanic(n)
		}
	}
	if len(s.slots) == 0 {
		return
	}
	if n.Op == token.SHL || n.Op == token.SHR {
		count, ok := info.Types[n.Y].Type.(*types.Basic)
		if ok && count.Info()&types.IsUntyped != 0 && count.Info()&types.IsInteger == 0 {
			spelled, spellable := l.e.spell(types.Typ[types.Uint], l.file, n.Pos())
			if !spellable {
				l.e.drop(s, outcome{skipped: true, reason: UnspellableType})
			}
			s.countConvert = spelled
		}
	}
	if _, helper := helperNames[n.Op]; helper {
		l.value(s, n, variantPanics)
	}
	l.keep(s)
}

func (l *locator) condition(cond ast.Expr, negate, constantTrue, constantFalse string) {
	s := l.newSite(cond.Pos(), cond.End(), conditionRank)
	l.claim(s, cond.Pos(), cond.End(), catalog.NegateCondition, negate)
	if constantTrue != "" {
		l.claim(s, cond.Pos(), cond.End(), catalog.BranchConstant, constantTrue)
	}
	l.claim(s, cond.Pos(), cond.End(), catalog.BranchConstant, constantFalse)
	convert := l.flipConversion(s, cond)
	s.form = func(r *renderer, s *site) { r.condition(s, cond, convert, negate, constantTrue, constantFalse) }
	l.keep(s)
}

func (l *locator) assign(n *ast.AssignStmt, parent ast.Node) {
	s := l.newSite(n.Pos(), n.End(), statementRank)
	inHeader := header(n, parent)
	if a, ok := assignOperators[n.Tok]; ok {
		tokEnd := n.TokPos + token.Pos(len(n.Tok.String()))
		l.claim(s, n.TokPos, tokEnd, catalog.Assignment, a.variant)
		if len(s.slots) > 0 {
			replacement := l.replacement(s, a.variant)
			s.form = func(r *renderer, s *site) { r.swap(s, n, n.TokPos, tokEnd, a.variant, replacement, inHeader) }
		}
	}
	if n.Tok == token.ASSIGN {
		l.claim(s, n.Pos(), n.End(), catalog.StatementDeletion, "delete-assignment")
		s.form = func(r *renderer, s *site) { r.remove(s, n, "delete-assignment", inHeader) }
	}
	l.keepStatement(s, n, parent)
}

type renderer struct {
	e      *embedder
	src    []byte
	tf     *token.File
	sites  []*site
	guards []int
	b      strings.Builder
}

func (r *renderer) offset(p token.Pos) int {
	return r.tf.Offset(p)
}

func (r *renderer) write(s string) {
	r.b.WriteString(s)
}

func (r *renderer) span(start, end, after int) {
	pos := start
	for i := after + 1; i < len(r.sites); i++ {
		s := r.sites[i]
		if s.start >= end {
			break
		}
		if s.start < pos || s.end > end || s.dropped || s.fallback {
			continue
		}
		r.b.Write(r.src[pos:s.start])
		if written := r.b.String(); written != "" && identifierByte(written[len(written)-1]) {
			r.write(" ")
		}
		from := r.b.Len()
		if s.result != "" {
			r.write(s.result + "(")
		}
		s.form(r, s)
		if s.result != "" {
			r.write(")")
		}
		s.outputs = append(s.outputs, span{from, r.b.Len()})
		pos = s.end
	}
	r.b.Write(r.src[pos:end])
}

func identifierByte(b byte) bool {
	return b == '_' || b >= utf8.RuneSelf || 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9'
}

func (r *renderer) node(s *site, n ast.Node) {
	r.span(r.offset(n.Pos()), r.offset(n.End()), s.order)
}

func (r *renderer) has(s *site, variant string) bool {
	_, ok := s.slots[variant]
	return ok
}

func (r *renderer) guard(s *site, variant string) string {
	if i, ok := s.slots[variant]; ok {
		return strconv.Itoa(r.guards[i])
	}
	return "-1"
}

func (r *renderer) on(s *site, variant string) string {
	return r.e.prefix + "On(" + r.guard(s, variant) + ")"
}

func (r *renderer) converted(s *site, to string, n ast.Node) {
	if to == "" {
		r.node(s, n)
		return
	}
	r.write(to + "(")
	r.node(s, n)
	r.write(")")
}

func (r *renderer) operator(e *ast.BinaryExpr, replacement string) {
	opStart := r.offset(e.OpPos)
	if before := r.src[r.offset(e.X.End()):opStart]; strings.Trim(string(before), " \t") != "" {
		r.b.Write(before)
	}
	r.write(replacement)
	after := r.src[opStart+len(e.Op.String()) : r.offset(e.Y.Pos())]
	if len(after) == 0 {
		r.write(" ")
		return
	}
	r.b.Write(after)
}

func (r *renderer) call(s *site, e *ast.BinaryExpr, name string, guards ...string) {
	from := r.b.Len()
	r.write(r.e.prefix + name + "(")
	for _, g := range guards {
		r.write(g + ", ")
	}
	r.converted(s, s.convert, e.X)
	r.operator(e, ",")
	r.converted(s, s.countConvert, e.Y)
	r.write(")")
	s.calls = append(s.calls, span{from, r.b.Len()})
}

func (r *renderer) helper(s *site, e *ast.BinaryExpr, name, variant string) {
	r.call(s, e, name, r.guard(s, variant))
}

func (r *renderer) ordered(s *site, e *ast.BinaryExpr, name, boundary string) {
	r.write("(")
	r.call(s, e, name, r.guard(s, boundary))
	r.write(" != 0)")
}

func (r *renderer) flip(s *site, n ast.Node, convert, variant string) {
	r.write("(")
	r.operand(s, n, convert)
	r.write(" != " + r.on(s, variant) + ")")
}

func (r *renderer) operand(s *site, n ast.Node, convert string) {
	b, binary := n.(*ast.BinaryExpr)
	switch {
	case convert != "":
		r.write(convert + "(")
		r.node(s, n)
		r.write(")")
	case binary && b.Op.Precedence() <= token.EQL.Precedence() && !r.delimited(s, n):
		r.write("(")
		r.node(s, n)
		r.write(")")
	default:
		r.node(s, n)
	}
}

func (r *renderer) delimited(s *site, n ast.Node) bool {
	start, end := r.offset(n.Pos()), r.offset(n.End())
	for _, o := range r.sites[s.order+1:] {
		if o.start > start {
			return false
		}
		if o.start == start && o.end == end && !o.dropped && !o.fallback && (o.rank == expressionRank || o.unit != nil && len(r.live(o.unit)) > 0) {
			return true
		}
	}
	return false
}

func (r *renderer) logical(s *site, e *ast.BinaryExpr, convert, variant string) {
	on := r.on(s, variant)
	r.write("(((")
	r.operand(s, e.X, convert)
	r.write(" != " + on + ") ")
	r.operator(e, e.Op.String())
	r.write("(")
	r.operand(s, e.Y, convert)
	r.write(" != " + on + ")) != " + on + ")")
}

func (r *renderer) minus(s *site, e *ast.UnaryExpr, variant string) {
	from := r.b.Len()
	r.write(r.e.prefix + "Neg(")
	r.converted(s, s.convert, e)
	r.write(", " + r.guard(s, variant) + ")")
	s.calls = append(s.calls, span{from, r.b.Len()})
}

func (r *renderer) boolean(s *site, id *ast.Ident, variant string) {
	r.write("(" + r.on(s, variant) + " != " + id.Name + ")")
}

func (r *renderer) condition(s *site, cond ast.Expr, convert, negate, constantTrue, constantFalse string) {
	if r.has(s, constantTrue) {
		r.write(r.on(s, constantTrue) + " || ")
	}
	if r.has(s, constantFalse) {
		r.write("!" + r.on(s, constantFalse) + " && ")
	}
	r.flip(s, cond, convert, negate)
}

func (r *renderer) inHeader(inHeader bool, body func()) {
	if !inHeader {
		body()
		return
	}
	r.write("func() { ")
	body()
	r.write(" }()")
}

func (r *renderer) swap(s *site, stmt ast.Stmt, tokStart, tokEnd token.Pos, variant, replacement string, inHeader bool) {
	r.inHeader(inHeader, func() {
		r.write("if " + r.on(s, variant) + " { ")
		mark := r.b.Len()
		r.span(r.offset(stmt.Pos()), r.offset(tokStart), s.order)
		r.write(replacement)
		r.span(r.offset(tokEnd), r.offset(stmt.End()), s.order)
		r.write(" } else { ")
		r.directive(mark, stmt.Pos())
		r.node(s, stmt)
		r.write(" }")
	})
}

func (r *renderer) remove(s *site, stmt ast.Stmt, variant string, inHeader bool) {
	r.inHeader(inHeader, func() {
		r.write("if !" + r.on(s, variant) + " { ")
		r.node(s, stmt)
		r.write(" }")
	})
}

func (r *renderer) ret(s *site, stmt *ast.ReturnStmt, replacement string) {
	r.write("if " + r.on(s, "zero") + " { " + replacement + " }; ")
	r.node(s, stmt)
}

func (r *renderer) branch(s *site, stmt *ast.BranchStmt, tokEnd token.Pos, variant, replacement string) {
	r.write("if " + r.on(s, variant) + " { " + replacement)
	r.span(r.offset(tokEnd), r.offset(stmt.End()), s.order)
	r.write(" }; ")
	r.node(s, stmt)
}
