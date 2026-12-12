---
status: proposed
date: 2026-12-12
---
# Switch each site without repeating an operand

## Context

An expression switch needs a result type, which Go can't name for some types, and a copied operand repeats its side effects.

## Decision

Each form evaluates every operand once, in source order.
Binary operators call generic helpers such as `mjulAddSub(mjulOn(i), a, b)`, whose types the compiler infers.
Equality swaps and negations compare with the guard, as in `(a == b) != mjulOn(i)`, and named booleans use `mjulNot[B ~bool]`.
`&&` and `||` swap through `mjulOn(i) && (a || b) || !mjulOn(i) && (a && b)`.
Statements become `if mjulOn(i) { mutated } else { original }`.

## Alternatives

A function literal per site needs the result type's name and changes what `recover` sees.
Duplicated operands break under side effects.

## Consequences

Generic forms need language version 1.21, so older files skip them with a reason.
Experiment 4 of the [architecture](../architecture.md) showed where generic equality fails.

## Confirmation

Golden tests pin each form, and the fidelity suite compares their verdicts with textual patches.
Reconsider when Go gains a conditional expression.
