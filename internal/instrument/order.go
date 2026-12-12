package instrument

import (
	"go/ast"
	"go/token"
	"go/types"
)

type orderAnalysis struct {
	info    *types.Info
	pkg     *types.Package
	aliased map[*types.Var]bool
}

func newOrderAnalysis(info *types.Info, pkg *types.Package, file *ast.File) *orderAnalysis {
	a := &orderAnalysis{info: info, pkg: pkg, aliased: map[*types.Var]bool{}}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			a.markCaptured(n)
		case *ast.UnaryExpr:
			if n.Op == token.AND {
				a.markRoot(n.X)
			}
		case *ast.SliceExpr:
			if _, array := a.underlying(n.X).(*types.Array); array {
				a.markRoot(n.X)
			}
		case *ast.SelectorExpr:
			if a.takesAddress(n) {
				a.markRoot(n.X)
			}
		}
		return true
	})
	return a
}

func (a *orderAnalysis) underlying(x ast.Expr) types.Type {
	if t := a.info.TypeOf(x); t != nil {
		return t.Underlying()
	}
	return nil
}

func (a *orderAnalysis) markCaptured(lit *ast.FuncLit) {
	ast.Inspect(lit.Body, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			if v, ok := a.info.Uses[id].(*types.Var); ok && (v.Pos() < lit.Pos() || v.Pos() >= lit.End()) {
				a.aliased[v] = true
			}
		}
		return true
	})
}

func (a *orderAnalysis) takesAddress(n *ast.SelectorExpr) bool {
	sel, ok := a.info.Selections[n]
	if !ok || sel.Kind() == types.FieldVal {
		return false
	}
	signature, ok := sel.Obj().Type().(*types.Signature)
	if !ok || signature.Recv() == nil {
		return false
	}
	_, pointerReceiver := signature.Recv().Type().(*types.Pointer)
	_, pointerOperand := sel.Recv().Underlying().(*types.Pointer)
	return pointerReceiver && !pointerOperand
}

func (a *orderAnalysis) markRoot(x ast.Expr) {
	for {
		switch e := x.(type) {
		case *ast.ParenExpr:
			x = e.X
		case *ast.SelectorExpr:
			x = e.X
		case *ast.IndexExpr:
			x = e.X
		case *ast.Ident:
			if v, ok := a.info.Uses[e].(*types.Var); ok {
				a.aliased[v] = true
			}
			return
		default:
			return
		}
	}
}

func (a *orderAnalysis) constant(x ast.Expr) bool {
	t, ok := a.info.Types[x]
	return ok && t.Value != nil
}

func (a *orderAnalysis) value(x ast.Expr) bool {
	t, ok := a.info.Types[x]
	return ok && t.IsValue()
}

func (a *orderAnalysis) divisionMayPanic(n *ast.BinaryExpr) bool {
	return !a.constant(n.Y) && !everyTerm(a.info.TypeOf(n), func(b *types.Basic) bool {
		return b.Info()&(types.IsFloat|types.IsComplex) != 0
	})
}

func (a *orderAnalysis) signedCount(count ast.Expr) bool {
	if a.constant(count) {
		return false
	}
	b, ok := a.underlying(count).(*types.Basic)
	return !ok || b.Info()&types.IsUnsigned == 0
}

func comparisonPanics(t types.Type) bool {
	switch t := t.Underlying().(type) {
	case *types.Interface:
		return true
	case *types.Array:
		return comparisonPanics(t.Elem())
	case *types.Struct:
		for i := range t.NumFields() {
			if comparisonPanics(t.Field(i).Type()) {
				return true
			}
		}
	}
	return false
}

func (a *orderAnalysis) panics(n ast.Node) bool {
	switch n := n.(type) {
	case *ast.StarExpr:
		return a.value(n)
	case *ast.IndexExpr:
		if !a.value(n) {
			return false
		}
		switch x := a.underlying(n.X).(type) {
		case *types.Map:
			return comparisonPanics(x.Key())
		case *types.Signature:
			return false
		case *types.Array:
			return !a.constant(n.Index)
		}
		return true
	case *ast.SliceExpr:
		return true
	case *ast.TypeAssertExpr:
		return n.Type != nil
	case *ast.SelectorExpr:
		sel, ok := a.info.Selections[n]
		return ok && sel.Indirect()
	case *ast.BinaryExpr:
		if n.Op == token.QUO || n.Op == token.REM {
			return a.divisionMayPanic(n)
		}
		if n.Op == token.SHL || n.Op == token.SHR {
			return a.signedCount(n.Y)
		}
		if n.Op == token.EQL || n.Op == token.NEQ {
			x, y := a.info.TypeOf(n.X), a.info.TypeOf(n.Y)
			return x != nil && comparisonPanics(x) || y != nil && comparisonPanics(y)
		}
	case *ast.CallExpr:
		return a.conversionPanics(n)
	}
	return false
}

