# Architecture

The command in `internal/cli` runs mutation tests for Go modules and workspaces.
`internal/campaign` coordinates package loading, instrumentation, builds, test selection, execution, and reporting.
The records under `docs/adr/` explain the main decisions.

Seven throwaway experiments outside the repository tested the design on 2026-12-12, on macOS arm64 with Go 1.27.5.
Each measured result names its experiment.
A sentence that names a source reports a reading that no experiment has checked, and the remaining sentences state the design.
The final section lists the release-candidate checks.

## Product contract

The user runs `mjul run` in the root of a Go module or workspace.
mjul builds one instrumented test binary per package and runs the baseline with no active mutant.
It then starts fresh processes for the tests that reached each mutant.
Tests execute in private copies of the input files.
It writes only below its work directory in the user cache directory and inside the report directory `mjul-report`, which it creates with a `.gitignore` that holds `*`.
The tests stay ordinary `go test` tests, and the project gains no dependency, import, or configuration file.

The soundness contract has three parts.
Neutrality means that the instrumented binary with no active mutant reports the same test results as the plain binary.
Fidelity means that activating mutant `k` gives the same test result as building and testing its textual patch.
Validity means that a candidate that doesn't type-check never reaches the build, and the report records it with its reason.

A run completes when the baseline passes and every selected mutant has a terminal verdict.
A verdict that the run can't support with an activation witness is `Inconclusive`, never `Killed` or `Survived`.

## Verdicts and the score

`internal/core/verdict` classifies mutants, and `internal/core/outcome` maps runs to exit statuses.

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
lock → stage → discover → instrument → build → baseline → select → execute → report
```

### Lock and work directory

The work directory is `<user cache directory>/mjul/<root key>`, where the root key is the first 16 hexadecimal digits of the SHA-256 digest of the canonical project root.
A run holds an exclusive advisory lock on that directory through report publication.
If a session directory remains after the lock is released, the next run places its tree and workers under a separate directory keyed by the abandoned sessions.
A surviving process can continue to write to its own directory without changing the next run's files.
The stable path keeps the compiler's action identifiers stable between runs, as the stage section explains.

### Discover

Discovery uses `golang.org/x/tools/go/packages` to load syntax and type information for packages matching the selected patterns.
`internal/instrument` type-checks the non-test files of each package through an importer port and walks them with that type information.
The loader uses the Go compiler's cgo declarations to type-check selectors such as `C.int` in the original source.
The instrumenter restores the selector spelling before it locates candidates, so generated filenames and positions stay out of mutation identities.
When a package or its tests embed a Go source file as data, discovery skips that file to preserve the embedded bytes.
It yields a candidate for each site of each selected operator, and the original and replacement text in the candidate's identity key form its textual patch.
Every textual patch must build, so discovery skips a site with a stated reason when the patch or its guard would break the build.
A guard would make a constant expression non-constant, so constant expressions stay unchanged.
An integer division by a constant zero doesn't compile, and neither does the removal of the last use of a local variable or an import.
A zero return must spell each zero value at the return's position.
Boolean and branch replacements use a constant comparison when a local declaration shadows the predeclared Boolean name.
Discovery evaluates a changed constant map key in its original scope.
Constant interface keys are duplicates when their values and dynamic types match.
A `break` becomes `continue` only inside a loop, and a function with results keeps the `panic` that ends it.
Discovery keeps a `continue` when replacing it with `break` would invalidate the terminating statement of a function with results.
A `for` statement with no condition, no range clause, and no `break` referring to the loop is a [terminating statement](https://go.dev/ref/spec#Terminating_statements).
A site inside the argument of a constant `len`, `cap`, or `unsafe` call never runs, so it counts as a constant expression.
An operator that joins types, such as `|` in the union `int8 | int` of a constraint, yields no candidate.
A replacement that would merge with a neighboring identifier, keyword, or operator starts or ends with a space, so the removal of `!` from `if!c` yields `if c`, and `-` for `+` in `0+-a` yields `0- -a`.
Discovery also skips a patch that would change nothing, such as a return of zero values that the function already returns.
The deletion of an assignment to the blank identifier without an effect is the other such patch.

A file that carries the generated-code header of the Go command, or whose language version is older than go1.21, yields one skip for the whole file.
A file outside the main modules and every `_test.go` file yield no candidate.
Positions ignore `//line` directives, so a key always names the bytes of the file on disk.

