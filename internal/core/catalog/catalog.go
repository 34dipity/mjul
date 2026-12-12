package catalog

import (
	"fmt"
	"strings"
)

type Operator int

const (
	Arithmetic Operator = iota + 1
	Boundary
	NegateComparison
	Logical
	NegateCondition
	Boolean
	Increment
	ReturnZero
	Assignment
	CallDeletion
	Bitwise
	InvertNegative
	BranchConstant
	StatementDeletion
	LoopControl
)

type Variant struct {
	Name   string
	Before string
	After  string
}

type entry struct {
	name        string
	description string
	profile     Profile
	variants    []Variant
}

func describe(o Operator) (entry, bool) {
	switch o {
	case Arithmetic:
		return entry{"arithmetic", "Replaces an arithmetic operator on numbers", Default, []Variant{
			{"add-to-sub", "a + b", "a - b"},
			{"sub-to-add", "a - b", "a + b"},
			{"mul-to-div", "a * b", "a / b"},
			{"div-to-mul", "a / b", "a * b"},
			{"rem-to-mul", "a % b", "a * b"},
		}}, true
	case Boundary:
		return entry{"boundary", "Moves the boundary of an ordered comparison by one", Default, []Variant{
			{"lt-to-le", "a < b", "a <= b"},
			{"le-to-lt", "a <= b", "a < b"},
			{"gt-to-ge", "a > b", "a >= b"},
			{"ge-to-gt", "a >= b", "a > b"},
		}}, true
	case NegateComparison:
		return entry{"negate-comparison", "Negates an equality or ordered comparison", Default, []Variant{
			{"eq-to-ne", "a == b", "a != b"},
			{"ne-to-eq", "a != b", "a == b"},
			{"negate-order", "a < b", "!(a < b)"},
		}}, true
	case Logical:
		return entry{"logical", "Swaps the logical connectives with their short-circuit evaluation kept", Default, []Variant{
			{"and-to-or", "a && b", "a || b"},
			{"or-to-and", "a || b", "a && b"},
		}}, true
	case NegateCondition:
		return entry{"negate-condition", "Negates the condition of an if or for statement, or removes a negation", Default, []Variant{
			{"negate-if", "if c {", "if !(c) {"},
			{"negate-for", "for c {", "for !(c) {"},
			{"remove-not", "!c", "c"},
		}}, true
	case Boolean:
		return entry{"boolean", "Flips a Boolean constant", Default, []Variant{
			{"true-to-false", "true", "false"},
			{"false-to-true", "false", "true"},
		}}, true
	case Increment:
		return entry{"increment", "Swaps an increment statement with a decrement", Default, []Variant{
			{"incr-to-decr", "x++", "x--"},
			{"decr-to-incr", "x--", "x++"},
		}}, true
	case ReturnZero:
		return entry{"return-zero", "Returns the zero value of every result", Default, []Variant{
			{"zero", "return x, err", "return 0, nil"},
		}}, true
	case Assignment:
		return entry{"assignment", "Replaces the arithmetic operator of an assignment", Strong, []Variant{
			{"add-to-sub", "x += y", "x -= y"},
			{"sub-to-add", "x -= y", "x += y"},
			{"mul-to-div", "x *= y", "x /= y"},
			{"div-to-mul", "x /= y", "x *= y"},
			{"rem-to-mul", "x %= y", "x *= y"},
		}}, true
	case CallDeletion:
		return entry{"call-deletion", "Deletes a call statement whose results are discarded", Strong, []Variant{
			{"delete", "f(x)", ""},
		}}, true
	case Bitwise:
		return entry{"bitwise", "Replaces a bitwise or shift operator", Strong, []Variant{
			{"and-to-or", "a & b", "a | b"},
			{"or-to-and", "a | b", "a & b"},
			{"xor-to-and", "a ^ b", "a & b"},
			{"and-not-to-and", "a &^ b", "a & b"},
			{"shl-to-shr", "a << b", "a >> b"},
			{"shr-to-shl", "a >> b", "a << b"},
		}}, true
	case InvertNegative:
		return entry{"invert-negative", "Removes a unary minus", Strong, []Variant{
			{"remove-minus", "-x", "x"},
		}}, true
	case BranchConstant:
		return entry{"branch-constant", "Replaces the condition of an if or for statement with a constant", All, []Variant{
			{"if-true", "if c {", "if true {"},
			{"if-false", "if c {", "if false {"},
			{"for-false", "for c {", "for false {"},
		}}, true
	case StatementDeletion:
		return entry{"statement-deletion", "Deletes an assignment statement", All, []Variant{
			{"delete-assignment", "x = y", ""},
		}}, true
	case LoopControl:
		return entry{"loop-control", "Swaps break and continue", All, []Variant{
			{"break-to-continue", "break", "continue"},
			{"continue-to-break", "continue", "break"},
		}}, true
	}
	return entry{}, false
}

