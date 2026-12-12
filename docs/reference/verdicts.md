# Verdicts

`mise run generate` writes this page from `internal/core/verdict`, so a change belongs there.

| Verdict | Meaning | Stryker status | Bucket |
| --- | --- | --- | --- |
| `Killed` | The witness exists, and a reaching test failed, the binary crashed, or it exceeded its memory limit | `Killed` | detected |
| `Timeout` | The run exceeded its time limit, and a rerun with twice the limit did too | `Timeout` | detected |
| `Survived` | The witness exists, and every reaching test passed | `Survived` | undetected |
| `NoCoverage` | No test reached the mutant in the baseline | `NoCoverage` | undetected |
| `CompileError` | Type checking or compilation rejected the candidate | `CompileError` | invalid |
| `Ignored` | A suppression directive or setting excluded the mutant | `Ignored` | excluded |
| `Inconclusive` | A reached mutant left no witness, or a rerun contradicted the first run | `RuntimeError` | invalid |
