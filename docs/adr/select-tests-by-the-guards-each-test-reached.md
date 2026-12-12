---
status: proposed
date: 2026-12-12
---
# Select tests by the guards each test reached

## Context

Running every test for every mutant wastes most of a run, and a test can reach code in another package.

## Decision

The baseline runs each top-level test alone with its own trace directory, and the files there form its reached set.
A mutant runs with exactly its reaching tests, fastest first, across every binary that holds one.
A mutant that only the whole-binary run reached runs with the whole binary.

## Alternatives

Per-test coverage profiles need a separate coverage build.
Selecting by package runs many tests that never reach the mutant.

## Consequences

The baseline starts one process per top-level test, 35 % slower than one run for 341 tests in experiment 5 of the [architecture](../architecture.md).
A test that fails alone fails the baseline, and `--test-selection=package` falls back to whole binaries.

## Confirmation

Campaign scenario tests check that a mutant runs with exactly its reaching tests in duration order.
Reconsider when the baseline costs more than selection saves on the corpus.
