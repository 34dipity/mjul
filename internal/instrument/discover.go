package instrument

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"go/version"
	"slices"
	"strings"

	"github.com/P4suta/mjul/internal/core/catalog"
	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/suppress"
)

type File struct {
	Path   string
	Source []byte
}

type Package struct {
	Module     string
	ImportPath string
	GoVersion  string
	Files      []File
	Importer   types.Importer
	Cgo        *types.Package

	TestFiles      []File
	DirectoryFiles []string
	Embedded       []string
}

type SkipReason int

const (
	GeneratedFile SkipReason = iota + 1
	OldLanguageVersion
	ConstantExpression
	DivisionByConstantZero
	RemovesLastUse
	UnspellableZero
	AlreadyZero
	NoLoop
	NoEffect
	EndsFunction
	DuplicateKey
	BreaksTerminatingLoop
	UnspellableType
	RedeclaredPredeclared
	RecoverInFunctionLiteral
	UnkeepableOrder
	EmbeddedFile
)

const genericsVersion = "go1.21"

func SkipReasons() []SkipReason {
	return []SkipReason{
		GeneratedFile, OldLanguageVersion, ConstantExpression, DivisionByConstantZero, RemovesLastUse,
		UnspellableZero, AlreadyZero, NoLoop, NoEffect, EndsFunction, DuplicateKey, BreaksTerminatingLoop,
		UnspellableType, RedeclaredPredeclared, RecoverInFunctionLiteral, UnkeepableOrder, EmbeddedFile,
	}
}

func (r SkipReason) String() string {
	switch r {
	case GeneratedFile:
		return "generated file"
	case EmbeddedFile:
		return "Go source also embedded as data"
	case OldLanguageVersion:
		return "language version before " + genericsVersion
	case ConstantExpression:
		return "constant expression"
	case DivisionByConstantZero:
		return "division by a constant zero"
	case RemovesLastUse:
		return "removes the last use of a variable or import"
	case UnspellableZero:
		return "has a zero value that the return can't spell"
	case AlreadyZero:
		return "already returns zero values"
	case NoLoop:
		return "has no loop to continue"
	case NoEffect:
		return "deletes a statement without an effect"
	case EndsFunction:
		return "deletes the statement that ends a function with results"
	case DuplicateKey:
		return "duplicates a constant map key"
	case BreaksTerminatingLoop:
		return "breaks the loop that ends a function with results"
	case UnspellableType:
		return "needs a type that the schema can't spell at its site"
	case RedeclaredPredeclared:
		return "is in a package that redeclares a predeclared identifier that the guard needs"
	case RecoverInFunctionLiteral:
		return "calls recover where the guard wraps the code in a function literal, which would stop it"
	case UnkeepableOrder:
		return "would move an operand past a call or a panic where nothing around it can switch as a whole"
	}
	return fmt.Sprintf("SkipReason(%d)", int(r))
}

type Skip struct {
	File       string
	Start, End identity.Position
	Operator   catalog.Operator
	Variant    string
	Reason     SkipReason
}

type Candidate struct {
	sourceHash [sha256.Size]byte
	key        identity.Key
	operator   catalog.Operator
	variant    int
	file       int
	start      int
}

func (c Candidate) Key() identity.Key {
	return c.key
}

type Discovery struct {
	Candidates []Candidate
	Skips      []Skip
	Rules      []suppress.Rule
}

type TypeError struct {
	Errors []error
}

func (e *TypeError) Error() string {
	return fmt.Sprintf("the package doesn't type-check: %v", errors.Join(e.Errors...))
}

type checked struct {
	fset   *token.FileSet
	files  []*ast.File
	info   *types.Info
	pkg    *types.Package
	errors []error
}

