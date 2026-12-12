---
status: proposed
date: 2026-12-12
---
# Run each mutant in a private copy of the project

## Context

A mutant can make a test create, change, or delete files, which could mislead every later mutant in the same tree.

## Decision

Each worker clones the staged tree and runs its tests from the package's directory in that clone.
The worker records every entry's size, mode, and modification time, and after each mutant it restores every entry that differs.

## Alternatives

A copy shared by all workers lets concurrent mutants see each other's files.
Running in the staged tree lets a mutant change the next build.
A fresh clone per mutant is simpler but costs a full clone each time.

## Consequences

A run pays for one clone per worker and one comparison per mutant.
Writes through absolute paths, temporary directories, and the network still escape.

## Confirmation

A fixture test writes a file only under an active mutant, and the next mutant's test fails if the file remains.
Reconsider when the comparison costs more than the tests that it protects.
