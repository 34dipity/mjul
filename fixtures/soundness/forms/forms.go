package forms

import "fmt"

const stepLimit = 1000

var steps []string

func step[T any](name string, x T) T {
	if len(steps) >= stepLimit {
		panic("too many steps")
	}
	steps = append(steps, name)
	return x
}

func record(s int) {
	step(fmt.Sprint("record ", s), s)
}

type B bool

type Mask uint16

func Arithmetic(a, b int) int {
	return step("a", a)*step("b", b) + step("c", a)/step("d", b) - step("e", a)%step("f", b)
}

func Bitwise(x Mask, n uint) Mask {
	return x&step("m", Mask(0x0f0f)) | x ^ 1&^2<<n>>1
}

func Untyped(n uint) uint64 {
	return uint64(1<<n) + 1
}

func Ordered(a, b float64) bool {
	return step("lt", a < b) && step("le", a <= b) || step("gt", a > b) && step("ge", a >= b)
}

func Equality(a, b any) bool {
	return a == b || a != nil
}

func Named(x, y B) any {
	z := x && y
	return []any{!x, z, x || y}
}

func Condition(a, b int) int {
	if step("if", a > b) {
		return a
	}
	for i := 0; step("for", i < b); i++ {
		a++
	}
	return a
}

func Statements(xs []int) (int, error) {
	s := 0
	for i := 0; step("loop", i < len(xs)); i++ {
		s += xs[i]
	}
	s++
	s *= 2
	s -= len(xs)
	record(s)
	return s, nil
}

func Header(a, b int) int {
	if a = a + b; a > 10 {
		return a
	}
	switch record(a); {
	}
	for a = a * 2; step("header", a < 100); a += a {
		record(a)
	}
	return a
}

func Loop(xs []int) int {
	n := 0
	for _, x := range xs {
		if x < 0 {
			continue
		}
		if x > 100 {
			break
		}
		n += x
	}
	return n
}

func Index(xs []int, i int) int {
	return xs[i] + 1
}

func Negate(x int, ok bool) (int, bool) {
	return -x, !ok
}

func Constants() (bool, bool) {
	return true, false
}

func MapKeys(key bool) [3]int {
	mixed := map[any]int{B(true): 1, false: 2}
	fixed := map[bool]int{true || true: 3, false: 4}
	return [3]int{mixed[B(key)], mixed[key], fixed[key]}
}

func ShadowedBoolean(x bool) bool {
	true := 7
	_ = true
	if x {
		return false
	}
	return x
}

func Recovered() (err any) {
	defer func() {
		if err = recover(); err != nil {
			record(1)
		}
	}()
	panic("boom")
}

func Increment(x int) int {
	x++
	x--
	x <<= 1
	return x
}

func NestedContinue(next func() int) int {
	for {
		n := next()
		select {
		default:
			if n == 1 {
				continue
			}
		}
		return n
	}
}