func (a *orderAnalysis) conversionPanics(c *ast.CallExpr) bool {
	t, ok := a.info.Types[c.Fun]
	if !ok || !t.IsType() || len(c.Args) != 1 {
		return false
	}
	if _, slice := a.underlying(c.Args[0]).(*types.Slice); !slice {
		return false
	}
	switch target := t.Type.Underlying().(type) {
	case *types.Array:
		return true
	case *types.Pointer:
		_, array := target.Elem().Underlying().(*types.Array)
		return array
	}
	return false
}

var pureBuiltins = map[string]bool{"len": true, "cap": true, "min": true, "max": true, "real": true, "imag": true, "complex": true, "new": true}

func (a *orderAnalysis) builtin(c *ast.CallExpr) string {
	if id, ok := ast.Unparen(c.Fun).(*ast.Ident); ok {
		if b, ok := a.info.Uses[id].(*types.Builtin); ok {
			return b.Name()
		}
	}
	return ""
}

func (a *orderAnalysis) ordered(n ast.Node) bool {
	switch n := n.(type) {
	case *ast.UnaryExpr:
		return n.Op == token.ARROW
	case *ast.CallExpr:
		if t, ok := a.info.Types[n.Fun]; ok && t.IsType() || a.constant(n) {
			return false
		}
		return !pureBuiltins[a.builtin(n)]
	}
	return false
}

func (a *orderAnalysis) reads(n ast.Node) bool {
	switch n := n.(type) {
	case *ast.Ident:
		v, ok := a.info.Uses[n].(*types.Var)
		return ok && !v.IsField() && (v.Pkg() != a.pkg || v.Parent() == a.pkg.Scope() || a.aliased[v])
	case *ast.StarExpr:
		return a.value(n)
	case *ast.SelectorExpr:
		sel, ok := a.info.Selections[n]
		return ok && sel.Indirect()
	case *ast.IndexExpr:
		if !a.value(n) {
			return false
		}
		switch a.underlying(n.X).(type) {
		case *types.Array, *types.Basic, *types.Signature:
			return false
		}
		return true
	case *ast.SliceExpr:
		switch a.underlying(n.X).(type) {
		case *types.Pointer, *types.Interface:
			return true
		}
	case *ast.CallExpr:
		if name := a.builtin(n); (name == "len" || name == "cap") && len(n.Args) == 1 {
			switch a.underlying(n.Args[0]).(type) {
			case *types.Map, *types.Chan, *types.Interface:
				return true
			}
		}
	}
	return false
}

type effects struct {
	reads, panics, ordered bool
}

func (a *orderAnalysis) effects(root ast.Node, skip, enclosing map[ast.Node]bool) effects {
	var e effects
	ast.Inspect(root, func(n ast.Node) bool {
		switch n.(type) {
		case nil, *ast.FuncLit:
			return false
		}
		if skip[n] {
			return false
		}
		if !enclosing[n] {
			e.reads = e.reads || a.reads(n)
			e.panics = e.panics || a.panics(n)
			e.ordered = e.ordered || a.ordered(n)
		}
		return true
	})
	return e
}

func (a *orderAnalysis) keepsOrder(unit, site ast.Node, ancestors []ast.Node, variantPanics bool) bool {
	inside := a.effects(site, nil, nil)
	panics := inside.panics || variantPanics
	if !inside.reads && !panics {
		return true
	}
	enclosing, skip := map[ast.Node]bool{}, map[ast.Node]bool{site: true}
	for i, n := range ancestors {
		enclosing[n] = true
		path := site
		if i+1 < len(ancestors) {
			path = ancestors[i+1]
		}
		if b, ok := n.(*ast.BinaryExpr); ok && (b.Op == token.LAND || b.Op == token.LOR) {
			for _, operand := range []ast.Expr{b.X, b.Y} {
				if operand != path {
					skip[operand] = true
				}
			}
		}
	}
	around := a.effects(unit, skip, enclosing)
	return !around.ordered && (!panics || !around.panics)
}
