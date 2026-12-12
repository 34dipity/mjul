# Architecture

This document describes the intended design of mjul, a mutation testing tool for Go modules.
Only the pure core under `internal/core` exists so far, so every other behavior here is a design commitment until its section names the package that implements it.
The records under `docs/adr/` explain the main decisions, and later work rewrites this document in place.

Six throwaway experiments outside the repository tested the design on 2026-12-12, on macOS arm64 with Go 1.27.5.
Each measured result names its experiment.
A sentence that names a source reports a reading that no experiment has checked, and the remaining sentences state the design.
The final section lists the assumptions that remain unverified and the work that checks each of them.

## Product contract

The user runs `mjul run` in the root of a Go module or workspace.
mjul builds an instrumented test binary for each package once, runs every test without an active mutant, and then runs each mutant in a fresh process with the tests that reached it.
It never writes to the project.
It writes only below its work directory in the user cache directory and inside the report directory `mjul-report`, which it creates with a `.gitignore` that holds `*`.
The tests stay ordinary `go test` tests, and the project gains no dependency, import, or configuration file.

The soundness contract has three parts.
Neutrality means that the instrumented binary with no active mutant reports the same test results as the plain binary.
Fidelity means that the binary with mutant `k` active reaches the same verdict as the source with exactly the textual patch of `k`, built and tested normally.
Validity means that a candidate that doesn't type-check never reaches the build, and the report records it with its reason.

A run completes when the baseline passes and every selected mutant has a terminal verdict.
A verdict that the run can't support with an activation witness is `Inconclusive`, never `Killed` or `Survived`.

## Verdicts and the score

This section is implemented in `internal/core/verdict` and `internal/core/outcome`.

The verdicts form a closed vocabulary, which [the verdict reference](reference/verdicts.md) lists with their meanings, Stryker statuses, and buckets.
An `Inconclusive` mutant carries its reason in the Stryker report.
[The exit status reference](reference/exit-statuses.md) lists the outcome that each exit status names.

Each Stryker status lands in the bucket that the Stryker metrics give it, which `calculateMetrics.ts` in the `mutation-testing-elements` repository defines.
Those metrics count `RuntimeError` as invalid, so a crash with a witness is `Killed` with its cause recorded, and `RuntimeError` carries only `Inconclusive`.

The mutation score is the number of detected mutants divided by the number of detected and undetected mutants.
That definition equals the score that a viewer of the Stryker report computes from the same mutants, and a property test checks the equality over arbitrary verdicts.
The covered score divides the detected mutants by the detected and surviving mutants.
A score prints as a percentage truncated to two decimals, so a printed score reaches a threshold exactly when the score does.
A run without a detected or undetected mutant has an undefined score.

`--min-score` takes a percentage from 0 to 100 with at most two decimals and applies to the mutation score in integer arithmetic.
An undefined score holds every threshold, so a change without a mutant passes.
A run with an `Inconclusive` verdict or an interruption ends with the incomplete status 4 whatever its score, because its remaining mutants have no conclusive verdict.

## Pipeline

```text
lock → discover → stage → instrument → build → baseline → select → execute → report
```

### Lock and work directory

The work directory is `<user cache directory>/mjul/<root key>`, where the root key is the first 16 hexadecimal digits of the SHA-256 digest of the canonical project root.
A run holds an exclusive advisory lock on that directory until it exits.
The stable path keeps the compiler's action identifiers stable between runs, as the stage section explains.

### Discover

Discovery loads the packages of the selected patterns with `golang.org/x/tools/go/packages`, with syntax and type information.
`internal/instrument` type-checks the non-test files of each package through an importer port and walks them with that type information.
It yields a candidate for each site of each selected operator, and the original and replacement text in the candidate's identity key form its textual patch.
Every textual patch must build, so discovery skips a site with a stated reason when the patch or its guard would break the build.
A guard would make a constant expression non-constant, so constant expressions stay unchanged.
An integer division by a constant zero doesn't compile, and neither does the removal of the last use of a local variable or an import.
A zero return must spell each zero value at the return's position, and a Boolean map key mustn't repeat another constant key.
A `break` becomes `continue` only inside a loop, and a function with results keeps the `panic` that ends it.
Discovery also skips a patch that would change nothing, such as a return of zero values that the function already returns.
The deletion of an assignment to the blank identifier without an effect is the other such patch.