func check(p Package, sources []File) (*checked, error) {
	c := &checked{
		fset: token.NewFileSet(),
		info: &types.Info{
			Types:        map[ast.Expr]types.TypeAndValue{},
			Defs:         map[*ast.Ident]types.Object{},
			Uses:         map[*ast.Ident]types.Object{},
			Implicits:    map[ast.Node]types.Object{},
			Selections:   map[*ast.SelectorExpr]*types.Selection{},
			Scopes:       map[ast.Node]*types.Scope{},
			Instances:    map[*ast.Ident]types.Instance{},
			FileVersions: map[*ast.File]string{},
		},
	}
	for _, f := range sources {
		parsed, err := parser.ParseFile(c.fset, f.Path, f.Source, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		c.files = append(c.files, parsed)
	}
	if p.Cgo != nil {
		defer c.bindCgo(p.Cgo)()
	}
	config := types.Config{Importer: p.Importer, GoVersion: p.GoVersion, Error: func(err error) { c.errors = append(c.errors, err) }}
	c.pkg, _ = config.Check(p.ImportPath, c.fset, c.files, c.info)
	return c, nil
}

func Discover(p Package, selection catalog.Selection) (Discovery, error) {
	c, err := check(p, p.Files)
	if err != nil {
		return Discovery{}, err
	}
	if len(c.errors) > 0 {
		return Discovery{}, &TypeError{Errors: c.errors}
	}
	fset, files, info := c.fset, c.files, c.info
	var d Discovery
	var directiveErrors []error
	for i, f := range files {
		w := walker{
			pkg:        p,
			fset:       fset,
			info:       info,
			typed:      c.pkg,
			selection:  selection,
			fileIndex:  i,
			sourceHash: sha256.Sum256(p.Files[i].Source),
			file:       p.Files[i],
			ast:        f,
			discovery:  &d,
		}
		if err := w.walkFile(); err != nil {
			return Discovery{}, err
		}
		directiveErrors = append(directiveErrors, w.directiveErrors...)
	}
	if len(directiveErrors) > 0 {
		return Discovery{}, errors.Join(directiveErrors...)
	}
	slices.SortStableFunc(d.Candidates, func(a, b Candidate) int {
		return cmp.Or(cmp.Compare(a.file, b.file), cmp.Compare(a.start, b.start), cmp.Compare(a.operator, b.operator), cmp.Compare(a.variant, b.variant))
	})
	return d, nil
}

type walker struct {
	pkg        Package
	fset       *token.FileSet
	info       *types.Info
	typed      *types.Package
	selection  catalog.Selection
	fileIndex  int
	sourceHash [sha256.Size]byte
	file       File
	ast        *ast.File
	discovery  *Discovery
	stack      []ast.Node
	reads      []read
	readTotal  map[types.Object]int
	tails      map[ast.Stmt]bool
	skips      []sortedSkip
	err        error

	directiveErrors []error
}

type read struct {
	pos token.Pos
	obj types.Object
}

type sortedSkip struct {
	skip  Skip
	start int
	index int
}

func (w *walker) walkFile() error {
	if slices.Contains(w.pkg.Embedded, w.file.Path) {
		w.discovery.Skips = append(w.discovery.Skips, w.fileSkip(EmbeddedFile))
		return nil
	}
	if ast.IsGenerated(w.ast) {
		w.discovery.Skips = append(w.discovery.Skips, w.fileSkip(GeneratedFile))
		return nil
	}
	if v := w.info.FileVersions[w.ast]; v != "" && version.Compare(v, genericsVersion) < 0 {
		w.discovery.Skips = append(w.discovery.Skips, w.fileSkip(OldLanguageVersion))
		return nil
	}
	w.indexUses()
	ast.Inspect(w.ast, func(n ast.Node) bool {
		if n == nil {
			w.stack = w.stack[:len(w.stack)-1]
			return false
		}
		w.stack = append(w.stack, n)
		w.visit(n)
		return w.err == nil
	})
	w.directiveErrors = w.directives()
	slices.SortStableFunc(w.skips, func(a, b sortedSkip) int {
		return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(a.skip.Operator, b.skip.Operator), cmp.Compare(a.index, b.index))
	})
	for _, s := range w.skips {
		w.discovery.Skips = append(w.discovery.Skips, s.skip)
	}
	return w.err
}

func (w *walker) fileSkip(r SkipReason) Skip {
	first := identity.Position{Line: 1, Column: 1}
	return Skip{File: w.file.Path, Start: first, End: first, Reason: r}
}

func (w *walker) position(pos token.Pos) identity.Position {
	p := w.fset.PositionFor(pos, false)
	return identity.Position{Line: p.Line, Column: p.Column}
}

func (w *walker) offset(pos token.Pos) int {
	return w.fset.PositionFor(pos, false).Offset
}

func (w *walker) text(start, end token.Pos) string {
	return string(w.file.Source[w.offset(start):w.offset(end)])
}

func variantIndex(o catalog.Operator, name string) int {
	return slices.IndexFunc(o.Variants(), func(v catalog.Variant) bool { return v.Name == name })
}

func (w *walker) add(o catalog.Operator, variant string, start, end token.Pos, replacement string) {
	if !w.selection.Has(o) || w.err != nil {
		return
	}
	original := w.text(start, end)
	if original == replacement {
		return
	}
	replacement = w.separated(start, end, replacement)
	if w.unevaluated() {
		w.skip(o, "", start, end, ConstantExpression)
		return
	}
	key, err := identity.NewKey(identity.Fields{
		Module:      w.pkg.Module,
		File:        w.file.Path,
		Start:       w.position(start),
		End:         w.position(end),
		Operator:    o.String(),
		Variant:     variant,
		Original:    original,
		Replacement: replacement,
	})
	if err != nil {
		w.err = err
		return
	}
	w.discovery.Candidates = append(w.discovery.Candidates, Candidate{
		sourceHash: w.sourceHash,
		key:        key, operator: o, variant: variantIndex(o, variant), file: w.fileIndex, start: w.offset(start),
	})
}

