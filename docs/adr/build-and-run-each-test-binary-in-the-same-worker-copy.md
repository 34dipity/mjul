---
status: proposed
date: 2026-12-12
---
# Build and run each test binary in the same worker copy

## Context

Tests can locate source files through the build paths that `runtime.Caller` records.

## Decision

Build each package binary in its worker's private copy and restore the files between processes.
When a run loses its lock before cleanup, choose new paths keyed by the abandoned sessions.

## Alternatives

A shared tree exposes writes to other workers.
Relative filenames change meaning when a test changes directories.

## Consequences

Workers can run in parallel.
Each worker runs its binaries in sequence.
A surviving process keeps its original paths.
The first build after a forced exit can miss the Go build cache.

## Confirmation

The stage tests write beside an overlaid file, verify restoration, and check that recovery leaves interrupted workers untouched.
Reconsider when Go supports resolving recorded filenames per process.
