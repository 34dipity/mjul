---
status: proposed
date: 2026-12-12
---
# Key cached verdicts by the inputs that produced them

## Context

A pull request changes a few files, and measuring every mutant again costs a full run.
A verdict reused after its inputs changed reports unmeasured strength.

## Decision

A cached verdict's key digests the mutant's identifier, the source and test files of every package that its reaching binaries compile, the Go version, build tags, test arguments, and mjul's version.
A run reuses a verdict only when every input matches.
The cache lives in the work directory, and `--no-cache` skips it.

## Alternatives

Keying by changed file alone misses a change in a reached dependency.
No cache makes every pull request pay for the whole module.

## Consequences

An edit to a widely imported package invalidates most verdicts.

## Confirmation

A property test changes each input alone and requires a new key, and the Lean proofs cover the model.
Reconsider when hashing takes a noticeable share of a cached run.
