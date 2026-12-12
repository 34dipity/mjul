---
status: proposed
date: 2026-12-12
---
# Write project automation in Go

## Context

The repository's gates run on Linux, macOS, and Windows, locally and in continuous integration.
Shell scripts behave differently on those hosts, and a gate that nobody tests can pass while it checks nothing.

## Decision

The gates live in `tools/gates`, a Go program that runs each tool, judges its outcome, and prints one report.
Each gate has accepted and rejected fixtures, and the program's tests require every gate to accept the first and reject the second.
`mise` tasks call the program and hold no logic of their own.

## Alternatives

Shell in `mise` tasks is shorter for one host but needs a second implementation for Windows.

## Consequences

The gates need a Go toolchain, which the repository needs anyway.

## Confirmation

`go test ./tools/gates/...` runs each gate over its fixtures.
Reconsider when a gate needs a tool that has no Go-friendly interface.