func (w *walker) separated(start, end token.Pos, replacement string) string {
	src := w.file.Source
	before, after := w.offset(start), w.offset(end)
	if replacement == "" {
		if before > 0 && after < len(src) && joins(src[before-1], src[after]) {
			return " "
		}
		return ""
	}
	if before > 0 && joins(src[before-1], replacement[0]) {
		replacement = " " + replacement
	}
	if after < len(src) && joins(replacement[len(replacement)-1], src[after]) {
		replacement += " "
	}
	return replacement
}

var operatorPrefixes = []string{
	"+=", "++", "-=", "--", "*=", "/=", "//", "/*", "%=", "&=", "&&", "&^",
	"|=", "||", "^=", "<<", "<=", "<-", ">>", ">=", "==", "!=", ":=", "..",
}

func joins(left, right byte) bool {
	return identifierByte(left) && identifierByte(right) || slices.Contains(operatorPrefixes, string([]byte{left, right}))
}

func (w *walker) unevaluated() bool {
	for _, n := range w.stack[:len(w.stack)-1] {
		call, ok := n.(*ast.CallExpr)
		if !ok || !w.constant(call) {
			continue
		}
		var name *ast.Ident
		switch f := ast.Unparen(call.Fun).(type) {
		case *ast.Ident:
			name = f
		case *ast.SelectorExpr:
			name = f.Sel
		}
		if _, builtin := w.info.Uses[name].(*types.Builtin); name != nil && builtin {
			return true
		}
	}
	return false
}

func (w *walker) skip(o catalog.Operator, variant string, start, end token.Pos, r SkipReason) {
	if !w.selection.Has(o) {
		return
	}
	w.skips = append(w.skips, sortedSkip{
		skip:  Skip{File: w.file.Path, Start: w.position(start), End: w.position(end), Operator: o, Variant: variant, Reason: r},
		start: w.offset(start),
		index: variantIndex(o, variant),
	})
}

func (w *walker) visit(n ast.Node) {
	switch n := n.(type) {
	case *ast.BinaryExpr:
		if w.info.Types[n].IsValue() {
			w.binary(n)
		}
	case *ast.UnaryExpr:
		if w.info.Types[n].IsValue() {
			w.unary(n)
		}
	case *ast.Ident:
		w.boolean(n)
	case *ast.IfStmt:
		w.condition(n.Cond, "negate-if", []string{"if-true", "if-false"})
	case *ast.ForStmt:
		if n.Cond != nil {
			w.condition(n.Cond, "negate-for", []string{"for-false"})
		}
	case *ast.IncDecStmt:
		variant := map[token.Token]string{token.INC: "incr-to-decr", token.DEC: "decr-to-incr"}[n.Tok]
		replacement := map[token.Token]string{token.INC: "--", token.DEC: "++"}[n.Tok]
		w.add(catalog.Increment, variant, n.TokPos, n.TokPos+2, replacement)
	case *ast.AssignStmt:
		w.assign(n)
	case *ast.ExprStmt:
		w.call(n)
	case *ast.ReturnStmt:
		w.ret(n)
	case *ast.BranchStmt:
		w.branch(n)
	}
}

type binaryOperator struct {
	operator    catalog.Operator
	variant     string
	replacement string
	applies     func(types.Type) bool
}

var binaryOperators = map[token.Token][]binaryOperator{
	token.ADD:     {{catalog.Arithmetic, "add-to-sub", "-", numeric}},
	token.SUB:     {{catalog.Arithmetic, "sub-to-add", "+", numeric}},
	token.MUL:     {{catalog.Arithmetic, "mul-to-div", "/", numeric}},
	token.QUO:     {{catalog.Arithmetic, "div-to-mul", "*", numeric}},
	token.REM:     {{catalog.Arithmetic, "rem-to-mul", "*", integer}},
	token.LSS:     {{catalog.Boundary, "lt-to-le", "<=", ordered}},
	token.LEQ:     {{catalog.Boundary, "le-to-lt", "<", ordered}},
	token.GTR:     {{catalog.Boundary, "gt-to-ge", ">=", ordered}},
	token.GEQ:     {{catalog.Boundary, "ge-to-gt", ">", ordered}},
	token.EQL:     {{catalog.NegateComparison, "eq-to-ne", "!=", anyType}},
	token.NEQ:     {{catalog.NegateComparison, "ne-to-eq", "==", anyType}},
	token.LAND:    {{catalog.Logical, "and-to-or", "||", anyType}},
	token.LOR:     {{catalog.Logical, "or-to-and", "&&", anyType}},
	token.AND:     {{catalog.Bitwise, "and-to-or", "|", integer}},
	token.OR:      {{catalog.Bitwise, "or-to-and", "&", integer}},
	token.XOR:     {{catalog.Bitwise, "xor-to-and", "&", integer}},
	token.AND_NOT: {{catalog.Bitwise, "and-not-to-and", "&", integer}},
	token.SHL:     {{catalog.Bitwise, "shl-to-shr", ">>", integer}},
	token.SHR:     {{catalog.Bitwise, "shr-to-shl", "<<", integer}},
}

