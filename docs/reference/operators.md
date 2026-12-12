# Operators

`mise run generate` writes this page from `internal/core/catalog`, so a change belongs there.

Each profile includes the operators of the profiles before it, in the order `default`, `strong`, `all`.

| Operator | Profile | Description |
| --- | --- | --- |
| `arithmetic` | `default` | Replaces an arithmetic operator on numbers |
| `boundary` | `default` | Moves the boundary of an ordered comparison by one |
| `negate-comparison` | `default` | Negates an equality or ordered comparison |
| `logical` | `default` | Swaps the logical connectives with their short-circuit evaluation kept |
| `negate-condition` | `default` | Negates the condition of an if or for statement, or removes a negation |
| `boolean` | `default` | Flips a Boolean constant |
| `increment` | `default` | Swaps an increment statement with a decrement |
| `return-zero` | `default` | Returns the zero value of every result |
| `assignment` | `strong` | Replaces the arithmetic operator of an assignment |
| `call-deletion` | `strong` | Deletes a call statement whose results are discarded |
| `bitwise` | `strong` | Replaces a bitwise or shift operator |
| `invert-negative` | `strong` | Removes a unary minus |
| `branch-constant` | `all` | Replaces the condition of an if or for statement with a constant |
| `statement-deletion` | `all` | Deletes an assignment statement |
| `loop-control` | `all` | Swaps break and continue |

## `arithmetic`

| Variant | Before | After |
| --- | --- | --- |
| `add-to-sub` | `a + b` | `a - b` |
| `sub-to-add` | `a - b` | `a + b` |
| `mul-to-div` | `a * b` | `a / b` |
| `div-to-mul` | `a / b` | `a * b` |
| `rem-to-mul` | `a % b` | `a * b` |

## `boundary`

| Variant | Before | After |
| --- | --- | --- |
| `lt-to-le` | `a < b` | `a <= b` |
| `le-to-lt` | `a <= b` | `a < b` |
| `gt-to-ge` | `a > b` | `a >= b` |
| `ge-to-gt` | `a >= b` | `a > b` |

## `negate-comparison`

| Variant | Before | After |
| --- | --- | --- |
| `eq-to-ne` | `a == b` | `a != b` |
| `ne-to-eq` | `a != b` | `a == b` |
| `negate-order` | `a < b` | `!(a < b)` |

## `logical`

| Variant | Before | After |
| --- | --- | --- |
| `and-to-or` | `a && b` | `a \|\| b` |
| `or-to-and` | `a \|\| b` | `a && b` |

## `negate-condition`

| Variant | Before | After |
| --- | --- | --- |
| `negate-if` | `if c {` | `if !(c) {` |
| `negate-for` | `for c {` | `for !(c) {` |
| `remove-not` | `!c` | `c` |

## `boolean`

| Variant | Before | After |
| --- | --- | --- |
| `true-to-false` | `true` | `false` |
| `false-to-true` | `false` | `true` |

## `increment`

| Variant | Before | After |
| --- | --- | --- |
| `incr-to-decr` | `x++` | `x--` |
| `decr-to-incr` | `x--` | `x++` |

## `return-zero`

| Variant | Before | After |
| --- | --- | --- |
| `zero` | `return x, err` | `return 0, nil` |

## `assignment`

| Variant | Before | After |
| --- | --- | --- |
| `add-to-sub` | `x += y` | `x -= y` |
| `sub-to-add` | `x -= y` | `x += y` |
| `mul-to-div` | `x *= y` | `x /= y` |
| `div-to-mul` | `x /= y` | `x *= y` |
| `rem-to-mul` | `x %= y` | `x *= y` |

## `call-deletion`

| Variant | Before | After |
| --- | --- | --- |
| `delete` | `f(x)` | deleted |

## `bitwise`

| Variant | Before | After |
| --- | --- | --- |
| `and-to-or` | `a & b` | `a \| b` |
| `or-to-and` | `a \| b` | `a & b` |
| `xor-to-and` | `a ^ b` | `a & b` |
| `and-not-to-and` | `a &^ b` | `a & b` |
| `shl-to-shr` | `a << b` | `a >> b` |
| `shr-to-shl` | `a >> b` | `a << b` |

## `invert-negative`

| Variant | Before | After |
| --- | --- | --- |
| `remove-minus` | `-x` | `x` |

## `branch-constant`

| Variant | Before | After |
| --- | --- | --- |
| `if-true` | `if c {` | `if true {` |
| `if-false` | `if c {` | `if false {` |
| `for-false` | `for c {` | `for false {` |

## `statement-deletion`

| Variant | Before | After |
| --- | --- | --- |
| `delete-assignment` | `x = y` | deleted |

## `loop-control`

| Variant | Before | After |
| --- | --- | --- |
| `break-to-continue` | `break` | `continue` |
| `continue-to-break` | `continue` | `break` |
