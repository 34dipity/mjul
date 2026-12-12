# Exit statuses

`mise run generate` writes this page from `internal/core/outcome`, so a change belongs there.

| Status | Outcome | Meaning |
| --- | --- | --- |
| 0 | passed | The run completed, and every threshold held |
| 1 | threshold missed | The run completed, and a threshold failed |
| 2 | usage error | The command line, the configuration, or a suppression is invalid |
| 3 | baseline failed | The project's tests failed or didn't build without a mutant |
| 4 | incomplete | An interruption or an Inconclusive verdict left mutants without a conclusive verdict |
| 5 | tool failure | mjul or its environment failed |
