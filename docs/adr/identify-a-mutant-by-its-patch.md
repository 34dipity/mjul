---
status: proposed
date: 2026-12-12
---
# Identify a mutant by its patch

## Context

Suppressions, the cache, shards, `--mutant`, and report comparisons name a mutant across runs.
An identifier in discovery order changes whenever a file gains a function.
A workspace can hold two modules with a file at one module-relative path.

## Decision

The identifier is the first eight bytes of the SHA-256 digest of the netstring encoding of the module path, module-relative path, start and end positions, operator, variant, original text, and replacement text.
A netstring prefixes a field with its byte length and a colon and ends it with a comma.
A set of mutants refuses two with one identifier.

## Alternatives

A counter changes with unrelated edits, and a digest of the patched file changes with any edit to the file.
A path relative to the run's root changes with the directory that runs mjul.

## Consequences

Moving a mutant's text gives it a new identifier.

## Confirmation

A property test decodes every encoding back to its fields, and a test pins two identifiers.
Reconsider when users need identifiers that survive moving a function.
