package instrument

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strconv"
	"strings"
)

type unitKind int

const (
	statementUnit unitKind = iota
	headerUnit
	assignmentUnit
	expressionUnit
	conditionUnit
)

type unit struct {
	kind     unitKind
	node     ast.Node
	from, to token.Pos
	results  []string
	convert  string
	members  []*site
}

type placement struct {
	site   *site
	reason SkipReason
}

type patchAt struct {
	start, end  int
	replacement string
}

func (l *locator) value(s *site, x ast.Expr, variantPanics bool) {
	if len(s.slots) == 0 || s.dropped {
		return
	}
	node, kind, at, reason := l.unitOf()
	if node != nil && l.order.keepsOrder(node, x, l.stack[at:len(l.stack)-1], variantPanics) {
		return
	}
	if reason == 0 {
		var u *site
		u, reason = l.unitFor(node, kind)
		if reason == 0 {
			s.fallback = true
			u.unit.members = append(u.unit.members, s)
			return
		}
	}
	l.e.drop(s, outcome{skipped: true, reason: reason})
}

func (l *locator) unitOf() (ast.Node, unitKind, int, SkipReason) {
	info := l.e.original.info
	for i := len(l.stack) - 1; i > 0; i-- {
		n, parent := l.stack[i], l.stack[i-1]
		switch p := parent.(type) {
		case *ast.IfStmt:
			if n == p.Cond {
				return n, conditionUnit, i, 0
			}
		case *ast.ForStmt:
			if n == p.Cond {
				return n, conditionUnit, i, 0
			}
		case *ast.SwitchStmt:
			if n == p.Tag {
				return n, expressionUnit, i, 0
			}
		case *ast.CaseClause:
			if slices.ContainsFunc(p.List, func(x ast.Expr) bool { return x == n }) {
				return n, expressionUnit, i, 0
			}
		case *ast.TypeAssertExpr:
			if p.Type == nil && n == p.X {
				return n, expressionUnit, i, 0
			}
		case *ast.RangeStmt:
			switch n {
			case p.X:
				if arrayLength(info.TypeOf(p.X)) {
					return n, expressionUnit, i, UnkeepableOrder
				}
				return n, expressionUnit, i, 0
			case p.Key, p.Value:
				return n, expressionUnit, i, UnkeepableOrder
			}
		case *ast.CommClause:
			if n == p.Comm {
				return n, statementUnit, i, UnkeepableOrder
			}
		}
		switch n := n.(type) {
		case *ast.ValueSpec:
			return n, assignmentUnit, i, 0
		case *ast.AssignStmt:
			if n.Tok == token.DEFINE {
				return n, assignmentUnit, i, 0
			}
			return n, statementKind(n, parent), i, 0
		case *ast.ExprStmt, *ast.IncDecStmt, *ast.SendStmt, *ast.ReturnStmt, *ast.GoStmt, *ast.DeferStmt:
			return n, statementKind(n, parent), i, 0
		}
	}
	return nil, statementUnit, 0, UnkeepableOrder
}

func statementKind(n, parent ast.Node) unitKind {
	if header(n, parent) {
		return headerUnit
	}
	return statementUnit
}

func arrayLength(t types.Type) bool {
	if t == nil {
		return false
	}
	if p, ok := t.Underlying().(*types.Pointer); ok {
		t = p.Elem()
	}
	_, array := t.Underlying().(*types.Array)
	return array
}

func (l *locator) unitFor(node ast.Node, kind unitKind) (*site, SkipReason) {
	if p, ok := l.units[node]; ok {
		return p.site, p.reason
	}
	s, reason := l.newUnit(node, kind)
	l.units[node] = placement{site: s, reason: reason}
	return s, reason
}

func (l *locator) newUnit(node ast.Node, kind unitKind) (*site, SkipReason) {
	u := &unit{kind: kind, node: node, from: node.Pos(), to: node.End()}
	switch kind {
	case statementUnit, conditionUnit:
	case headerUnit, assignmentUnit, expressionUnit:
		if l.callsRecover(node) {
			return nil, RecoverInFunctionLiteral
		}
	}
	x, isExpr := node.(ast.Expr)
	switch kind {
	case statementUnit, headerUnit:
	case conditionUnit:
		if !isExpr {
			return nil, UnspellableType
		}
		convert, ok := l.asBool(x)
		if !ok {
			return nil, UnspellableType
		}
		u.convert = convert
	case expressionUnit:
		if !isExpr {
			return nil, UnspellableType
		}
		spelled, ok := l.e.spell(defaulted(l.e.original.info.TypeOf(x)), l.file, node.Pos())
		if !ok {
			return nil, UnspellableType
		}
		u.results = []string{spelled}
	case assignmentUnit:
		rhs, typs, ok := l.assignment(node)
		if !ok {
			return nil, UnspellableType
		}
		u.from, u.to = rhs[0].Pos(), rhs[len(rhs)-1].End()
		for _, t := range typs {
			spelled, ok := l.e.spell(t, l.file, node.Pos())
			if !ok {
				return nil, UnspellableType
			}
			u.results = append(u.results, spelled)
		}
	}
	s := l.newSite(node.Pos(), node.End(), unitRank)
	s.unit = u
	s.form = (*renderer).unit
	l.sites = append(l.sites, s)
	return s, 0
}