A file that carries the generated-code header of the Go command, or whose language version is older than go1.21, yields one skip for the whole file.
A file outside the main modules and every `_test.go` file yield no candidate.
Positions ignore `//line` directives, so a key always names the bytes of the file on disk.

### Stage

The build happens in a copy of the project at the stable path `<work>/tree`.
Experiment 2 built a test binary from the original tree with an overlay and ran it from a private copy.
A test that located its source through `runtime.Caller` then wrote a file into the original tree, so a build that reads the original tree can't keep the contract.

The copy mirrors every directory that the build reads by relative path: the main modules, the targets of relative `replace` directives, and the modules of a `go.work` file.
The copy keeps their relative layout below the deepest common ancestor, and it excludes `.git` and the report directory.
In experiment 2, a copy of the module root alone failed `go test` with `replace example.com/dep => ../dep`.
A copy that mirrored the replace target passed, and so did a `//go:embed` file and a relative symbolic link from the module into the replace target.
`--copy-root` widens the copy to a given directory for tests that read files outside every module.

In experiment 3, `go test -c` for a package of 341 tests took 1.92 s the first time and 0.26 s when repeated at the same path.
From a second copy with identical content at another path, it took 0.70 s, because the compiler hashes each package's directory into its action identifier.
A stable path is thus worth the work directory's fixed name.

Each worker runs its tests in its own copy, `<work>/run/<worker>`, which it clones from the staged tree.
The worker records the size, mode, and modification time of every entry after cloning, and after each mutant it restores every entry that changed.
On APFS the copies use `clonefile`, on Linux they use reflinks where the file system supports them, and elsewhere they fall back to plain copies.

### Instrument

The instrumenter embeds every candidate of a package as a mutant schema behind a guard.
It writes the rewritten files into `<work>/overlay` and lists them in an overlay file for the `-overlay` flag of the Go command, so the staged tree itself stays byte-identical to the project.
Each package also gets one generated runtime file, which defines the guard and the helper functions under names that the package's scope doesn't use.

The guard is `mjulOn(i)`, where `i` indexes the package's table of mutant identifiers.
On its first call, the runtime reads two environment variables.
`MJUL_ACTIVE` names the active mutant's identifier.
`MJUL_TRACE` names a directory in which a guard creates an empty file named after its identifier when the guard first runs.
With no active mutant, every guard that runs creates its file, and the files form the run's reached set.
With an active mutant, only the active guard creates its file, and that file is the activation witness.
A guard that can't create its file panics, so a broken trace never looks like an unreached mutant.

In experiment 1, an overlay replaced a source file and added the runtime file, which didn't exist on disk, and `go test -c -vet=off -overlay` built the binary.
A manifest of the size, mode, and modification time of every file in the module was identical before and after the build.
A baseline run left one file for each of the 11 guards, and each run with an active mutant left exactly its own witness.
A test whose 64 goroutines evaluated the same guards at once left exactly one file per guard and no error.
A guard in a package-level variable's initializer ran in every test process, so every test reaches it.

### Operator catalog

The catalog in `internal/core/catalog` is the one table of operators, and the instrumenter, the configuration, the suppressions, and the reference pages read it.
Each operator has a name, a description, the profile that first enables it, and its variants with an illustration of the text before and after.
The profile `default` holds the operators whose mutants a reasonable test suite should kill: arithmetic, boundary, negated comparisons and conditions, connectives, Boolean constants, increments, and zero returns.
The profile `strong` adds assignment operators, call deletion, bitwise operators, and unary minus removal.
The profile `all` adds constant branch conditions, assignment deletion, and swaps of `break` and `continue`.
A selection starts from a profile, adds and removes named operators, and refuses an operator that it both adds and removes.
[The operator reference](reference/operators.md) lists every operator and variant.

A loop condition never becomes `true`, because each such mutant costs a full timeout and two reruns to show what the source already says.
An ordered comparison negates as `!(a < b)` rather than `a >= b`, because the two differ when an operand is a floating-point NaN.