### Stage

Discovery reads a private copy at the stable path `<work>/tree`.
Experiment 2 built a test binary from the original tree with an overlay and ran it from a private copy.
A test that located its source through `runtime.Caller` then wrote a file into the original tree, so a build that reads the original tree can't keep the contract.

The copy mirrors every directory that the build reads by relative path: the main modules, the targets of relative `replace` directives, and the modules of a `go.work` file.
Workspace replacements take precedence over module replacements for the same module and version.
The copy keeps their relative layout below the deepest common ancestor, and it excludes `.git` and the report directory.
The worker restores each symbolic link after its target exists inside the private tree.
It separates hard links between fixtures before the next invocation.
In experiment 2, a copy of the module root alone failed `go test` with `replace example.com/dep => ../dep`.
A copy that mirrored the replace target passed, and so did a `//go:embed` file and a relative symbolic link from the module into the replace target.
`--copy-root` widens the copy to a given directory for tests that read files outside every module.

In experiment 3, `go test -c` for a package of 341 tests took 1.92 s the first time and 0.26 s when repeated at the same path.
From a second copy with identical content at another path, it took 0.70 s, because the compiler hashes each package's directory into its action identifier.
A stable path is thus worth the work directory's fixed name.

Each package builds and runs its binary in one worker's private copy at `<work>/workers/<worker>`.
Before each invocation, the worker restores deleted entries and removes new entries.
It compares each regular file's digest, permissions, and modification time with the snapshot.
On Apple File System volumes, the worker uses `clonefile`.
On Linux it uses reflinks when the file system supports them.
It can also copy the bytes directly.

### Instrument

The instrumenter embeds each selected candidate of a package behind a guard.
It checks the module, source path, and file digest before placing a guard and rejects duplicate candidates.
The build adapter writes the rewritten files into `<work>/overlays/<worker>` and passes their mapping to the Go command with `-overlay`.
Each package also gets one generated runtime file, which defines the guard and the helper functions.
The instrumenter chooses a prefix, `mjul` by default, that no identifier or import path element in the package starts with.
Tests that declare the same package contribute their names to the check.
External tests have their own package scope.
The runtime file takes the first available name starting with `<prefix>_guard.go`, followed by numbered names starting at `<prefix>_guard2.go`.
The runtime needs some predeclared identifiers, so a package that redeclares one of them keeps every candidate out with a stated reason.
The runtime file requires go1.21 through its build constraint, because its helpers are generic.

The guard is `mjulOn(i)`, where `i` indexes the package's table of mutant identifiers.
The runtime reads two environment variables once, while the package initializes.
`MJUL_ACTIVE` names the active mutant's identifier.
`MJUL_TRACE` names a directory in which a guard creates an empty file named after its identifier when the guard first runs.
When `MJUL_ACTIVE` is empty, every guard that runs creates its file, and the files form the run's reached set.
When it names a mutant of the package, only that guard creates its file, and that file is the activation witness.
When it names a mutant of another package, no guard of the package creates a file.
A guard that can't create its file panics, so a broken trace never looks like an unreached mutant.

In experiment 1, an overlay replaced a source file and added the runtime file, which didn't exist on disk, and `go test -c -vet=off -overlay` built the binary.
A manifest of the size, mode, and modification time of every file in the module was identical before and after the build.
A baseline run left one file for each of the 11 guards, and each run with an active mutant left exactly its own witness.
A test whose 64 goroutines evaluated the same guards at once left exactly one file per guard and no error.
A guard in a package-level variable's initializer ran in every test process, so every test reaches it.

