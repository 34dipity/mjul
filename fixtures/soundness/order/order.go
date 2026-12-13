package order

type S struct{ n int }

var (
	g    int
	flag bool
	s    S
	a    = []int{1, 2, 3}
)

func bump() int {
	g += 10
	flag = !flag
	s.n += 10
	a[0] += 10
	return 0
}

func isink(x, y int) []int { return []int{x, y} }

var ticks int

func tick(c bool) bool {
	ticks++
	if ticks > 1000 {
		panic("too many iterations")
	}
	return c
}

func bsink(x bool, y int) []any { return []any{x, y} }

func Global() []int  { return isink(g+1, bump()) }
func Field() []int   { return isink(s.n+1, bump()) }
func Pointer() []int { p := &g; return isink(*p+1, bump()) }
func Element() []int { return isink(a[0]+1, bump()) }
func Outside() []int { i := 5; return isink(a[i]+1, bump()) }
func Captured() []int {
	x := 1
	inc := func() int { x += 10; return 0 }
	return isink(x+1, inc())
}

func (p *S) advance() int { p.n += 10; return 0 }

func MethodAddress() []int {
	local := S{1}
	return isink(local.n+1, local.advance())
}
func Less() []any        { return bsink(g < 15, bump()) }
func Equal() []any       { return bsink(g == 5, bump()) }
func Not() []any         { return bsink(!flag, bump()) }
func Minus() []int       { return isink(-g, bump()) }
func And() []any         { return bsink(flag && g > 0, bump()) }
func Shift() []int       { n := -1; return isink(g<<n, bump()) }
func Local() []int       { x := 1; return isink(x+1, bump()) }
func Define() []int      { x, y := g+1, bump(); return []int{x, y} }
func Return() (int, int) { return g + 1, bump() }
func Literal() []int     { return []int{g + 1, bump()} }
func Sum() int           { return g + 1 + bump() }
func After() []int       { return isink(bump(), g+1) }
func Operand() int       { return g + bump() }
func Panics() []int      { i, y := 5, 0; return isink(a[i], 1/y) }
func Assign() []int {
	var x, y int
	x, y = g+1, bump()
	return []int{x, y}
}

var initial = isink(g+1, bump())

func Initial() []int { return initial }

func Tag() int {
	switch g + 1 + bump() {
	case 16:
		return 1
	}
	return 0
}

func Case() int {
	switch 16 {
	case g + 1 + bump():
		return 1
	}
	return 0
}

func Range() int {
	n := 0
	for _, x := range isink(g+1, bump()) {
		n += x
	}
	return n
}

func Init() int {
	if x := isink(g+1, bump()); x[0] > 10 {
		return x[0]
	}
	return 0
}

func Post() int {
	n := 0
	for i := 0; tick(i < 2); n = n + g + bump() {
		i++
	}
	return n
}

func Discard() int {
	isink(g+1, bump())
	return g
}

func Cond() int {
	if g+1 > 10 == (bump() == 0) {
		return 1
	}
	return 0
}

func Guarded() []any  { return bsink(g < 15 && bump() == 0, 0) }
func Guarding() []any { return bsink(bump() == 0 && g+1 > 15, 0) }

func Typed() int {
	switch v := any(g + 1 + bump()).(type) {
	case int:
		return v
	}
	return -1
}

func CommaOk() []any {
	m := map[int]bool{16: true}
	_, ok := m[g+1+bump()]
	return []any{ok}
}

func Multiline() []int {
	return isink(g+
		1, bump())
}

func Header() int {
	n := 0
	if isink(g+1, bump()); g > 10 {
		n = g
	}
	return n
}

func Deferred() (r []int) {
	defer func() { r = isink(g+1, bump()) }()
	return nil
}

func Send() int {
	c := make(chan int, 1)
	c <- g + 1 + bump()
	return <-c
}

func Increment() []int {
	b := make([]int, 4)
	b[g+1+bump()-15]++
	return b
}

func Both() []int { return isink(g+1, g*2+bump()) }

type B bool

func both(x bool, y int) B { return B(x && y == 0) }

func Named() int {
	if both(g+1 > 10, bump()) {
		return 1
	}
	return 0
}

func Declared() uint64 {
	var x uint64 = uint64(g) + 1 + uint64(bump())
	return x
}

func Deleted() int {
	x := 0
	x = g + 1 + bump()
	return x
}

func Selected() int {
	c := make(chan int, 1)
	select {
	case c <- g + 1 + bump():
	}
	return <-c
}

func Array() int {
	n := 0
	for i := range [2]int{g + 1, bump()} {
		n += i
	}
	return n
}

func Recovered() (r []any) {
	defer func() {
		v, cause := g+1+bump(), recover()
		r = []any{v, cause}
	}()
	panic("boom")
}

func genericProduct[T ~int | ~float64](x, y T) []int {
	return isink(int(x*y), bump())
}

func genericQuotient[T ~int](x, y T) []int {
	return isink(int(x/y), bump())
}