func (w *walker) operandType(e *ast.BinaryExpr) types.Type {
	x := w.info.Types[e.X].Type
	if b, ok := x.(*types.Basic); ok && b.Info()&types.IsUntyped != 0 {
		return w.info.Types[e.Y].Type
	}
	return x
}

func (w *walker) constant(e ast.Expr) bool {
	return w.info.Types[e].Value != nil
}

func (w *walker) binary(e *ast.BinaryExpr) {
	operand := w.operandType(e)
	opEnd := e.OpPos + token.Pos(len(e.Op.String()))
	for _, b := range binaryOperators[e.Op] {
		if !b.applies(operand) {
			continue
		}
		switch {
		case w.constant(e):
			w.skip(b.operator, "", e.Pos(), e.End(), ConstantExpression)
		case b.variant == "mul-to-div" && integer(operand) && w.zero(e.Y):
			w.skip(b.operator, b.variant, e.OpPos, opEnd, DivisionByConstantZero)
		default:
			start, end, replacement := operatorPatch(e, w.stack[len(w.stack)-2], b.replacement, w.text)
			w.add(b.operator, b.variant, start, end, replacement)
		}
	}
	if ordered(operand) && slices.Contains([]token.Token{token.LSS, token.LEQ, token.GTR, token.GEQ}, e.Op) {
		if w.constant(e) {
			w.skip(catalog.NegateComparison, "", e.Pos(), e.End(), ConstantExpression)
			return
		}
		w.add(catalog.NegateComparison, "negate-order", e.Pos(), e.End(), "!("+w.text(e.Pos(), e.End())+")")
	}
}

func precedence(operator string) int {
	for t := range token.TILDE + 1 {
		if t.IsOperator() && t.String() == operator {
			return t.Precedence()
		}
	}
	return token.LowestPrec
}

func operatorPatch(e *ast.BinaryExpr, parent ast.Node, replacement string, text func(start, end token.Pos) string) (token.Pos, token.Pos, string) {
	opEnd := e.OpPos + token.Pos(len(e.Op.String()))
	p := precedence(replacement)
	if p == e.Op.Precedence() {
		return e.OpPos, opEnd, replacement
	}
	x, xBinary := e.X.(*ast.BinaryExpr)
	y, yBinary := e.Y.(*ast.BinaryExpr)
	wrapX, wrapY := xBinary && x.Op.Precedence() < p, yBinary && y.Op.Precedence() <= p
	wrapAll := false
	if b, ok := parent.(*ast.BinaryExpr); ok {
		wrapAll = b.Y == e && p <= b.Op.Precedence() || b.X == e && p < b.Op.Precedence()
	}
	if !wrapX && !wrapY && !wrapAll {
		return e.OpPos, opEnd, replacement
	}
	operand := func(x ast.Expr, wrap bool) string {
		if wrap {
			return "(" + text(x.Pos(), x.End()) + ")"
		}
		return text(x.Pos(), x.End())
	}
	start, end := e.OpPos, opEnd
	var b strings.Builder
	if wrapAll || wrapX {
		start = e.Pos()
		b.WriteString(operand(e.X, wrapX) + text(e.X.End(), e.OpPos))
	}
	b.WriteString(replacement)
	if wrapAll || wrapY {
		end = e.End()
		b.WriteString(text(opEnd, e.Y.Pos()) + operand(e.Y, wrapY))
	}
	if wrapAll {
		return start, end, "(" + b.String() + ")"
	}
	return start, end, b.String()
}

func (w *walker) zero(e ast.Expr) bool {
	v := w.info.Types[e].Value
	return v != nil && isZeroConstant(v)
}

func isZeroConstant(v constant.Value) bool {
	switch v.Kind() {
	case constant.Bool:
		return !constant.BoolVal(v)
	case constant.String:
		return constant.StringVal(v) == ""
	case constant.Int, constant.Float, constant.Complex:
		return constant.Sign(v) == 0
	case constant.Unknown:
		return false
	}
	return false
}

var unaryOperators = map[token.Token]struct {
	operator catalog.Operator
	variant  string
}{
	token.NOT: {catalog.NegateCondition, "remove-not"},
	token.SUB: {catalog.InvertNegative, "remove-minus"},
}

func (w *walker) unary(e *ast.UnaryExpr) {
	u, ok := unaryOperators[e.Op]
	if !ok {
		return
	}
	if w.constant(e) {
		w.skip(u.operator, "", e.Pos(), e.End(), ConstantExpression)
		return
	}
	w.add(u.operator, u.variant, e.OpPos, e.OpPos+1, "")
}