In experiment 7, `internal/instrument` embedded up to 20 guards per package in the 35 corpus packages that type-check with the real standard library.
The Go command built every package.
In one of them, the baseline left a file for each of the 5 guards.
Each run with an active mutant returned the value that the mutant's textual patch computes and left only its own witness, while 32 goroutines evaluated the guards at once.
An identifier from no package of the binary left no file and the original result.

### Operator catalog

The catalog in `internal/core/catalog` is the one table of operators, and the instrumenter, the configuration, the suppressions, and the reference pages read it.
Each operator has a name, a description, the profile that first enables it, and its variants with an illustration of the text before and after.
The `default` profile includes arithmetic, boundary, negated comparison and condition, connective, Boolean constant, increment, and zero-return operators.
The profile `strong` adds assignment operators, call deletion, bitwise operators, and unary minus removal.
The profile `all` adds constant branch conditions, assignment deletion, and swaps of `break` and `continue`.
A selection starts from a profile, adds and removes named operators, and refuses an operator that it both adds and removes.
[The operator reference](reference/operators.md) lists every operator and variant.

A loop condition never becomes `true`, because each such mutant costs a full timeout and two reruns to show what the source already says.
An ordered comparison negates as `!(a < b)` rather than `a >= b`, because the two differ when an operand is a floating-point NaN.

### Schemata forms

`internal/instrument` generates the forms described below.

