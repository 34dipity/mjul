---
status: proposed
date: 2026-12-12
---
# Stage the build in a copy at a stable path

## Context

mjul never writes to the project, but a test binary records the paths it was built from.
In experiment 2 of the [architecture](../architecture.md), a test that found its directory through `runtime.Caller` wrote into the original tree.

## Decision

The build reads a copy at `<cache>/mjul/<root key>/tree`, whose path depends only on the project root.
The copy mirrors the main modules, relative `replace` targets, and `go.work` modules in their relative layout, without `.git` or the report directory.
Instrumented files enter through `-overlay`.

## Alternatives

Building from the original tree lets a test write into the project.
A fresh path per run made a rebuild take 0.70 s instead of 0.26 s in experiment 3.

## Consequences

A run pays for one clone, and `--copy-root` widens the copy for tests that read outside every module.

## Confirmation

End-to-end tests compare every fixture file's size, mode, and modification time before and after a run, over `replace`, `go.work`, `//go:embed`, symbolic links, `vendor/`, and a `runtime.Caller` write.
Reconsider when the Go command can map overlay paths into the binary.
