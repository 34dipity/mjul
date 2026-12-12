---
status: proposed
date: 2026-12-12
---
# Keep decisions in a pure core

## Context

Most of mjul's rules decide something from data: which sites are candidates, which tests run, which verdict a run earns, and which status a run ends with.
Rules that read files or start processes while they decide need a real toolchain in every test.

## Decision

The packages under `internal/core` and `internal/instrument` hold the decisions and import no package that touches the file system, processes, the clock, the network, or the environment.
Adapters under `internal/adapter` perform those effects, and `internal/campaign` sequences the adapters and the core.
The lint gate refuses an effectful import in a core package.

## Alternatives

One layer that decides and acts is shorter at first, but each test of a rule then needs a toolchain, a file system, or a fake of both.

## Consequences

The core's tests run in milliseconds, and the adapters need contract tests at their real boundaries.

## Confirmation

The lint gate has a rejected fixture that imports `os` from a core package.
Reconsider when an adapter grows decisions that its contract tests can't reach.
