---
status: proposed
date: 2026-12-12
---
# Require an activation witness for a conclusive verdict

## Context

A test can pass because it never ran the mutated code, or fail for an unrelated reason.

## Decision

The active guard creates a file named after its mutant in the trace directory on its first evaluation, before the mutated code runs.
Only a run that leaves the file counts as `Killed` or `Survived`.
A reached mutant without the file, or with a contradicting rerun, gets `Inconclusive`, which the score leaves out and which ends the run as incomplete.
A guard that can't create its file panics.

## Alternatives

Trusting baseline coverage is cheaper, but tests that depend on time, randomness, or order may skip the site later.
Go coverage profiles need a coverage build and can't tell the active site from the original.

## Consequences

A flaky test yields `Inconclusive` instead of a false kill or survival, and the run fails until a test or a suppression settles the mutant.

## Confirmation

The verdict table's tests cover every combination of witness, outcome, and rerun, and a fixture that reaches a site on alternate runs yields `Inconclusive`.
Reconsider when the witness costs measurable time in a real project.
