---
status: proposed
date: 2026-12-12
---
# Prove the scheduling and merge invariants in Lean

## Context

Four rules must hold for every input or interleaving, where tests only sample.
Shards partition the mutants and merge back, the identifier encoding is injective, every admitted mutant reaches exactly one verdict under any order of completion, timeout, and interruption, and the cache reuses only verdicts with matching inputs.

## Decision

`proofs/` holds Lean 4 models and theorems for the four rules.
Go property tests state the same theorems, and a source check ties each model definition to its Go function.
The proofs run at the release gate in the bounded container that the owner's tooling requires.

## Alternatives

Property tests alone can't cover every interleaving.
No maintained verifier covers the Go that mjul needs.

## Consequences

A model can drift from the code, which the source check and shared properties limit.

## Confirmation

`mise run proofs` checks every theorem, and the release gate requires it.
Reconsider when a maintained Go verifier covers the rules.