func Operators() []Operator {
	return []Operator{
		Arithmetic, Boundary, NegateComparison, Logical, NegateCondition, Boolean, Increment, ReturnZero,
		Assignment, CallDeletion, Bitwise, InvertNegative,
		BranchConstant, StatementDeletion, LoopControl,
	}
}

func (o Operator) String() string {
	if e, ok := describe(o); ok {
		return e.name
	}
	return fmt.Sprintf("Operator(%d)", int(o))
}

func (o Operator) Description() string {
	e, _ := describe(o)
	return e.description
}

func (o Operator) Profile() Profile {
	e, _ := describe(o)
	return e.profile
}

func (o Operator) Variants() []Variant {
	e, _ := describe(o)
	return e.variants
}

func (o Operator) Variant(name string) (Variant, bool) {
	for _, v := range o.Variants() {
		if v.Name == name {
			return v, true
		}
	}
	return Variant{}, false
}

func names[T fmt.Stringer](values []T) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = v.String()
	}
	return strings.Join(parts, ", ")
}

type UnknownOperatorError struct {
	Name string
}

func (e *UnknownOperatorError) Error() string {
	return fmt.Sprintf("%q is not an operator; the operators are %s", e.Name, names(Operators()))
}

func ParseOperator(s string) (Operator, error) {
	for _, o := range Operators() {
		if o.String() == s {
			return o, nil
		}
	}
	return 0, &UnknownOperatorError{Name: s}
}

type Profile int

const (
	Default Profile = iota + 1
	Strong
	All
)

func Profiles() []Profile {
	return []Profile{Default, Strong, All}
}

func (p Profile) known() bool {
	return p >= Default && p <= All
}

func (p Profile) String() string {
	switch p {
	case Default:
		return "default"
	case Strong:
		return "strong"
	case All:
		return "all"
	}
	return fmt.Sprintf("Profile(%d)", int(p))
}

func (p Profile) Includes(q Profile) bool {
	return p.known() && q.known() && q <= p
}

type UnknownProfileError struct {
	Name string
}

func (e *UnknownProfileError) Error() string {
	return fmt.Sprintf("%q is not a profile; the profiles are %s", e.Name, names(Profiles()))
}

func ParseProfile(s string) (Profile, error) {
	for _, p := range Profiles() {
		if p.String() == s {
			return p, nil
		}
	}
	return 0, &UnknownProfileError{Name: s}
}

type ConflictError struct {
	Operator Operator
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("the operator %s is both added and removed", e.Operator)
}

type OutsideError struct {
	Value int
}

func (e *OutsideError) Error() string {
	return fmt.Sprintf("%d is outside the catalog", e.Value)
}

type Selection struct {
	operators uint32
}

func bit(o Operator) uint32 {
	return 1 << uint(o)
}

func Select(p Profile, add, remove []Operator) (Selection, error) {
	if !p.known() {
		return Selection{}, &OutsideError{Value: int(p)}
	}
	var added, removed uint32
	for _, o := range add {
		if _, ok := describe(o); !ok {
			return Selection{}, &OutsideError{Value: int(o)}
		}
		added |= bit(o)
	}
	for _, o := range remove {
		if _, ok := describe(o); !ok {
			return Selection{}, &OutsideError{Value: int(o)}
		}
		if added&bit(o) != 0 {
			return Selection{}, &ConflictError{Operator: o}
		}
		removed |= bit(o)
	}
	var s Selection
	for _, o := range Operators() {
		if p.Includes(o.Profile()) || added&bit(o) != 0 {
			s.operators |= bit(o)
		}
	}
	s.operators &^= removed
	return s, nil
}

func (s Selection) Has(o Operator) bool {
	_, ok := describe(o)
	return ok && s.operators&bit(o) != 0
}

func (s Selection) Operators() []Operator {
	var selected []Operator
	for _, o := range Operators() {
		if s.Has(o) {
			selected = append(selected, o)
		}
	}
	return selected
}
