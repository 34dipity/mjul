---
status: proposed
date: 2026-12-12
---
# Select tests by the guards each test reached

## Context

Tests can reach another package or depend on state from earlier tests.
An isolated test can miss a failure that appears in the package run.

## Decision

Trace each top-level test separately and try the reaching tests first, fastest first.
Before reporting survival, replay any package run that reached the guard and contained multiple top-level tests.
Use the package run alone for a user-supplied test filter or when no isolated test reached the guard.

## Alternatives

Per-test coverage profiles require a separate build.
Running only whole packages loses the name of the test that detected a change.

## Consequences

A failing isolated test fails the baseline.
Use `--test-selection=package` for dependent tests.
Confirmation costs an additional invocation for changes that survive isolation.

## Confirmation

The campaign tests cover early failure, selection across packages, subtest filters, and failures that depend on shared state.
Reconsider when confirmation dominates a run.
