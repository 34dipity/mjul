package suppress

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/P4suta/mjul/internal/core/catalog"
	"github.com/P4suta/mjul/internal/core/filter"
	"github.com/P4suta/mjul/internal/core/identity"
)

type Target struct {
	every    bool
	operator catalog.Operator
	variant  string
}

type UnknownVariantError struct {
	Operator catalog.Operator
	Variant  string
}

func (e *UnknownVariantError) Error() string {
	names := make([]string, 0, len(e.Operator.Variants()))
	for _, v := range e.Operator.Variants() {
		names = append(names, v.Name)
	}
	return fmt.Sprintf("%q is not a variant of %s; its variants are %s", e.Variant, e.Operator, strings.Join(names, ", "))
}

func ParseTarget(s string) (Target, error) {
	if s == "*" {
		return Target{every: true}, nil
	}
	name, variant, narrowed := strings.Cut(s, "/")
	operator, err := catalog.ParseOperator(name)
	if err != nil {
		return Target{}, err
	}
	if !narrowed {
		return Target{operator: operator}, nil
	}
	if _, ok := operator.Variant(variant); !ok {
		return Target{}, &UnknownVariantError{Operator: operator, Variant: variant}
	}
	return Target{operator: operator, variant: variant}, nil
}

func parseTargets(names []string) ([]Target, error) {
	targets := make([]Target, 0, len(names))
	for _, name := range names {
		target, err := ParseTarget(name)
		if err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	return targets, nil
}

func (t Target) String() string {
	switch {
	case t.every:
		return "*"
	case t.variant == "":
		return t.operator.String()
	default:
		return t.operator.String() + "/" + t.variant
	}
}

func (t Target) Covers(operator, variant string) bool {
	return t.every || (t.operator.String() == operator && (t.variant == "" || t.variant == variant))
}

type Problem int

const (
	UnknownVerb Problem = iota + 1
	MisplacedPrefix
	MissingTargets
	MissingReason
	InvalidTarget
	MissingScope
	BothScopes
	NarrowedMutants
	InvalidFile
	InvalidMutant
)

func Problems() []Problem {
	return []Problem{
		UnknownVerb, MisplacedPrefix, MissingTargets, MissingReason, InvalidTarget,
		MissingScope, BothScopes, NarrowedMutants, InvalidFile, InvalidMutant,
	}
}

func (p Problem) String() string {
	switch p {
	case UnknownVerb:
		return "names a verb other than ignore"
	case MisplacedPrefix:
		return "is not a directive; start a line comment with //mjul: and no space"
	case MissingTargets:
		return "names no operator; write * for every operator"
	case MissingReason:
		return "gives no reason"
	case InvalidTarget:
		return "names an unknown operator or variant"
	case MissingScope:
		return "names neither files nor mutants"
	case BothScopes:
		return "names both files and mutants; write two suppressions"
	case NarrowedMutants:
		return "narrows named mutants to operators, which an identifier already fixes"
	case InvalidFile:
		return "holds a malformed file pattern"
	case InvalidMutant:
		return "holds a malformed mutant identifier"
	}
	return fmt.Sprintf("Problem(%d)", int(p))
}

type DirectiveError struct {
	Comment string
	Problem Problem
	Err     error
}

func (e *DirectiveError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("the comment %q %s: %v", e.Comment, e.Problem, e.Err)
	}
	return fmt.Sprintf("the comment %q %s", e.Comment, e.Problem)
}

func (e *DirectiveError) Unwrap() error {
	return e.Err
}

type Directive struct {
	targets []Target
	reason  string
}

func misplaced(comment string) bool {
	body, line := strings.CutPrefix(comment, "//")
	if !line {
		inner, block := strings.CutPrefix(comment, "/*")
		if !block {
			return false
		}
		body = strings.TrimSuffix(inner, "*/")
	}
	return strings.HasPrefix(strings.TrimSpace(body), "mjul:")
}

func splitSpace(s string) (string, string) {
	i := strings.IndexFunc(s, unicode.IsSpace)
	if i < 0 {
		return s, ""
	}
	return s[:i], strings.TrimSpace(s[i:])
}

func ParseDirective(comment string) (Directive, bool, error) {
	refuse := func(p Problem, err error) (Directive, bool, error) {
		return Directive{}, false, &DirectiveError{Comment: comment, Problem: p, Err: err}
	}
	rest, ok := strings.CutPrefix(comment, "//mjul:")
	if !ok {
		if misplaced(comment) {
			return refuse(MisplacedPrefix, nil)
		}
		return Directive{}, false, nil
	}
	verb, rest := splitSpace(rest)
	if verb != "ignore" {
		return refuse(UnknownVerb, nil)
	}
	list, reason := splitSpace(rest)
	switch {
	case list == "":
		return refuse(MissingTargets, nil)
	case reason == "":
		return refuse(MissingReason, nil)
	}
	targets, err := parseTargets(strings.Split(list, ","))
	if err != nil {
		return refuse(InvalidTarget, err)
	}
	return Directive{targets: targets, reason: reason}, true, nil
}