### Schemata forms

A switch evaluates each operand exactly once and in the order that the source does.
Arithmetic, bitwise, shift, and ordered comparison operators become calls of generic helpers, such as `mjulAddSub(mjulOn(i), a, b)`, whose type parameters the compiler infers.
Inference names no type, so a named type, an unexported type of another package, and an untyped constant operand all work.
In experiment 1, such helpers compiled for `int`, for a named integer type, for an unexported struct's field, and for untyped constants in a package-level map literal.

An equality swap and a condition negation compare the original result with the guard, as in `(a == b) != mjulOn(i)`, which works for every comparable operand.
In experiment 4, a generic equality helper failed for an interface and a concrete pointer, and for a function compared with `nil`, while the comparison form compiled.
A condition of a named boolean type uses the generic `mjulNot[B ~bool]`, since the comparison form failed there with mismatched types.
A swap of `&&` and `||` becomes `mjulOn(i) && (a || b) || !mjulOn(i) && (a && b)`, which keeps short-circuit evaluation.
Statement deletion, increment swaps, and assignment operator swaps become `if mjulOn(i) { mutated } else { original }`.
A return replacement becomes `if mjulOn(i) { return zero values } else { original return }` when every result type has a zero value that the file can spell.
The generic forms need the language version 1.21 or later, and a file of an older language version skips them with a recorded reason.

The instrumenter type-checks every rewritten package with `go/types` before the build.
Each type error lies at a guard's site, so the instrumenter drops that guard's candidate as `CompileError` and checks again until the package has no error.
Experiment 4 printed the compiler's messages for the failed forms, and the compiler's type checker is the source of `go/types`, so the two agree on such errors.

### Build

The build compiles `cmd/test2json` of the user's toolchain once into the work directory.
It then runs one `go test -c -vet=off -overlay=<file> -o <work>/bin/` over every package with tests in the main modules, with the user's build tags.
A compilation error that the type check missed maps to a guard by its position, drops that candidate, and rebuilds only the affected packages.

### Baseline

The baseline runs each test binary once as a whole with tracing on, and then each top-level test alone with its own trace directory.
Every run must pass, and the per-test runs give each test's reached set and duration.
A mutant that the whole run reached but no single test did gets the whole binary as its test set.
In experiment 5, a package of 341 tests took 6.37 s as one run and 8.61 s as 341 serial single-test runs.

Every run goes through the compiled `test2json`, which reports each test's outcome.
In experiment 6, a launch through `go tool test2json` took 54.6 ms, a launch through the compiled `test2json` took 7.5 ms, and the bare binary took 3.6 ms.

### Select

Selection applies the operator profile, the operator and file filters, the changed lines of `--since`, the suppression directives and settings, and the shard.
A suppression without a reason, and a suppression that matches no mutant, end the run with a usage error.

The filters live in `internal/core/filter`.
A file pattern is a slash-separated path whose segments follow `path.Match`, and a `**` segment matches any number of segments.
A backslash escapes the next character as `path.Match` defines, so `\[draft\].go` matches the file `[draft].go`.
A file passes when an include pattern matches it, or when there is no include pattern, and no exclude pattern matches it.
A file pattern or a `--mutant` identifier that matches nothing ends the run with a usage error, because a pattern that matches nothing is almost always a typo.
`--since` parses the output of `git diff --unified=0` into the changed lines of the new tree, and it counts every line of an untracked file as changed.
The parser compares each hunk with the lengths its header states, so a diff that ends inside a hunk fails instead of dropping lines.
After a file's first hunk, only another hunk or the next file section may follow, so an excess line that looks like a file header fails too.
A mutant passes when its span holds a changed line.

The suppressions live in `internal/core/suppress`.
A directive is a line comment `//mjul:ignore <targets> <reason>`, where the targets are a comma-separated list of operators, `operator/variant` pairs, or `*` for every operator.
mjul refuses any other comment that starts with `mjul:`, so a misspelled or block-comment directive can't pass unnoticed.
`internal/instrument` decides which lines a directive covers, and a mutant falls under a directive when its span shares a line with them.
A directive that follows code on its line covers that line.
A directive on a line of its own covers the outermost node that starts first after its comment group, within the block that holds the comment.
That node is a statement, a declaration, or a composite literal element, and a directive before the package clause covers the whole file.
A directive that no code follows covers only its own line, so the check for unused rules reports it.
A setting in the configuration names files by pattern or mutants by identifier, narrows file patterns to targets, and requires a reason.
Each covered mutant becomes `Ignored` with the reason of the first rule that covers it, directives before settings.
The check for unused rules runs over every candidate that discovery found, before the profile and the filters narrow them, so that `--since` doesn't make a rule look unused.

