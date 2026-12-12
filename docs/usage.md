# Run a mutation test

From a checkout with the pinned Go toolchain, run `go install .`.
Run `mjul run` in the module or workspace to measure.
The terminal lists surviving mutations first, with the patch, source location, tests that reached the change, and a command to repeat the measurement.
The command uses POSIX shell quoting, and the native report stores the argument list in `reproduce`.
mjul writes the native report and the Stryker report to `mjul-report/`.
A run or a merge to the default destination replaces the previous report set.
Use `mjul report` to add formats to the current report.
Save a separate copy before starting another run if you need the earlier results.

```sh
mjul list
mjul run --since HEAD~1 --min-score 80
mjul show MUTANT_ID
mjul explain MUTANT_ID
mjul run --mutant MUTANT_ID
mjul report --format html,markdown,sarif --compare previous.json
```

`mjul operators` lists the operators, their profiles, and their descriptions.
Select an operator with `--operator`, omit an operator with `--exclude-operator`, or use every operator with `--profile all`.
Use `--include` and `--exclude` for slash-separated file patterns.
Pass arguments to the Go test binary after `--`.
`mjul version` prints the installed version.

## Configure a project

Place `mjul.toml` in the directory where the command runs.
Command-line options override the matching settings.

```toml
profile = "default"
workers = 2
timeout = "30s"
memory = "1GiB"
min-score = "80"
formats = ["native", "stryker", "html"]
```

An inline directive such as `//mjul:ignore arithmetic the format requires this offset` records the reason with the ignored mutation.
`--resume` reuses completed journal entries whose inputs and limits still match.
`--no-cache` disables the verdict cache.

## Combine shards

Run `mjul run --shard 1/2` and `mjul run --shard 2/2` in separate checkouts with identical sources and options.
Save each native report, then run `mjul merge first.json second.json`.
The merged report must include one result for every selected mutant.

## Run in a workflow

The composite action builds the CLI with the job's Go toolchain and runs it in the directory selected by the `directory` input.
It accepts `min-score` and an optional Git revision in `since`.
The checkout must include the revision used for changed-line selection.
The action emits file annotations and writes counts by verdict to the job summary.
