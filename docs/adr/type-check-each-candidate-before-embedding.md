---
status: proposed
date: 2026-12-12
---
# Type-check each candidate before embedding

## Context

One candidate that doesn't compile breaks its whole package.
Experiment 4 of the [architecture](../architecture.md) showed plausible rewrites that Go's type rules reject.

## Decision

The instrumenter type-checks each rewritten package with `go/types`.
An error inside a guard's form makes that guard's candidates `CompileError`, and the check repeats until no error remains.
An error outside every form refuses the package, because it means the instrumenter is wrong.
A compiler error that the check missed drops its candidate by position before one rebuild.

## Alternatives

Relying on the compiler alone needs a build per round, and it stops after ten errors per package.
Checking each candidate alone is exact but repeats the check per candidate.

## Consequences

The report lists every rejected candidate with the type checker's message.

## Confirmation

The validity suite requires every instrumented build of the corpus and one public module to succeed.
A fuzz test requires the instrumenter's output for arbitrary parsable files to type-check.
Reconsider when the compiler and `go/types` disagree on a case.
