---
status: proposed
date: 2026-12-12
---
# Identify a mutant by its patch

## Context

Suppressions, the cache, shards, `--mutant`, and report comparisons name a mutant across runs.
An identifier in discovery order changes whenever a file gains a function.

## Decision

The identifier is the first eight bytes of the SHA-256 digest of the netstring encoding of the module-relative path, start and end positions, operator, variant, original text, and replacement text, in 16 lowercase hexadecimal digits.
A netstring prefixes a field with its byte length and a colon and ends it with a comma, so no two field lists share an encoding.

## Alternatives

A counter changes with unrelated edits, and a digest of the patched file changes with any edit to the file.

## Consequences

Moving a mutant's text gives it a new identifier.

## Confirmation

A property test checks the encoding's injectivity, a golden test pins a fixture's identifiers, and the Lean proofs cover the model.
Reconsider when users need identifiers that survive moving a function.
