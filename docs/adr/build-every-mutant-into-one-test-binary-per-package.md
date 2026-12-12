---
status: proposed
date: 2026-12-12
---
# Build every mutant into one test binary per package

## Context

Compiling a test binary takes seconds, and a package can hold hundreds of mutants.

## Decision

The instrumenter embeds every candidate of a package behind a guard, and the build compiles one test binary per package.
Each run switches on one guard, so the compilation count depends on packages, never on mutants.

## Alternatives

Compiling each patched mutant gives plain fidelity but multiplies build time by the mutant count.
Go has no stable interface for rewriting compiled code.

## Consequences

Fidelity becomes a property to test, and one invalid candidate could break a package, which [type-check each candidate before embedding](type-check-each-candidate-before-embedding.md) prevents.

## Confirmation

An end-to-end test requires one `go test -c` per package with tests, whatever the mutant count.
The fidelity suite compares each fixture mutant's verdict with its textual patch built normally.
Reconsider when the suite finds mutants that no schema form expresses faithfully.