func (w *walker) boolean(id *ast.Ident) {
	obj := w.info.Uses[id]
	if obj == nil || (obj != types.Universe.Lookup("true") && obj != types.Universe.Lookup("false")) {
		return
	}
	if w.inConstantContext() {
		w.skip(catalog.Boolean, "", id.Pos(), id.End(), ConstantExpression)
		return
	}
	opposite := "true"
	if id.Name == "true" {
		opposite = "false"
	}
	replacement := w.booleanLiteral(opposite, id.Pos())
	if w.duplicatesMapKey(id, replacement) {
		w.skip(catalog.Boolean, "", id.Pos(), id.End(), DuplicateKey)
		return
	}
	w.add(catalog.Boolean, id.Name+"-to-"+opposite, id.Pos(), id.End(), replacement)
}

func (w *walker) booleanLiteral(name string, at token.Pos) string {
	if w.universal(name, at) {
		return name
	}
	if name == "true" {
		return "(0 == 0)"
	}
	return "(0 != 0)"
}

func (w *walker) inConstantContext() bool {
	for i := len(w.stack) - 2; i >= 0; i-- {
		child := w.stack[i+1]
		switch parent := w.stack[i].(type) {
		case *ast.GenDecl:
			if parent.Tok == token.CONST {
				return true
			}
		case *ast.ArrayType:
			if parent.Len != nil && parent.Len == child {
				return true
			}
		case *ast.KeyValueExpr:
			if parent.Key == child && i > 0 {
				if lit, ok := w.stack[i-1].(*ast.CompositeLit); ok && w.indexed(lit) {
					return true
				}
			}
		}
	}
	return false
}

func (w *walker) duplicatesMapKey(id *ast.Ident, replacement string) bool {
	for i := len(w.stack) - 2; i > 0; i-- {
		pair, ok := w.stack[i].(*ast.KeyValueExpr)
		if !ok || pair.Key != w.stack[i+1] {
			continue
		}
		lit, ok := w.stack[i-1].(*ast.CompositeLit)
		if !ok || len(lit.Elts) < 2 || w.info.Types[pair.Key].Value == nil {
			return false
		}
		m, ok := w.info.TypeOf(lit).Underlying().(*types.Map)
		if !ok {
			return false
		}
		expr := w.text(pair.Key.Pos(), id.Pos()) + replacement + w.text(id.End(), pair.Key.End())
		changed, err := types.Eval(w.fset, w.typed, pair.Key.Pos(), expr)
		if err != nil || changed.Value == nil || changed.Value.Kind() != constant.Bool {
			return false
		}
		_, param := types.Unalias(m.Key()).(*types.TypeParam)
		dynamic := types.IsInterface(m.Key()) && !param
		for _, element := range lit.Elts {
			other, ok := element.(*ast.KeyValueExpr)
			if !ok || other == pair {
				continue
			}
			v := w.info.Types[other.Key]
			if v.Value != nil && v.Value.Kind() == constant.Bool && constant.BoolVal(v.Value) == constant.BoolVal(changed.Value) &&
				(!dynamic || types.Identical(types.Default(v.Type), types.Default(changed.Type))) {
				return true
			}
		}
		return false
	}
	return false
}

func (w *walker) indexed(lit *ast.CompositeLit) bool {
	switch w.info.Types[lit].Type.Underlying().(type) {
	case *types.Array, *types.Slice:
		return true
	}
	return false
}

func (w *walker) condition(cond ast.Expr, negate string, constants []string) {
	w.add(catalog.NegateCondition, negate, cond.Pos(), cond.End(), "!("+w.text(cond.Pos(), cond.End())+")")
	removes := w.removesLastUse(cond.Pos(), cond.End())
	for _, variant := range constants {
		replacement := strings.TrimPrefix(strings.TrimPrefix(variant, "if-"), "for-")
		if removes {
			w.skip(catalog.BranchConstant, variant, cond.Pos(), cond.End(), RemovesLastUse)
			continue
		}
		w.add(catalog.BranchConstant, variant, cond.Pos(), cond.End(), w.booleanLiteral(replacement, cond.Pos()))
	}
}

var assignOperators = map[token.Token]struct {
	variant, replacement string
	applies              func(types.Type) bool
}{
	token.ADD_ASSIGN: {"add-to-sub", "-=", numeric},
	token.SUB_ASSIGN: {"sub-to-add", "+=", numeric},
	token.MUL_ASSIGN: {"mul-to-div", "/=", numeric},
	token.QUO_ASSIGN: {"div-to-mul", "*=", numeric},
	token.REM_ASSIGN: {"rem-to-mul", "*=", integer},
}

