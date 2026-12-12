---
status: proposed
date: 2026-12-12
---
# Generate reference pages from the code tables

## Context

The operators, verdicts, exit statuses, errors, and flags exist in code and in documentation.
Two hand-written copies drift, and a test that compares them in both directions is as long as either copy.

## Decision

`mise run generate` runs `go run ./tools/gates generate`, which writes the pages under `docs/reference` from the code tables.
The `reference` gate renders them again and fails on a page that differs, is missing, or has no generator.
Each description lives beside its value in the code, so the command line can print the same words.

## Alternatives

Hand-written pages with tests that pin them to the code keep prose freedom, but each page needs its own test.

## Consequences

Reference pages read like tables, and the explanations live in the architecture and the records.
A change to a table needs a regenerated page in the same commit.

## Confirmation

The `reference` gate rejects fixtures with a stale page, missing pages, and an extra page, and accepts the repository's own pages.
Reconsider when a reference page needs prose that no table can hold.
