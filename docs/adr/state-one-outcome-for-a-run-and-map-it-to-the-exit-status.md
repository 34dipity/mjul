---
status: proposed
date: 2026-12-12
---
# State one outcome for a run and map it to the exit status

## Context

A continuous integration job acts on the exit status alone, so each status must name one situation.

## Decision

Every run ends with one outcome, which one table maps to a status.

| Status | Outcome |
| --- | --- |
| 0 | completed, and every threshold held |
| 1 | completed, and a threshold failed |
| 2 | usage error, invalid configuration, or invalid suppression |
| 3 | the project's tests failed or didn't build without a mutant |
| 4 | incomplete through an interruption or an `Inconclusive` verdict |
| 5 | mjul or its environment failed |

A run without a scored mutant holds every threshold.

## Alternatives

Status 1 for every failure is common, but then a job can't tell weak tests from a broken setup.

## Consequences

The exit status reference page shows the table, generated from the code.

## Confirmation

The lint gate requires every switch over the outcome type to be exhaustive, and an end-to-end test reaches each status.
Reconsider when users need to separate two outcomes that share a status.