func (w *walker) assign(s *ast.AssignStmt) {
	target := w.info.Types[s.Lhs[0]].Type
	if a, ok := assignOperators[s.Tok]; ok && a.applies(target) {
		end := s.TokPos + token.Pos(len(s.Tok.String()))
		if a.variant == "mul-to-div" && integer(target) && w.zero(s.Rhs[0]) {
			w.skip(catalog.Assignment, a.variant, s.TokPos, end, DivisionByConstantZero)
		} else {
			w.add(catalog.Assignment, a.variant, s.TokPos, end, a.replacement)
		}
	}
	if s.Tok != token.ASSIGN {
		return
	}
	if clause, ok := w.stack[len(w.stack)-2].(*ast.CommClause); ok && clause.Comm == s {
		return
	}
	switch {
	case w.withoutEffect(s):
		w.skip(catalog.StatementDeletion, "delete-assignment", s.Pos(), s.End(), NoEffect)
	case w.removesLastUse(s.Pos(), s.End()):
		w.skip(catalog.StatementDeletion, "delete-assignment", s.Pos(), s.End(), RemovesLastUse)
	default:
		w.add(catalog.StatementDeletion, "delete-assignment", s.Pos(), s.End(), "")
	}
}

func (w *walker) withoutEffect(s *ast.AssignStmt) bool {
	for _, l := range s.Lhs {
		if id, ok := l.(*ast.Ident); !ok || id.Name != "_" {
			return false
		}
	}
	for _, r := range s.Rhs {
		switch r.(type) {
		case *ast.Ident, *ast.BasicLit:
		default:
			if !w.constant(r) {
				return false
			}
		}
	}
	return true
}

func (w *walker) call(s *ast.ExprStmt) {
	call, ok := s.X.(*ast.CallExpr)
	if !ok {
		return
	}
	if id, ok := ast.Unparen(call.Fun).(*ast.Ident); ok && w.info.Uses[id] == types.Universe.Lookup("panic") && w.endsFunction(s) {
		w.skip(catalog.CallDeletion, "delete", s.Pos(), s.End(), EndsFunction)
		return
	}
	if w.removesLastUse(s.Pos(), s.End()) {
		w.skip(catalog.CallDeletion, "delete", s.Pos(), s.End(), RemovesLastUse)
		return
	}
	w.add(catalog.CallDeletion, "delete", s.Pos(), s.End(), "")
}

func (w *walker) enclosingFunction() *ast.FuncType {
	for i := len(w.stack) - 1; i >= 0; i-- {
		switch f := w.stack[i].(type) {
		case *ast.FuncDecl:
			return f.Type
		case *ast.FuncLit:
			return f.Type
		}
	}
	return nil
}

func (w *walker) enclosingBody() *ast.BlockStmt {
	for i := len(w.stack) - 1; i >= 0; i-- {
		switch f := w.stack[i].(type) {
		case *ast.FuncDecl:
			return f.Body
		case *ast.FuncLit:
			return f.Body
		}
	}
	return nil
}

func (w *walker) endsFunction(s ast.Stmt) bool {
	f := w.enclosingFunction()
	if f == nil || f.Results == nil || len(f.Results.List) == 0 {
		return false
	}
	if w.tails == nil {
		w.tails = map[ast.Stmt]bool{}
	}
	markTails(w.enclosingBody(), w.tails)
	return w.tails[s]
}

func markTails(s ast.Stmt, tails map[ast.Stmt]bool) {
	if s == nil {
		return
	}
	tails[s] = true
	last := func(list []ast.Stmt) {
		for i := len(list) - 1; i >= 0; i-- {
			if _, empty := list[i].(*ast.EmptyStmt); !empty {
				markTails(list[i], tails)
				return
			}
		}
	}
	switch s := s.(type) {
	case *ast.BlockStmt:
		last(s.List)
	case *ast.IfStmt:
		markTails(s.Body, tails)
		markTails(s.Else, tails)
	case *ast.LabeledStmt:
		markTails(s.Stmt, tails)
	case *ast.SwitchStmt:
		for _, c := range s.Body.List {
			last(clauseBody(c))
		}
	case *ast.TypeSwitchStmt:
		for _, c := range s.Body.List {
			last(clauseBody(c))
		}
	case *ast.SelectStmt:
		for _, c := range s.Body.List {
			last(clauseBody(c))
		}
	}
}

func clauseBody(c ast.Stmt) []ast.Stmt {
	switch c := c.(type) {
	case *ast.CaseClause:
		return c.Body
	case *ast.CommClause:
		return c.Body
	}
	return nil
}

func (w *walker) ret(s *ast.ReturnStmt) {
	f := w.enclosingFunction()
	if f == nil || f.Results == nil || len(f.Results.List) == 0 || !w.selection.Has(catalog.ReturnZero) {
		return
	}
	if len(s.Results) > 0 && w.allZero(s.Results) {
		w.skip(catalog.ReturnZero, "", s.Pos(), s.End(), AlreadyZero)
		return
	}
	if len(s.Results) > 0 && w.removesLastUse(s.Results[0].Pos(), s.Results[len(s.Results)-1].End()) {
		w.skip(catalog.ReturnZero, "", s.Pos(), s.End(), RemovesLastUse)
		return
	}
	var zeros []string
	for _, field := range f.Results.List {
		zero, ok := w.zeroValue(field.Type, s.Pos())
		if !ok {
			w.skip(catalog.ReturnZero, "", s.Pos(), s.End(), UnspellableZero)
			return
		}
		for range max(len(field.Names), 1) {
			zeros = append(zeros, zero)
		}
	}
	w.add(catalog.ReturnZero, "zero", s.Pos(), s.End(), "return "+strings.Join(zeros, ", "))
}