func (d Directive) Targets() []Target {
	return slices.Clone(d.targets)
}

func (d Directive) Reason() string {
	return d.reason
}

type SpanError struct {
	File        string
	First, Last int
}

func (e *SpanError) Error() string {
	return fmt.Sprintf("a directive in %q covers lines %d to %d, which hold no line", e.File, e.First, e.Last)
}

type Setting struct {
	Files     []string
	Mutants   []string
	Operators []string
	Reason    string
}

type SettingError struct {
	Index   int
	Problem Problem
	Err     error
}

func (e *SettingError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("suppression #%d: %v", e.Index, e.Err)
	}
	return fmt.Sprintf("suppression #%d %s", e.Index, e.Problem)
}

func (e *SettingError) Unwrap() error {
	return e.Err
}

type lines struct {
	file        string
	first, last int
}

type Rule struct {
	origin  string
	reason  string
	targets []Target
	lines   *lines
	files   []filter.Glob
	mutants map[identity.ID]bool
}

func FromDirective(d Directive, file string, first, last int) (Rule, error) {
	if file == "" || first < 1 || last < first {
		return Rule{}, &SpanError{File: file, First: first, Last: last}
	}
	origin := fmt.Sprintf("%s:%d", file, first)
	if last > first {
		origin = fmt.Sprintf("%s-%d", origin, last)
	}
	return Rule{origin: origin, reason: d.reason, targets: d.targets, lines: &lines{file: file, first: first, last: last}}, nil
}

func FromSetting(index int, s Setting) (Rule, error) {
	refuse := func(p Problem, err error) (Rule, error) {
		return Rule{}, &SettingError{Index: index, Problem: p, Err: err}
	}
	reason := strings.TrimSpace(s.Reason)
	switch {
	case reason == "":
		return refuse(MissingReason, nil)
	case len(s.Files) == 0 && len(s.Mutants) == 0:
		return refuse(MissingScope, nil)
	case len(s.Files) > 0 && len(s.Mutants) > 0:
		return refuse(BothScopes, nil)
	case len(s.Mutants) > 0 && len(s.Operators) > 0:
		return refuse(NarrowedMutants, nil)
	}
	rule := Rule{origin: fmt.Sprintf("suppression #%d", index), reason: reason, targets: []Target{{every: true}}}
	for _, pattern := range s.Files {
		glob, err := filter.ParseGlob(pattern)
		if err != nil {
			return refuse(InvalidFile, err)
		}
		rule.files = append(rule.files, glob)
	}
	if len(s.Mutants) > 0 {
		rule.mutants = map[identity.ID]bool{}
	}
	for _, name := range s.Mutants {
		id, err := identity.Parse(name)
		if err != nil {
			return refuse(InvalidMutant, err)
		}
		rule.mutants[id] = true
	}
	if len(s.Operators) > 0 {
		targets, err := parseTargets(s.Operators)
		if err != nil {
			return refuse(InvalidTarget, err)
		}
		rule.targets = targets
	}
	return rule, nil
}

func (r Rule) Reason() string {
	return r.reason
}

func (r Rule) String() string {
	return r.origin
}

func (r Rule) reaches(f identity.Fields) bool {
	if r.lines != nil {
		return f.File == r.lines.file && f.Start.Line <= r.lines.last && r.lines.first <= f.End.Line
	}
	return slices.ContainsFunc(r.files, func(g filter.Glob) bool { return g.Match(f.File) })
}

func (r Rule) covers(k identity.Key) bool {
	if r.mutants != nil {
		return r.mutants[k.ID()]
	}
	f := k.Fields()
	return r.reaches(f) && slices.ContainsFunc(r.targets, func(t Target) bool { return t.Covers(f.Operator, f.Variant) })
}

type Applied struct {
	rules   []Rule
	ignored map[identity.ID]int
	used    []bool
}

func Apply(rules []Rule, keys []identity.Key) Applied {
	applied := Applied{rules: slices.Clone(rules), ignored: map[identity.ID]int{}, used: make([]bool, len(rules))}
	for _, k := range keys {
		for i, rule := range rules {
			if !rule.covers(k) {
				continue
			}
			applied.used[i] = true
			if _, decided := applied.ignored[k.ID()]; !decided {
				applied.ignored[k.ID()] = i
			}
		}
	}
	return applied
}

func (a Applied) Ignored(id identity.ID) (Rule, bool) {
	i, ok := a.ignored[id]
	if !ok {
		return Rule{}, false
	}
	return a.rules[i], true
}

func (a Applied) Unused() []Rule {
	var unused []Rule
	for i, rule := range a.rules {
		if !a.used[i] {
			unused = append(unused, rule)
		}
	}
	return unused
}