func (l *locator) assignment(node ast.Node) ([]ast.Expr, []types.Type, bool) {
	info := l.e.original.info
	var names []*ast.Ident
	var rhs []ast.Expr
	var declared ast.Expr
	switch n := node.(type) {
	case *ast.AssignStmt:
		for _, x := range n.Lhs {
			id, ok := x.(*ast.Ident)
			if !ok {
				return nil, nil, false
			}
			names = append(names, id)
		}
		rhs = n.Rhs
	case *ast.ValueSpec:
		names, rhs, declared = n.Names, n.Values, n.Type
	}
	if len(rhs) == 0 {
		return nil, nil, false
	}
	var typs []types.Type
	for i, id := range names {
		var t types.Type
		switch {
		case id.Name != "_":
			if obj := info.ObjectOf(id); obj != nil {
				t = obj.Type()
			}
		case declared != nil:
			t = info.TypeOf(declared)
		case len(rhs) == len(names):
			t = defaulted(info.TypeOf(rhs[i]))
		default:
			if tuple, ok := info.TypeOf(rhs[0]).(*types.Tuple); ok && i < tuple.Len() {
				t = defaulted(tuple.At(i).Type())
			}
		}
		if t == nil {
			return nil, nil, false
		}
		typs = append(typs, t)
	}
	return rhs, typs, true
}

func (l *locator) asBool(x ast.Expr) (string, bool) {
	if b, ok := types.Unalias(l.e.original.info.TypeOf(x)).(*types.Basic); ok && (b.Kind() == types.Bool || b.Kind() == types.UntypedBool) {
		return "", true
	}
	return l.e.spell(types.Typ[types.Bool], l.file, x.Pos())
}

type mutation struct {
	site    *site
	variant string
}

func (r *renderer) live(u *unit) []mutation {
	var live []mutation
	for _, m := range u.members {
		if m.dropped {
			continue
		}
		variants := slices.Collect(maps.Keys(m.slots))
		slices.SortFunc(variants, func(a, b string) int { return cmp.Compare(m.slots[a], m.slots[b]) })
		for _, v := range variants {
			live = append(live, mutation{site: m, variant: v})
		}
	}
	return live
}

func (r *renderer) copy(m mutation, from, to int) {
	p := r.e.patches[m.site.slots[m.variant]]
	start := r.b.Len()
	r.b.Write(r.src[from:p.start])
	r.write(p.replacement)
	r.b.Write(r.src[p.end:to])
	m.site.copies = append(m.site.copies, span{start, r.b.Len()})
}

func (r *renderer) directive(mark int, at token.Pos) {
	if strings.Contains(r.b.String()[mark:], "\n") {
		p := r.e.original.fset.PositionFor(at, true)
		r.write(fmt.Sprintf("/*line :%d:%d*/", p.Line, max(p.Column, 1)))
	}
}

func (r *renderer) unit(s *site) {
	u := s.unit
	live := r.live(u)
	if len(live) == 0 {
		r.node(s, u.node)
		return
	}
	from, to := r.offset(u.from), r.offset(u.to)
	mark := r.b.Len()
	switch u.kind {
	case statementUnit, headerUnit:
		if u.kind == headerUnit {
			r.write("func() { ")
		}
		for _, m := range live {
			r.write("if " + r.on(m.site, m.variant) + " { ")
			r.directive(mark, u.from)
			r.copy(m, from, to)
			r.write(" } else ")
		}
		r.write("{ ")
		r.directive(mark, u.from)
		r.node(s, u.node)
		r.write(" }")
		if u.kind == headerUnit {
			r.write(" }()")
		}
	case conditionUnit:
		for _, m := range live {
			on := r.on(m.site, m.variant)
			r.write("(" + on + " && " + u.convert + "(")
			r.directive(mark, u.from)
			r.copy(m, from, to)
			r.write(") || !" + on + " && ")
		}
		r.write(u.convert + "(")
		r.directive(mark, u.from)
		r.node(s, u.node)
		r.write(")" + strings.Repeat(")", len(live)))
	case assignmentUnit:
		r.span(r.offset(u.node.Pos()), from, s.order)
		names, results := make([]string, len(u.results)), make([]string, len(u.results))
		for i, t := range u.results {
			names[i] = r.e.prefix + "R" + strconv.Itoa(i)
			results[i] = names[i] + " " + t
		}
		assign := strings.Join(names, ", ") + " = "
		r.write("func() (" + strings.Join(results, ", ") + ") { ")
		for _, m := range live {
			r.write("if " + r.on(m.site, m.variant) + " { " + assign)
			r.directive(mark, u.from)
			r.copy(m, from, to)
			r.write("; return }; ")
		}
		r.write(assign)
		r.directive(mark, u.from)
		r.span(from, to, s.order)
		r.write("; return }()")
		r.span(to, r.offset(u.node.End()), s.order)
	case expressionUnit:
		r.write("func() " + u.results[0] + " { ")
		for _, m := range live {
			r.write("if " + r.on(m.site, m.variant) + " { return ")
			r.directive(mark, u.from)
			r.copy(m, from, to)
			r.write(" }; ")
		}
		r.write("return ")
		r.directive(mark, u.from)
		r.node(s, u.node)
		r.write(" }()")
	}
}
