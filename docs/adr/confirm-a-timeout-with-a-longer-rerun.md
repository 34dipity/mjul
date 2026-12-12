---
status: proposed
date: 2026-12-12
---
# Confirm a timeout with a longer rerun

## Context

A mutant can make a loop infinite, which only a time limit detects, but a busy machine exceeds limits too.
Test-Mutation leaves timeouts out of its score so that a slow machine earns no credit.

## Decision

A run's limit derives from its reaching tests' baseline durations.
A run that exceeds it runs again with twice the limit, and only a second timeout yields `Timeout`.
A finished rerun takes its own verdict, or `Inconclusive` when it contradicts the first run's witness.
`Timeout` counts as detected, as in the Stryker metrics, so both reports give one score.

## Alternatives

Excluding timeouts reports an infinite loop as no evidence.
Counting the first timeout credits every scheduling hiccup.

## Consequences

An infinite loop costs three times the limit.

## Confirmation

Verdict table tests cover each pair of runs, and a fixture with an infinite loop yields `Timeout`.
Reconsider when confirmation reruns take a noticeable share of a corpus run.
