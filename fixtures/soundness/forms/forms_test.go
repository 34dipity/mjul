package forms

import (
	"fmt"
	"strings"
	"testing"
)

func describe(v any) string {
	if xs, ok := v.([]any); ok {
		parts := make([]string, len(xs))
		for i, x := range xs {
			parts[i] = describe(x)
		}
		return "[" + strings.Join(parts, " ") + "]"
	}
	return fmt.Sprintf("%T(%v)", v, v)
}

func transcript(name string, f func() any) {
	steps = nil
	var result string
	func() {
		defer func() {
			if r := recover(); r != nil {
				result = fmt.Sprint("panic: ", r)
			}
		}()
		result = describe(f())
	}()
	fmt.Printf("transcript %s: %s %q\n", name, result, steps)
}

func TestForms(t *testing.T) {
	transcript("arithmetic", func() any { return Arithmetic(7, 3) })
	transcript("arithmetic by zero", func() any { return Arithmetic(7, 0) })
	transcript("bitwise", func() any { return Bitwise(0x1234, 3) })
	transcript("untyped", func() any { return Untyped(5) })
	transcript("ordered less", func() any { return Ordered(1, 2) })
	transcript("ordered equal", func() any { return Ordered(2, 2) })
	transcript("ordered greater", func() any { return Ordered(3, 2) })
	transcript("equality", func() any { return Equality(1, 1) })
	transcript("equality nil", func() any { return Equality(nil, 2) })
	transcript("named", func() any { return Named(true, false) })
	transcript("condition", func() any { return Condition(1, 3) })
	transcript("condition taken", func() any { return Condition(5, 3) })
	transcript("statements", func() any { s, err := Statements([]int{1, 2, 3}); return []any{s, err} })
	transcript("header", func() any { return Header(1, 2) })
	transcript("header taken", func() any { return Header(9, 9) })
	transcript("loop", func() any { return Loop([]int{1, -2, 3, 200, 4}) })
	transcript("index", func() any { return Index([]int{1, 2}, 1) })
	transcript("negate", func() any { x, ok := Negate(4, true); return []any{x, ok} })
	transcript("constants", func() any { a, b := Constants(); return []any{a, b} })
	transcript("true key", func() any { return MapKeys(true) })
	transcript("false key", func() any { return MapKeys(false) })
	transcript("shadowed Boolean", func() any { return [2]bool{ShadowedBoolean(true), ShadowedBoolean(false)} })
	transcript("recovered", func() any { return Recovered() })
	transcript("increment", func() any { return Increment(5) })
	transcript("continue through select", func() any {
		n := 0
		return NestedContinue(func() int {
			n++
			if n > 3 {
				panic("too many calls")
			}
			return n
		})
	})
}