func (w *walker) allZero(results []ast.Expr) bool {
	if len(results) == 1 {
		if _, multiple := w.info.Types[results[0]].Type.(*types.Tuple); multiple {
			return false
		}
	}
	for _, r := range results {
		tv := w.info.Types[r]
		switch {
		case tv.IsNil():
		case tv.Value != nil && isZeroConstant(tv.Value):
		case w.emptyValueLiteral(r):
		default:
			return false
		}
	}
	return true
}

func (w *walker) emptyValueLiteral(e ast.Expr) bool {
	lit, ok := ast.Unparen(e).(*ast.CompositeLit)
	if !ok || len(lit.Elts) > 0 {
		return false
	}
	switch w.info.Types[lit].Type.Underlying().(type) {
	case *types.Struct, *types.Array:
		return true
	}
	return false
}

func (w *walker) resolves(name string, at token.Pos, want types.Object) bool {
	scope := w.typed.Scope().Innermost(at)
	if scope == nil {
		return false
	}
	_, got := scope.LookupParent(name, at)
	return got == want
}

func (w *walker) spellable(expr ast.Expr, at token.Pos) bool {
	ok := true
	ast.Inspect(expr, func(n ast.Node) bool {
		if !ok {
			return false
		}
		switch n := n.(type) {
		case *ast.SelectorExpr:
			ok = w.spellable(n.X, at)
			return false
		case *ast.Ident:
			if obj := w.info.Uses[n]; obj != nil && !w.resolves(n.Name, at, obj) {
				ok = false
			}
		}
		return ok
	})
	return ok
}

func (w *walker) universal(name string, at token.Pos) bool {
	return w.resolves(name, at, types.Universe.Lookup(name))
}

func (w *walker) zeroValue(expr ast.Expr, at token.Pos) (string, bool) {
	expr = ast.Unparen(expr)
	t := w.info.Types[expr].Type
	text := w.text(expr.Pos(), expr.End())
	if _, ok := t.(*types.TypeParam); ok {
		return "*new(" + text + ")", w.spellable(expr, at) && w.universal("new", at)
	}
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch {
		case u.Info()&types.IsNumeric != 0:
			return "0", true
		case u.Info()&types.IsString != 0:
			return `""`, true
		case u.Info()&types.IsBoolean != 0:
			return "false", w.universal("false", at)
		}
		return "nil", w.universal("nil", at)
	case *types.Struct, *types.Array:
		return text + "{}", w.spellable(expr, at)
	}
	return "nil", w.universal("nil", at)
}

func (w *walker) branch(s *ast.BranchStmt) {
	if s.Tok == token.CONTINUE {
		end := s.TokPos + token.Pos(len("continue"))
		if w.endsWithLoop(s) {
			w.skip(catalog.LoopControl, "continue-to-break", s.TokPos, end, BreaksTerminatingLoop)
			return
		}
		w.add(catalog.LoopControl, "continue-to-break", s.TokPos, end, "break")
		return
	}
	if s.Tok != token.BREAK {
		return
	}
	end := s.TokPos + token.Pos(len("break"))
	if !w.continuable(s) {
		w.skip(catalog.LoopControl, "break-to-continue", s.TokPos, end, NoLoop)
		return
	}
	w.add(catalog.LoopControl, "break-to-continue", s.TokPos, end, "continue")
}

func (w *walker) continuable(s *ast.BranchStmt) bool {
	for i := len(w.stack) - 2; i >= 0; i-- {
		switch n := w.stack[i].(type) {
		case *ast.FuncLit, *ast.FuncDecl:
			return false
		case *ast.ForStmt, *ast.RangeStmt:
			if s.Label == nil {
				return true
			}
		case *ast.LabeledStmt:
			if s.Label != nil && n.Label.Name == s.Label.Name {
				switch n.Stmt.(type) {
				case *ast.ForStmt, *ast.RangeStmt:
					return true
				}
				return false
			}
		}
	}
	return false
}

func (w *walker) endsWithLoop(s *ast.BranchStmt) bool {
	label := ""
	if s.Label != nil {
		label = s.Label.Name
	}
	for i := len(w.stack) - 2; i >= 0; i-- {
		switch n := w.stack[i].(type) {
		case *ast.FuncLit, *ast.FuncDecl:
			return false
		case *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
			if label == "" {
				return false
			}
		case *ast.ForStmt:
			if label == "" {
				return w.endsFunction(n)
			}
		case *ast.LabeledStmt:
			if n.Label.Name == label {
				loop, ok := n.Stmt.(*ast.ForStmt)
				return ok && w.endsFunction(loop)
			}
		}
	}
	return false
}