### Execute

A pool of workers runs the selected mutants.
For each mutant, a worker runs every binary that reached it with `-test.run` restricted to the reaching tests, fastest first, and `-test.failfast`.
The run sets `MJUL_ACTIVE` and a fresh `MJUL_TRACE`, uses the worker's copy of the package directory as its working directory, and stops at the first failing binary.
The time limit derives from the reaching tests' baseline durations, and a memory limit bounds each process.
A process that exceeds a limit ends with its whole process tree, through a process group on POSIX systems and a job object on Windows.
Each verdict goes to a journal, so an interrupted run resumes from it when its inputs haven't changed.

### Report

The report stage prints a terminal summary that starts with the surviving mutants and their diffs.
It writes the native JSON report, whose schema lives in `schema/`, and the Stryker report.
On request it also writes HTML, Markdown, SARIF, and GitHub Actions annotations.

## Mutant identity

This section is implemented in `internal/core/identity`.

A mutant's identifier is 16 lowercase hexadecimal digits, the first eight bytes of a SHA-256 digest.
The digest covers the netstring encoding of ten fields.
They are the module path, the module-relative path with `/` separators, the start line and column, the end line and column, the operator, the variant, the original text, and the replacement text.
A netstring is a field's decimal length in bytes, a colon, the bytes, and a comma, so no two lists of fields share an encoding.
The module path keeps two modules of one workspace apart, and it doesn't depend on the directory that runs mjul.

A key refuses fields that can't name a mutant: an empty module path, operator, variant, or original text, a file path that isn't clean, relative, and slash-separated, and a position before line 1, column 1.
It also refuses an end before the start and a replacement equal to the original text.
Columns count bytes from 1, as `go/token` does.
A set of mutants refuses two with one identifier and names both, so a duplicate discovery or a truncated digest collision fails the run instead of switching two guards.

## Patches

This section is implemented in `internal/core/patch`.

A key's textual patch replaces the bytes from its start position up to its end position with its replacement text.
Applying it refuses a position outside the source and a span whose bytes differ from the key's original text, so a stale key never patches other code.
The rendered diff is one unified hunk with three lines of context, and it marks a missing final newline the way `git apply` expects.
A property test checks every hunk against the source and the patched lines at its stated start.

## Shards

This section is implemented in `internal/core/shard`.

`--shard i/n` keeps the mutants whose identifier, read as a big-endian unsigned integer, leaves the remainder `i - 1` when divided by `n`.
The assignment depends on the identifier alone, so machines that discover the mutants in different orders still split them into disjoint shards that cover every mutant.
A merge takes one part per shard, each with the whole selection and the results of its own mutants.
It refuses parts with different counts or selections, a repeated or missing shard, a result outside its shard, and a mutant of a shard without a result.

## Code structure

The decisions live in a pure core under `internal/core`, which imports no package that touches the file system, processes, the clock, or the environment.
Adapters under `internal/adapter` perform those effects, and `internal/campaign` sequences them.
The instrumenter under `internal/instrument` is a pure function from source bytes and type information to rewritten bytes and a manifest.
A lint rule refuses an effectful import in the core.

## Unverified assumptions

- A `go.work` file whose modules lie outside the project root, nested modules, and `vendor/` haven't been staged yet; the stage tests cover them before the stage section counts as implemented.
- Process tree termination and the memory limit haven't been measured on any platform; the process adapter's contract tests on Linux, macOS, and Windows check them.
- The share of candidates that survive type checking on real code is unknown; the validity suite measures it over the fixture corpus and over one public module.
- Windows paths in overlay files and `clonefile` fallbacks are untested; the release gate's Windows end-to-end tests check them.
