---
status: proposed
date: 2026-12-12
---
# Switch each site in the smallest unit that keeps evaluation order

## Context

Each mutant must behave like its textual patch.
Go leaves the order of plain operand reads relative to calls unspecified.
In `sink(g+1, bump())`, the helper read `g` before `bump` changed it.

## Decision

A Boolean result flips in place, as in `((a == b) != mjulOn(i))`.
A value helper such as `mjulAdd(i, a, b)` stays in place unless its operands' reads or panics can meet a call, receive, or panic elsewhere in its unit.
Otherwise the site switches its smallest enclosing statement, definition, header, expression, or condition between pristine copies.
A replacement that binds differently gets parentheses in its patch.

## Alternatives

The [operand helpers](switch-each-site-without-repeating-an-operand.md) preserve evaluation counts but can move reads.
Wrapping an expression in a function to hold temporary values can prevent a direct call to `recover`.

## Consequences

Copying a unit increases the size of the rewritten source.
The instrumenter skips sites that need a unit in a select case or a range over an array.

## Confirmation

Compare each guard with its textual patch in the soundness suite.
Reconsider when Go gains a conditional expression.
