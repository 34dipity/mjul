---
status: proposed
date: 2026-12-12
---
# Activate one mutant per process through the environment

## Context

A binary that carries every mutant needs a channel that names the active one without changing the tests' command line.

## Decision

On a guard's first evaluation, the runtime reads `MJUL_ACTIVE`, the active mutant's identifier, and `MJUL_TRACE`, the witness directory.
An empty value counts as absent, and without both a guard returns false with no effect.
A process runs at most one active mutant.

## Alternatives

A test binary flag conflicts with the testing package and with a `TestMain` that parses flags.
A polled file lets one process run several mutants, but package state leaks between them.
Linker flags fix the mutant at build time.

## Consequences

Each mutant costs a process start, a few milliseconds in experiment 6 of the [architecture](../architecture.md).
A child process inherits the variables, so the mutant stays active there.

## Confirmation

Runtime tests cover each combination of the two variables.
Reconsider when a common test framework clears its tests' environment.