func (w *walker) inFile(p token.Pos) bool {
	return w.ast.FileStart <= p && p <= w.ast.FileEnd
}

func (w *walker) indexUses() {
	excluded := map[*ast.Ident]bool{}
	markAssigned := func(exprs ...ast.Expr) {
		for _, e := range exprs {
			if id, ok := ast.Unparen(e).(*ast.Ident); ok {
				excluded[id] = true
			}
		}
	}
	params := map[types.Object]bool{}
	dots := map[*types.Package]types.Object{}
	ast.Inspect(w.ast, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if n.Tok == token.ASSIGN || n.Tok == token.DEFINE {
				markAssigned(n.Lhs...)
			}
		case *ast.RangeStmt:
			if n.Tok == token.ASSIGN {
				markAssigned(n.Key, n.Value)
			}
		case *ast.SelectorExpr:
			excluded[n.Sel] = true
		case *ast.ImportSpec:
			if name, ok := w.info.Defs[n.Name].(*types.PkgName); ok && n.Name.Name == "." {
				dots[name.Imported()] = name
			}
		case *ast.FuncType:
			for _, list := range []*ast.FieldList{n.TypeParams, n.Params, n.Results} {
				if list == nil {
					continue
				}
				for _, field := range list.List {
					for _, name := range field.Names {
						params[w.info.Defs[name]] = true
					}
				}
			}
		case *ast.FuncDecl:
			if n.Recv != nil {
				for _, field := range n.Recv.List {
					for _, name := range field.Names {
						params[w.info.Defs[name]] = true
					}
				}
			}
		}
		return true
	})
	locals := map[types.Object]bool{}
	for id, obj := range w.info.Defs {
		v, ok := obj.(*types.Var)
		if ok && !v.IsField() && !params[obj] && v.Parent() != nil && v.Parent() != w.typed.Scope() && w.inFile(id.Pos()) {
			locals[obj] = true
		}
	}
	for node, obj := range w.info.Implicits {
		if _, ok := node.(*ast.CaseClause); ok && w.inFile(node.Pos()) {
			locals[obj] = true
		}
	}
	w.reads = nil
	w.readTotal = map[types.Object]int{}
	for id, obj := range w.info.Uses {
		if !w.inFile(id.Pos()) || excluded[id] {
			continue
		}
		var owner types.Object
		_, imported := obj.(*types.PkgName)
		switch {
		case imported || locals[obj]:
			owner = obj
		case obj.Pkg() != nil && obj.Parent() == obj.Pkg().Scope():
			owner = dots[obj.Pkg()]
		}
		if owner == nil {
			continue
		}
		w.reads = append(w.reads, read{pos: id.Pos(), obj: owner})
		w.readTotal[owner]++
	}
	slices.SortFunc(w.reads, func(a, b read) int { return cmp.Compare(a.pos, b.pos) })
}

func (w *walker) removesLastUse(start, end token.Pos) bool {
	first, _ := slices.BinarySearchFunc(w.reads, start, func(r read, p token.Pos) int { return cmp.Compare(r.pos, p) })
	inside := map[types.Object]int{}
	for _, r := range w.reads[first:] {
		if r.pos >= end {
			break
		}
		if start <= r.obj.Pos() && r.obj.Pos() < end {
			continue
		}
		inside[r.obj]++
	}
	for obj, n := range inside {
		if n == w.readTotal[obj] {
			return true
		}
	}
	return false
}

func numeric(t types.Type) bool {
	return everyTerm(t, func(b *types.Basic) bool { return b.Info()&types.IsNumeric != 0 })
}

func integer(t types.Type) bool {
	return everyTerm(t, func(b *types.Basic) bool { return b.Info()&types.IsInteger != 0 })
}

func ordered(t types.Type) bool {
	return everyTerm(t, func(b *types.Basic) bool { return b.Info()&types.IsOrdered != 0 })
}

func anyType(types.Type) bool {
	return true
}

func everyTerm(t types.Type, holds func(*types.Basic) bool) bool {
	if t == nil {
		return false
	}
	if tp, ok := t.(*types.TypeParam); ok {
		iface, ok := tp.Constraint().Underlying().(*types.Interface)
		return ok && interfaceTerms(iface, holds)
	}
	b, ok := t.Underlying().(*types.Basic)
	return ok && holds(b)
}

func interfaceTerms(iface *types.Interface, holds func(*types.Basic) bool) bool {
	found := false
	for i := range iface.NumEmbeddeds() {
		switch e := iface.EmbeddedType(i).(type) {
		case *types.Union:
			for j := range e.Len() {
				if !everyTerm(e.Term(j).Type(), holds) {
					return false
				}
				found = true
			}
		default:
			if inner, ok := e.Underlying().(*types.Interface); ok {
				if !interfaceTerms(inner, holds) {
					return false
				}
				found = true
				continue
			}
			if !everyTerm(e, holds) {
				return false
			}
			found = true
		}
	}
	return found
}
