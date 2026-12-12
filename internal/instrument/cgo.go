package instrument

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"
)

const (
	cgoValue   = "Value_"
	cgoPair    = "WithErrno_"
	cgoPointer = "Pointer_"
)

func (c *checked) bindCgo(pkg *types.Package) func() {
	names := map[*ast.Ident]string{}
	for _, file := range c.files {
		if !slices.ContainsFunc(file.Imports, func(i *ast.ImportSpec) bool { return i.Path.Value == `"C"` }) {
			continue
		}
		ast.PreorderStack(file, nil, func(node ast.Node, stack []ast.Node) bool {
			s, ok := node.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := s.X.(*ast.Ident)
			if !ok || id.Name != "C" {
				return true
			}
			name := s.Sel.Name
			names[s.Sel] = name
			s.Sel.Name = cgoValue + name
			parent, outer := parentOutsideParens(stack)
			if call, ok := parent.(*ast.CallExpr); ok && ast.Unparen(call.Fun) == s {
				target, _ := parentOutsideParens(outer)
				if wantsErrno(target) {
					s.Sel.Name = cgoPair + name
				}
			} else if pkg.Scope().Lookup(cgoPointer+name) != nil {
				s.Sel.Name = cgoPointer + name
			}
			return false
		})
	}
	return func() {
		for id, name := range names {
			id.Name = name
		}
	}
}

func parentOutsideParens(stack []ast.Node) (ast.Node, []ast.Node) {
	for i, node := range slices.Backward(stack) {
		if _, paren := node.(*ast.ParenExpr); !paren {
			return node, stack[:i]
		}
	}
	return nil, nil
}

func wantsErrno(n ast.Node) bool {
	switch n := n.(type) {
	case *ast.AssignStmt:
		return len(n.Lhs) == 2 && len(n.Rhs) == 1
	case *ast.ValueSpec:
		return len(n.Names) == 2 && len(n.Values) == 1
	}
	return false
}

func CgoBindings(compiled *types.Package) *types.Package {
	pkg := types.NewPackage("C", "C")
	scope := compiled.Scope()
	for _, name := range scope.Names() {
		symbol, ok := strings.CutPrefix(name, "_C")
		if !ok {
			continue
		}
		kind, suffix, ok := strings.Cut(symbol, "_")
		if !ok {
			continue
		}
		obj := scope.Lookup(name)
		alias := cgoValue + suffix
		var binding types.Object
		switch kind {
		case "type":
			binding = types.NewTypeName(token.NoPos, pkg, alias, obj.Type())
		case "iconst", "fconst", "sconst":
			if value, ok := obj.(*types.Const); ok {
				binding = types.NewConst(token.NoPos, pkg, alias, value.Type(), value.Val())
			}
		case "var":
			if pointer, ok := obj.Type().(*types.Pointer); ok {
				binding = types.NewVar(token.NoPos, pkg, alias, pointer.Elem())
			}
		case "fpvar":
			binding = types.NewVar(token.NoPos, pkg, cgoPointer+strings.TrimPrefix(suffix, "fp_"), obj.Type())
		case "func", "2func", "macro":
			f, ok := obj.(*types.Func)
			if !ok {
				continue
			}
			if kind == "2func" {
				alias = cgoPair + suffix
			} else if suffix == "_CMalloc" {
				alias = cgoValue + "malloc"
			}
			if kind == "macro" && f.Signature().Results().Len() == 1 {
				binding = types.NewVar(token.NoPos, pkg, alias, f.Signature().Results().At(0).Type())
			} else {
				binding = types.NewFunc(token.NoPos, pkg, alias, f.Signature())
			}
		}
		if binding != nil {
			pkg.Scope().Insert(binding)
		}
	}
	pkg.MarkComplete()
	return pkg
}
