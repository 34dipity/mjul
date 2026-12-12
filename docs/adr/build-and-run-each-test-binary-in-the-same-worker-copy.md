---
status: proposed
date: 2026-12-12
---
# Build and run each test binary in the same worker copy

## Context

A test can change directory and use the filename from `runtime.Caller` to find its sources.
The Go compiler records the build directory in the binary.

## Decision

Assign each package binary to one worker before building it.
Use the same stable private directory for its overlay build and every execution.
Restore the worker's files between processes.

## Alternatives

One shared build directory makes writes through recorded filenames visible to other workers.
Rewriting filenames as relative paths would change their meaning after a test changes directory.

## Consequences

Different workers can run in parallel.
Runs of the same package binary share one worker and execute in sequence.

## Confirmation

The stage adapter's end-to-end test changes directory and writes beside an overlaid file through its recorded filename.
It checks the private copy, original source, and restored state.
Reconsider when Go supports resolving recorded filenames per process.
