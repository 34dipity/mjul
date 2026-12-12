---
status: proposed
date: 2026-12-12
---
# Export the Stryker report schema

## Context

The mutation testing report schema of the Stryker project has viewers, a dashboard, and readers in several tools.
mjul's own report carries facts that the schema has no field for, such as witnesses, reached tests, and `Inconclusive` verdicts.

## Decision

mjul writes its native report, whose schema it publishes in `schema/`, and projects it into the Stryker schema at the version that it pins.
`Inconclusive` becomes `RuntimeError` with the reason in `statusReason`, and every other verdict keeps its name.
The Stryker metrics count `RuntimeError` as invalid, so both reports give one score.

## Alternatives

Only the Stryker schema would drop the facts that make a verdict checkable.
Only a native schema would cut users off from the existing viewers.

## Consequences

The projection loses the witness and the reached tests, which the native report keeps.

## Confirmation

A contract test validates every Stryker report of the end-to-end fixtures against the pinned schema, and a test checks that the score that the schema's metrics define equals the native score.
Reconsider when the Stryker schema gains a status for an unverifiable run.
