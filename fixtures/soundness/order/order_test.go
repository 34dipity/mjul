package order

import (
	"fmt"
	"testing"
)

func transcript[T any](name string, f func() T) {
	g, flag, s, a, ticks = 5, true, S{5}, []int{5, 6, 7}, 0
	var result string
	func() {
		defer func() {
			if r := recover(); r != nil {
				result = fmt.Sprint("panic: ", r)
			}
		}()
		result = fmt.Sprint(f())
	}()
	fmt.Printf("transcript %s: %s g=%d s=%d a=%v\n", name, result, g, s.n, a)
}

func TestOrder(t *testing.T) {
	transcript("global", Global)
	transcript("field", Field)
	transcript("pointer", Pointer)
	transcript("element", Element)
	transcript("outside", Outside)
	transcript("captured", Captured)
	transcript("method address", MethodAddress)
	transcript("less", Less)
	transcript("equal", Equal)
	transcript("not", Not)
	transcript("minus", Minus)
	transcript("and", And)
	transcript("shift", Shift)
	transcript("local", Local)
	transcript("define", Define)
	transcript("return", func() []int { x, y := Return(); return []int{x, y} })
	transcript("literal", Literal)
	transcript("sum", Sum)
	transcript("after", After)
	transcript("operand", Operand)
	transcript("panics", Panics)
	transcript("cond", Cond)
	transcript("assign", Assign)
	transcript("initial", Initial)
	transcript("tag", Tag)
	transcript("case", Case)
	transcript("range", Range)
	transcript("init", Init)
	transcript("post", Post)
	transcript("discard", Discard)
	transcript("guarded", Guarded)
	transcript("guarding", Guarding)
	transcript("typed", Typed)
	transcript("comma-ok", CommaOk)
	transcript("multiline", Multiline)
	transcript("header", Header)
	transcript("deferred", Deferred)
	transcript("send", Send)
	transcript("increment", Increment)
	transcript("both", Both)
	transcript("named", Named)
	transcript("declared", Declared)
	transcript("deleted", Deleted)
	transcript("selected", Selected)
	transcript("array", Array)
	transcript("recovered", Recovered)
	transcript("generic product", func() []int { return genericProduct(2, 0) })
	transcript("generic quotient", func() []int { return genericQuotient(2, 0) })
}
