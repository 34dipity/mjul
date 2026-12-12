---
status: proposed
date: 2026-12-12
---
# Generate reference pages from the code tables

## Context

The operator catalog, the exit statuses, the error catalog, and the command-line flags exist in code and in documentation.
Two hand-written copies drift, and a test that compares them in both directions is as long as either copy.

## Decision

`tools/gen` writes the pages under `docs/reference` from the tables in the code.
The gates regenerate the pages and fail when the result differs from the committed files.

## Alternatives

Hand-written pages with tests that pin them to the code keep prose freedom, but each page needs its own test.

## Consequences

Reference pages read like tables, and the explanations live in the architecture and the records.

## Confirmation

The generated-pages gate has a rejected fixture with a stale page.
Reconsider when a reference page needs prose that no table can hold.