A form evaluates each operand once, and its calls, receives, and panics happen in the order that the source gives them.
The [Go specification](https://go.dev/ref/spec#Order_of_evaluation) orders calls, receives, and logical operators but leaves the order of plain reads relative to calls unspecified.
A helper call in place of an operator can read an operand or panic before a call that the source evaluates first.

A Boolean result flips in place and preserves operand order.
An equality swap becomes `((a == b) != mjulOn(i))`, a `!` removal becomes `(!x != mjulOn(i))`, and a named Boolean operand converts with `bool(…)`.
In experiment 4, a generic equality helper failed for an interface and a concrete pointer, and for a function compared with `nil`, while the comparison form compiled.
The swap of `&&` becomes `(((a != mjulOn(i)) && (b != mjulOn(i))) != mjulOn(i))`, which equals `a || b` when the guard is on and evaluates `b` only when the operator in effect would.
A condition with constant variants becomes `mjulOn(t) || !mjulOn(f) && (c != mjulOn(n))`, so a constant variant evaluates no part of the condition.
An ordered comparison splits into a negation that flips in place and a boundary helper, as in `(mjulLss(i, a, b) != 0)`.

Arithmetic, bitwise, and shift operators, the boundary helper, and minus removal become calls of generic helpers such as `mjulAdd(i, a, b)`, whose type parameters the compiler infers.
Inference supports named types, unexported types from another package, and typed operands beside untyped constants.
In experiment 1, such helpers compiled for `int`, for a named integer type, for an unexported struct's field, and for untyped constants in a package-level map literal.
A helper stays in place when its operands neither read shared state nor panic.
It also stays in place when nothing else in its unit calls or receives and no other panic there competes with one of its own.
Otherwise the site switches the smallest unit around it as a whole, and its variant is a pristine copy of the unit with the mutation applied.

A statement uses `if mjulOn(a) { variant } else { original }`.
A header wraps the statement in `func() { … }()`.
A definition or variable declaration uses a named result, as in `x := func() (mjulR0 T) { if mjulOn(a) { mjulR0 = variant; return }; mjulR0 = original; return }()`.
A switch tag, case, range expression, or type switch guard uses `func() T { if mjulOn(a) { return variant }; return original }()`.
A condition uses `mjulOn(a) && variant || !mjulOn(a) && original`.

The original copy keeps the other sites in their own forms, so one unit can chain guards.
When the output since the start of a unit spans lines, a `/*line :L:C*/` directive before the next copy restores the line of everything after it.
A select case, a range's key or value, and a range over an array have no unit.
Go can leave the array expression unevaluated.
The instrumenter records a reason for skipping a site that requires a unit in one of those positions.
The header, definition, and expression units run inside a function literal, which stops `recover` and needs a spelled result type.
Such a unit that calls `recover` or has a type that the file can't spell keeps its candidates out with a stated reason.

An increment swap and an assignment operator swap become `if mjulOn(i) { mutated } else { original }`, and only one copy runs.
A deletion becomes `if !mjulOn(i) { original }`, a return replacement becomes `if mjulOn(i) { return zero values }; original`, and a loop control swap becomes `if mjulOn(i) { continue }; break`.
A simple statement in the header of a `for`, `if`, or `switch` statement takes the same form inside `func() { … }()`, since a header holds no `if`.
When a replacement changes precedence, the patch adds parentheses to preserve the syntax tree that the form computes.
Replacing `^` with `&` is one example.
Any other form keeps the line count of the text that it replaces, so every original line keeps its number.
The generic forms need the language version 1.21 or later, and a file of an older language version skips them with a recorded reason.

The instrumenter type-checks every rewritten package with `go/types` before the build.
Inference from an untyped operand can choose another type than the source did, as in `uint64(1 << n)`, where `1` has the type `uint64`.
The instrumenter compares each helper's inferred type with the type that the operand had and converts the operand to that type, as in `mjulShl(i, uint64(1), n)`.
It also compares each form's type with the original expression's type.
For an operand `x` with named Boolean type `B`, the form for `!x` becomes `B((bool(!x) != mjulOn(i)))`.
A type that the file can't spell at the site keeps its candidates out with a stated reason.
A type error inside a guard's form drops that guard's candidates as `CompileError`, and the check repeats until the package has no error.
A type error outside every form means the instrumenter itself is wrong, so it refuses the package instead.
Experiment 4 printed the compiler's messages for the failed forms, and the compiler's type checker is the source of `go/types`, so the two agree on such errors.

`mise run soundness` instruments every mutant of the corpus in `fixtures/soundness` and builds it.
It requires that the binary with no guard on prints what the plain binary prints, and that each guard prints what a build of its textual patch prints.
The suite also checks the exact set of expected skips and fails on an unexpected skip.

### Build

The build compiles `cmd/test2json` of the user's toolchain once into the work directory.
It runs `go test -c -vet=off` for each package with tests, with the worker's overlay, the user's build tags, and a unique binary path in a temporary campaign directory.
One command over every package fails when two packages share the last element of their import path, because both binaries would take the same name.
After a compiler error, the build adapter checks the plain package, compiles candidates from the reported locations individually, and removes candidates whose individual builds reproduce the diagnostic.

The adapter in `internal/adapter/gotool` loads the packages and builds one test binary at a time.
It starts every Go command with `PWD` set to its working directory, as `golang.org/x/tools/go/packages` does.
Without `PWD`, a working directory reached through a symbolic link made the Go command resolve the link, ignore every overlay entry, and build a binary without a guard.
Before a build with an overlay, `go list -find` must report the package in the directory that the load reported and list every overlaid file, or the build fails.

### Baseline

The baseline runs each test binary twice as a whole with tracing on, then runs each top-level test alone with its own trace directory.
Every run must pass, and the per-test runs give each test's reached set and duration.
A package run that reaches a guard remains the last check when multiple top-level tests share a binary or no isolated test reaches the guard.
A caller's `-test.run` filter selects a package run with the same filter, including any subtest selection.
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
For each mutant, the worker runs the reaching tests in order of measured baseline duration with `-test.run` and `-test.failfast`.
The run sets `MJUL_ACTIVE` and a fresh `MJUL_TRACE`, uses the worker's copy of the package directory as its working directory, and stops at the first failing binary.
The time limit derives from the reaching tests' baseline durations.
On Linux and macOS, the supervisor samples the resident memory of the process group every 40 milliseconds and stops the group when a sample exceeds the limit.
On Windows, a Job Object enforces the memory limit for the group.
A process that exceeds a limit ends with its whole process tree, through a process group on POSIX systems and a job object on Windows.
Each verdict goes to a journal, so an interrupted run resumes from it when its inputs haven't changed.

### Report

The report stage prints a terminal summary that starts with the surviving mutants and their diffs.
It writes the native JSON report, whose schema lives in `schema/`, and the Stryker report.
On request it also writes HTML, Markdown, SARIF, and GitHub Actions annotations.
The CLI validates the comparison report before it measures any mutations.
All writers to the default destination take a second lock in `mjul-report`.
`mjul report` acquires the lock before reading the native report and holds it until it finishes adding formats.
`mjul merge` uses the same lock for aliases of the native report and stops before writing if it cannot distinguish the requested output from that report.
For a separate merge output, the CLI rejects the names of projections and control files in the report directory.
A writer prepares a replacement set in a private directory, moves aside the reports it will replace or retire, publishes the requested projections, and renames the native report into place last.
A failed replacement restores the previous files.
A forced exit can leave an incomplete set, so readers should wait for the command to finish before collecting the reports.
The writer tracks the projections it created in `.mjul-formats` and leaves unrelated files alone.
A request to add formats to an identical native report keeps the existing projections.
The writer replaces the list in place before publishing any additional formats.
After an interruption, the next run can identify and retire every projection left in the report directory.

## Mutant identity

`internal/core/identity` constructs and validates mutant identifiers.

A mutant's identifier is 16 lowercase hexadecimal digits, the first eight bytes of a SHA-256 digest.
The digest covers the netstring encoding of ten fields.
The first six fields give the module path, the module-relative path with `/` separators, and the start and end line and column.
The remaining four give the operator, variant, original text, and replacement text.
A netstring is a field's decimal length in bytes, a colon, the bytes, and a comma, so no two lists of fields share an encoding.
The module path keeps two modules of one workspace apart, and it doesn't depend on the directory that runs mjul.

A key requires a module path, an operator, a variant, and nonempty original text.
The path must be clean, relative, and slash-separated.
Line and column numbers start at one.
It also refuses an end before the start and a replacement equal to the original text.
Columns count bytes from 1, as `go/token` does.
A set of mutants refuses two with one identifier and names both, so a duplicate discovery or a truncated digest collision fails the run instead of switching two guards.

## Patches

`internal/core/patch` applies the replacement and renders its diff.

A key's textual patch replaces the bytes from its start position up to its end position with its replacement text.
Applying it refuses a position outside the source and a span whose bytes differ from the key's original text, so a stale key never patches other code.
The rendered diff is one unified hunk with three lines of context, and it marks a missing final newline the way `git apply` expects.
A property test compares every hunk with the original and patched lines at its stated start.

## Shards

`internal/core/shard` assigns identifiers to shards and merges the results.

`--shard i/n` reads each identifier as a big-endian unsigned integer and selects it when `id % n == i - 1`.
The assignment depends on the identifier alone, so machines that discover the mutants in different orders still split them into disjoint shards that cover every mutant.
A merge takes one part per shard, each with the whole selection and the results of its own mutants.
It refuses parts with different counts or selections, a repeated or missing shard, a result outside its shard, and a mutant of a shard without a result.

## Code structure

The decisions live in a pure core under `internal/core`, which imports no package that touches the file system, processes, the clock, or the environment.
Adapters under `internal/adapter` perform those effects, and `internal/campaign` sequences them.
The instrumenter under `internal/instrument` is a pure function from source bytes and type information to rewritten bytes and a manifest.
A lint rule refuses an effectful import in the core.

## Release-candidate checks

`mise run soundness` compares instrumented test binaries with the unmodified source and each individually patched source.
The end-to-end tests cover workspace members, local replacements, source files located through `runtime.Caller`, and process termination on Linux, macOS, and Windows.
`mise run proofs` checks the scheduling, shard, cache, and identity models in Lean.
The Go property tests exercise the production operations, and the Go and Lean checks share byte-level test vectors in `proofs/`.
`mise run mutation` measures the repository with every operator and requires an explanation for each surviving mutant.
`mise run fuzz` explores generated Go functions for 45 seconds with two workers.
`mise run snapshot` builds the unpublished candidate archives for all three systems.
