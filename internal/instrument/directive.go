package instrument

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/token"

	"github.com/P4suta/mjul/internal/core/suppress"
)

type DirectiveError struct {
	File string
	Line int
	Err  error
}

func (e *DirectiveError) Error() string {
	return fmt.Sprintf("%s:%d: %v", e.File, e.Line, e.Err)
}

func (e *DirectiveError) Unwrap() error {
	return e.Err
}

func (w *walker) directives() []error {
	var errs []error
	for _, group := range w.ast.Comments {
		for _, c := range group.List {
			line := w.position(c.Pos()).Line
			d, ok, err := suppress.ParseDirective(c.Text)
			if err != nil {
				errs = append(errs, &DirectiveError{File: w.file.Path, Line: line, Err: err})
				continue
			}
			if !ok {
				continue
			}
			first, last := line, line
			if node := w.annotated(group); node != nil && !w.followsCode(c.Pos()) {
				first, last = w.position(node.Pos()).Line, w.position(node.End()).Line
			}
			rule, err := suppress.FromDirective(d, w.file.Path, first, last)
			if err != nil {
				errs = append(errs, &DirectiveError{File: w.file.Path, Line: line, Err: err})
				continue
			}
			w.discovery.Rules = append(w.discovery.Rules, rule)
		}
	}
	return errs
}

func (w *walker) followsCode(pos token.Pos) bool {
	p := w.fset.PositionFor(pos, false)
	return len(bytes.TrimSpace(w.file.Source[p.Offset-(p.Column-1):p.Offset])) > 0
}

func (w *walker) annotated(group *ast.CommentGroup) ast.Node {
	var container, next ast.Node
	ast.Inspect(w.ast, func(n ast.Node) bool {
		switch n.(type) {
		case nil, *ast.Comment, *ast.CommentGroup:
			return false
		}
		if n.Pos() <= group.Pos() && group.End() <= n.End() {
			container = n
		}
		if n.Pos() >= group.End() && (next == nil || n.Pos() < next.Pos()) {
			next = n
		}
		return true
	})
	if next == nil || container != nil && next.Pos() >= container.End() {
		return nil
	}
	return next
}
