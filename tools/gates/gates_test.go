package main

import (
	"bytes"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	keys, err := exec.Command("git", "rev-parse", "--local-env-vars").Output()
	if err != nil {
		panic(err)
	}
	for key := range strings.FieldsSeq(string(keys)) {
		if err := os.Unsetenv(key); err != nil {
			panic(err)
		}
	}
	m.Run()
}

func TestToolReadsItsInvocationEnvironmentAndPreservesTheExitStatus(t *testing.T) {
	dir := t.TempDir()
	env := []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=mjul.example", "GIT_CONFIG_VALUE_0=from environment"}
	result, err := runTool(dir, env, "git", "config", "--get", "mjul.example")
	if err != nil || result.exit != 0 || strings.TrimSpace(string(result.stdout)) != "from environment" {
		t.Errorf("git configuration = %+v, %v", result, err)
	}
	result, err = runTool(dir, nil, "git", "-C", filepath.Join(dir, "missing"), "status")
	if err != nil || result.exit != 128 || len(result.stderr) == 0 || len(result.stdout) != 0 {
		t.Errorf("git failure = %+v, %v", result, err)
	}
}

func TestGatePathsStayRelativeInsideTheCheckout(t *testing.T) {
	if got := relativeTo("docs", filepath.Join("docs", "intro.md")); got != "docs/intro.md" {
		t.Errorf("stripped the prefix of a relative input: %q", got)
	}
	root := t.TempDir()
	inside := filepath.Join(root, "docs", "file.md")
	outside := filepath.Join(filepath.Dir(root), "outside", "file.go")
	for input, expected := range map[string]string{
		inside: "docs/file.md", outside: filepath.ToSlash(outside), filepath.Join("docs", "adr"): "docs/adr",
	} {
		if got := relativeTo(root, input); got != expected {
			t.Errorf("relativeTo(%q, %q) = %q, want %q", root, input, got, expected)
		}
	}
}

func TestScratchPathsAndToolFailuresSurviveSymlinkResolution(t *testing.T) {
	root := t.TempDir()
	target, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, os.ErrPermission) {
			t.Skip(err)
		}
		t.Fatal(err)
	}
	if got := relativeTo(link, filepath.Join(target, "pkg", "p.go")); got != "pkg/p.go" {
		t.Errorf("resolved source path = %q", got)
	}
	missing := filepath.Join(root, "absent")
	if got := resolved(missing); got != missing {
		t.Errorf("lost the missing input path %q", got)
	}
	var scratch string
	original := errors.New("tool failed")
	o := withScratch("scan-", func(dir string) outcome {
		scratch = dir
		return outcome{failure: original}
	})
	if !errors.Is(o.failure, original) || scratch == "" {
		t.Fatalf("scan in %q returned %v", scratch, o.failure)
	}
	if _, err := os.Stat(scratch); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("scratch directory remained after the scan: %v", err)
	}
	for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(key, missing)
	}
	o = withScratch("scan-", func(string) outcome {
		t.Fatal("ran a tool without a scratch directory")
		return outcome{}
	})
	if !errors.Is(o.failure, os.ErrNotExist) || !strings.Contains(o.failure.Error(), missing) {
		t.Errorf("scratch creation lost the failing path: %v", o.failure)
	}
}

func TestGateCopyReportsTheParentThatPreventsStaging(t *testing.T) {
	source := filepath.Join(t.TempDir(), "sample")
	if err := os.WriteFile(source, []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	var pathErr *os.PathError
	if err := copyFile(source, filepath.Join(source, "file")); !errors.As(err, &pathErr) || pathErr.Path != source {
		t.Errorf("expected the blocking parent in the error, got %v", err)
	}
}

type failedOutput struct{ calls int }

func (w *failedOutput) Write([]byte) (int, error) {
	w.calls++
	return 0, io.ErrClosedPipe
}

func TestCommandReportsTheFirstOutputFailure(t *testing.T) {
	var broken failedOutput
	o := output{w: &broken}
	o.printf("first")
	o.printf("second")
	if !errors.Is(o.err, io.ErrClosedPipe) || broken.calls != 1 {
		t.Errorf("failed output was written %d times, error %v", broken.calls, o.err)
	}
	path := filepath.Join(t.TempDir(), "message")
	if err := os.WriteFile(path, []byte("fix: restore the snapshot\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	if code := run([]string{"commit-message", path}, &stdout, &broken); code != statusFailure {
		t.Errorf("successful command with a broken diagnostic stream exited %d, %q", code, stdout.String())
	}
}

func TestFormatCommandChangesGoSourceAndReportsMissingOrInvalidInputs(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if result, err := runTool(dir, nil, "git", "init", "--quiet"); err != nil || result.exit != 0 {
		t.Fatalf("git init: %v %s", err, result.stderr)
	}
	const want = "package sample\n\nfunc F() int { return 1 }\n"
	if err := os.WriteFile(filepath.Join(dir, "first.go"), []byte(want), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sample.go")
	if err := os.WriteFile(path, []byte("package sample\nfunc F() int {return 1}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, message := range []string{"formatted sample.go\n", ""} {
		var out, diag bytes.Buffer
		if code := run([]string{"format"}, &out, &diag); code != statusClean || out.String() != message || diag.Len() != 0 {
			t.Fatalf("format returned %d, stdout %q, stderr %q", code, out.String(), diag.String())
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("formatted source = %q, %v", got, err)
		}
	}
	if err := os.WriteFile(path, []byte("package"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	if code := run([]string{"format"}, &out, &diag); code != statusFailure || !strings.Contains(diag.String(), "sample.go does not parse") || out.Len() != 0 {
		t.Errorf("invalid source returned %d, stdout %q, stderr %q", code, out.String(), diag.String())
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "package" {
		t.Errorf("failed formatter changed its input to %q, %v", got, err)
	}
	if _, _, err := gofmt(dir, "absent.go"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("formatting a missing source lost the filesystem error: %v", err)
	}
}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func fixtureEnvironment(t *testing.T, root string) environment {
	t.Helper()
	repository := repositoryRoot(t)
	db := filepath.Join(repository, "tools", "gates", "testdata", "vulnerabilities", "database")
	source := url.URL{Scheme: "file", Path: "/" + strings.TrimLeft(filepath.ToSlash(db), "/")}
	return environment{
		root:                  root,
		repository:            repository,
		vulnerabilityDatabase: source.String(),
	}
}

func subdirectories(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		t.Fatalf("%s holds no fixture", dir)
	}
	return names
}

func rules(findings []finding) []string {
	var names []string
	for _, f := range findings {
		names = append(names, f.rule)
	}
	return names
}

func fixtureRepository(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.CopyFS(filepath.Join(root, "tools", "gates", "testdata"), os.DirFS("testdata")); err != nil {
		t.Fatal(err)
	}
	if result, err := runTool(root, nil, "git", "init", "--quiet"); err != nil || result.exit != 0 {
		t.Fatalf("git init: %v %s", err, result.stderr)
	}
	return root
}

func TestEveryGateAcceptsItsAcceptedFixtures(t *testing.T) {
	fixtures := fixtureRepository(t)
	for _, g := range allGates() {
		t.Run(g.name, func(t *testing.T) {
			t.Parallel()
			if g.acceptsRepository {
				result := checkWhole(fixtureEnvironment(t, repositoryRoot(t)), g)
				if result.failure != nil || len(result.findings) != 0 {
					t.Fatalf("%s rejected the repository: %v %v", g.name, result.failure, result.findings)
				}
				return
			}
			dir := filepath.Join(fixtures, "tools", "gates", "testdata", g.name, "accepted")
			for _, c := range subdirectories(t, dir) {
				root := filepath.Join(dir, c)
				result := checkWhole(fixtureEnvironment(t, root), g)
				if result.failure != nil {
					t.Fatalf("%s could not check %s: %v", g.name, c, result.failure)
				}
				if len(result.findings) != 0 {
					t.Errorf("%s rejected the accepted fixture %s: %v", g.name, c, result.findings)
				}
			}
		})
	}
}

func TestEveryGateRejectsEachRejectedFixtureForItsStatedRule(t *testing.T) {
	fixtures := fixtureRepository(t)
	for _, g := range allGates() {
		t.Run(g.name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(fixtures, "tools", "gates", "testdata", g.name, "rejected")
			for _, rule := range subdirectories(t, dir) {
				for _, c := range subdirectories(t, filepath.Join(dir, rule)) {
					root := filepath.Join(dir, rule, c)
					result := checkWhole(fixtureEnvironment(t, root), g)
					if result.failure != nil {
						t.Fatalf("%s could not check %s/%s: %v", g.name, rule, c, result.failure)
					}
					if !slices.Contains(rules(result.findings), rule) {
						t.Errorf("%s did not reject %s/%s for %s: %v", g.name, rule, c, rule, result.findings)
					}
				}
			}
		})
	}
}

func TestEveryFixtureDirectoryBelongsToAGate(t *testing.T) {
	names := []string{commitMessageGate}
	for _, g := range allGates() {
		names = append(names, g.name)
	}
	for _, name := range subdirectories(t, "testdata") {
		if !slices.Contains(names, name) {
			t.Errorf("testdata/%s belongs to no gate", name)
		}
	}
}

func TestGateNamesAreUnique(t *testing.T) {
	seen := map[string]bool{commitMessageGate: true}
	for _, g := range allGates() {
		if seen[g.name] {
			t.Errorf("two gates share the name %s", g.name)
		}
		seen[g.name] = true
	}
}

func TestAFileGateFindingNothingToCheckFails(t *testing.T) {
	root := t.TempDir()
	if initialized, err := runTool(root, nil, "git", "init", "--quiet"); err != nil || initialized.exit != 0 {
		t.Fatalf("git init: %v %s", err, initialized.stderr)
	}
	if files, err := listFiles(root); err != nil || len(files) != 0 {
		t.Fatalf("listFiles on an empty repository = %q, %v", files, err)
	}
	for _, g := range allGates() {
		if g.covers == nil {
			continue
		}
		if result := checkWhole(fixtureEnvironment(t, root), g); result.failure == nil {
			t.Errorf("%s passed a tree with no file to check: %v", g.name, result.findings)
		}
	}
}

func TestStagedPlanRunsEachFileGateOverTheFilesItCovers(t *testing.T) {
	for _, s := range planStaged(allGates(), []string{"docs/notes.md", "docs/adr/index.txt", "action.yml", ".github/workflows/README.md"}) {
		if s.gate.name != "comments" && s.gate.name != "secrets" && s.gate.name != "workflow-security" {
			t.Errorf("unexpected staged gate %q for %q", s.gate.name, s.targets)
		}
	}
	staged := []string{
		"main.go",
		"docs/adr/a-record.md",
		".github/workflows/check.yml",
		"README.md",
		"tools/gates/testdata/gofmt/rejected/gofmt/unformatted/fixture.go",
		"tools/gates/testdata/comments/rejected/among-statements/statement/fixture.go",
	}
	got := map[string][]string{}
	for _, step := range planStaged(allGates(), staged) {
		got[step.gate.name] = step.targets
	}
	want := map[string][]string{
		"gofmt":             {"main.go", "tools/gates/testdata/comments/rejected/among-statements/statement/fixture.go"},
		"adr":               {"docs/adr/a-record.md"},
		"workflow-syntax":   {".github/workflows/check.yml"},
		"workflow-security": {".github/workflows/check.yml"},
		"secrets":           staged,
		"comments":          staged[:5],
	}
	for name, targets := range want {
		if !slices.Equal(got[name], targets) {
			t.Errorf("staged %s targets = %q, want %q", name, got[name], targets)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("staged plan runs %s, which covers no staged file", name)
		}
	}
}

func TestWholeTreeScopeSkipsTheGatesOwnRejectedFixtures(t *testing.T) {
	files, err := listFiles(fixtureRepository(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range allGates() {
		if g.covers == nil {
			continue
		}
		own := "tools/gates/testdata/" + g.name + "/rejected/"
		if !slices.ContainsFunc(files, func(p string) bool { return strings.HasPrefix(p, own) }) {
			t.Fatalf("%s has no rejected fixture under %s", g.name, own)
		}
		for _, target := range selectTargets(g, files) {
			if len(target) >= len(own) && target[:len(own)] == own {
				t.Errorf("%s checks its own rejected fixture %s", g.name, target)
			}
		}
	}
}

func TestVetDiagnosticsPreserveLocationsAcrossFilesAndPackages(t *testing.T) {
	output := []byte("# first package\n" +
		`{"example.org/first":{"printf":[{"posn":"a.go:12:4","message":"one"},{"posn":"b.go:1:2","message":"two"}]}}` + "\n" +
		"# second package\n" + `{"example.org/second":{"copylocks":[{"posn":"c.go:5","message":"three"}]}}`)
	got, err := parseVet(t.TempDir(), output)
	want := []finding{{"printf", "a.go", 12, "one"}, {"printf", "b.go", 1, "two"}, {"copylocks", "c.go", 5, "three"}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("vet diagnostics = %+v, %v, want %+v", got, err, want)
	}
	for _, malformed := range []string{"unexpected output", `{"pkg":{"printf":{"error":"incomplete package"}}}`, `{} {}` + "\n" + "trailing non-JSON"} {
		if _, err := parseVet(t.TempDir(), []byte(malformed)); err == nil {
			t.Errorf("accepted malformed vet output %q", malformed)
		}
	}
	for _, tc := range []struct {
		position, file string
		line           int
	}{
		{`C:\src\p.go:17:3`, `C:\src\p.go`, 17}, {"p.go:8", "p.go", 8}, {"p.go", "p.go", 0},
		{"dir:word/p.go:10:9", "dir:word/p.go", 10}, {"p.go:unknown", "p.go:unknown", 0},
	} {
		file, line := splitPosition(tc.position)
		if file != tc.file || line != tc.line {
			t.Errorf("splitPosition(%q) = %q, %d", tc.position, file, line)
		}
	}
}

func TestGateFindingAndCheckedCountReachTheCaller(t *testing.T) {
	f := finding{"rule", "sub/file.go", 12, "detail"}
	if got := f.String(); got != "sub/file.go:12: rule: detail" {
		t.Errorf("location with a line = %q", got)
	}
	f.line = 0
	if got := f.String(); got != "sub/file.go: rule: detail" {
		t.Errorf("location without a line = %q", got)
	}
	root := t.TempDir()
	if init, err := runTool(root, nil, "git", "init", "--quiet"); err != nil || init.exit != 0 {
		t.Fatalf("git init: %v %s", err, init.stderr)
	}
	for _, name := range []string{"a.go", "b.go", "extra.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	g := gate{name: "test", covers: isGoSource, check: func(_ environment, files []string) outcome {
		if !slices.Equal(files, []string{"a.go", "b.go"}) {
			t.Errorf("checked files = %q", files)
		}
		return outcome{findings: []finding{f}}
	}}
	if added, err := runTool(root, nil, "git", "add", "--", "a.go"); err != nil || added.exit != 0 {
		t.Fatalf("git add: %v %s", err, added.stderr)
	}
	result := checkWhole(environment{root: root}, g)
	if result.failure != nil || result.checked != 2 || !slices.Equal(result.findings, []finding{f}) {
		t.Fatalf("whole-tree result = %+v", result)
	}
	staged := gate{name: "staged", covers: isGoSource, check: func(_ environment, paths []string) outcome {
		if !slices.Equal(paths, []string{"a.go"}) {
			return outcome{failure: errors.New("unexpected staged file selection")}
		}
		return outcome{}
	}}
	steps := wholeSteps([]gate{g})
	files := existing(root, []string{"a.go", ".git", "missing.go", "extra.txt"})
	if !slices.Equal(files, []string{"a.go", "extra.txt"}) {
		t.Fatalf("present files = %v", files)
	}
	steps = append(steps, planStaged([]gate{staged}, files)...)
	checked := runSteps(environment{root: root}, steps)
	if len(checked) != 2 || checked[0].name != g.name || checked[0].outcome.checked != 2 ||
		!slices.Equal(checked[0].outcome.findings, []finding{f}) || checked[1].name != staged.name ||
		checked[1].outcome.failure != nil || checked[1].outcome.checked != 1 {
		t.Errorf("parallel checks = %+v", checked)
	}
}

func TestReachableVulnerabilitiesKeepTheCallSiteAndTheCorrespondingSummary(t *testing.T) {
	const output = `{"config":{"scanner_name":"govulncheck"}}
{"osv":{"id":"GO-EXAMPLE-1","summary":"first summary"}}
{"finding":{"osv":"GO-UNREACHED","trace":[{"package":"unused"}]}}
{"finding":{"osv":"GO-EXAMPLE-1","trace":[{"package":"library","function":"Called","position":{"filename":"lib.go","line":4}},{"package":"app","function":"entry","position":{"filename":"app.go","line":21}}]}}
{"finding":{"osv":"GO-EXAMPLE-1","trace":[{"package":"duplicate","function":"Duplicate"}]}}
{"finding":{"osv":"GO-EXAMPLE-2","trace":[{"package":"app","function":"Second"}]}}
{"finding":{"osv":"GO-EMPTY","trace":[]}}
{"osv":{"id":"GO-EXAMPLE-2","summary":"second summary"}}
{"finding":{"osv":"GO-EXAMPLE-3","trace":[{"package":"lib","function":"Third"}]}}`
	root := t.TempDir()
	got, err := parseVulnerabilities(root, []byte(output))
	want := []finding{
		{"GO-EXAMPLE-1", "app.go", 21, "reachable call to library.Called: first summary"},
		{"GO-EXAMPLE-2", "", 0, "reachable call to app.Second: second summary"},
		{"GO-EXAMPLE-3", "", 0, "reachable call to lib.Third"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("reachable calls = %+v, %v, want %+v", got, err, want)
	}
	if _, err := parseVulnerabilities(root, []byte(output+"{")); err == nil {
		t.Error("accepted a partial trailing vulnerability record")
	}
}

func TestCheckCommandsReportMissingExecutablesAndUnreadableInputs(t *testing.T) {
	root := t.TempDir()
	env := environment{root: root, repository: root}
	t.Setenv("PATH", t.TempDir())
	for _, entry := range []struct {
		name string
		run  func(environment, []string) outcome
	}{
		{"vet", checkVet}, {"lint", checkLint}, {"vulnerabilities", checkVulnerabilities},
		{"workflow syntax", checkWorkflowSyntax}, {"workflow security", checkWorkflowSecurity},
		{"secrets", checkSecrets}, {"comments", checkComments},
		{"adr", checkRecords}, {"format", checkGofmt},
	} {
		if got := entry.run(env, []string{"missing.go"}); got.failure == nil {
			t.Errorf("%s accepted missing inputs or a missing executable: %+v", entry.name, got)
		}
	}
}

func TestGateEnumerationDistinguishesMissingGitAndInvalidRepositories(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GIT_DIR", filepath.Join(root, "absent"))
	g := gate{name: "go", covers: isGoSource, check: checkGofmt}
	if got := checkWhole(environment{root: root}, g); got.failure == nil || !strings.Contains(got.failure.Error(), "git ls-files exited") {
		t.Errorf("missing repository: %+v", got)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := listFiles(root); err == nil || !strings.Contains(err.Error(), "start git") {
		t.Errorf("missing git: %v", err)
	}
	var diag bytes.Buffer
	if code := run([]string{"format"}, io.Discard, &diag); code != statusFailure || !strings.Contains(diag.String(), "start git") {
		t.Errorf("formatter without git = %d, %q", code, diag.String())
	}
}

func TestFileEnumerationReportsAnInaccessibleTrackedPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows reports missing children of a file as absent")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "sub")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "p.go")
	if err := os.WriteFile(file, []byte("package p"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "--quiet"}, {"add", "sub/p.go"}} {
		if r, err := runTool(root, nil, "git", args...); err != nil || r.exit != 0 {
			t.Fatalf("git %v: %v %s", args, err, r.stderr)
		}
	}
	if err := os.Rename(dir, filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var pathErr *os.PathError
	if _, err := listFiles(root); !errors.As(err, &pathErr) || pathErr.Path != file {
		t.Errorf("missing error for tracked path %s: %v", file, err)
	}
}

func TestGateFailuresTakePrecedenceOverFindingsAndExplainInvalidCommands(t *testing.T) {
	var out, diag bytes.Buffer
	c := console{out: &output{w: &out}, err: &output{w: &diag}}
	results := []result{
		{"broken", outcome{failure: io.ErrClosedPipe}},
		{"findings", outcome{findings: []finding{{path: "a", rule: "problem", message: "invalid file"}}}},
		{"clean", outcome{checked: 1}},
	}
	if code := report(c, results); code != statusFailure || !strings.Contains(diag.String(), "broken: could not run: "+io.ErrClosedPipe.Error()) || !strings.Contains(diag.String(), "clean: ok (1 file)") || !strings.Contains(out.String(), "invalid file") {
		t.Errorf("combined gates = %d, %q, %q", code, out.String(), diag.String())
	}
	for _, tc := range []struct {
		args []string
		want string
	}{{[]string{"unknown"}, usage}, {[]string{"commit-message", filepath.Join(t.TempDir(), "missing")}, "missing"}} {
		diag.Reset()
		if code := run(tc.args, &out, &diag); code != statusFailure || !strings.Contains(diag.String(), tc.want) {
			t.Errorf("command %v = %d, %q", tc.args, code, diag.String())
		}
	}
}

func TestDiagnosticPathsAllowMissingNamesAndOptionalLineNumbers(t *testing.T) {
	for _, tc := range []struct {
		text, file string
		line       int
	}{{"p.go", "p.go", 0}, {"123", "123", 0}, {"p.go:unknown", "p.go:unknown", 0}, {":12:1", "", 12}, {"p.go:3", "p.go", 3}} {
		if file, line := splitPosition(tc.text); file != tc.file || line != tc.line {
			t.Errorf("position %q = %q:%d", tc.text, file, line)
		}
	}
}

func TestDiagnosticsPreserveTheFailedCommandAndTheOriginalInput(t *testing.T) {
	for _, tc := range []struct{ stderr, want string }{{"  detail\n", "detail"}, {"\n", "fallback"}} {
		r := toolResult{stdout: []byte(" fallback "), stderr: []byte(tc.stderr), exit: 7}
		if got := r.unexpected("tool").Error(); got != "tool exited 7: "+tc.want {
			t.Errorf("command failure %q", got)
		}
	}
	root, bin := t.TempDir(), t.TempDir()
	env := environment{root: root, repository: root}
	t.Setenv("PATH", bin)
	paths := []string{"input.go"}
	for _, check := range []func(environment, []string) outcome{checkSecrets, checkComments} {
		if got := check(env, paths); !errors.Is(got.failure, os.ErrNotExist) {
			t.Errorf("a missing scan input returned %+v", got)
		}
	}
	for _, name := range []string{"input.go", ".ocomment.toml"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, check := range map[string]func(environment, []string) outcome{
		"gitleaks": checkSecrets, "ocomment": checkComments, "zizmor": checkWorkflowSecurity, "golangci-lint": checkLint,
	} {
		got := check(env, paths)
		if !errors.Is(got.failure, exec.ErrNotFound) || !strings.Contains(got.failure.Error(), name) {
			t.Errorf("absent %s: %+v", name, got)
		}
	}
	if got := checkWorkflowSyntax(env, paths); !errors.Is(got.failure, exec.ErrNotFound) || !strings.Contains(got.failure.Error(), "shellcheck") {
		t.Errorf("absent shellcheck: %+v", got)
	}
	name := "shellcheck"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(bin, name), nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := checkWorkflowSyntax(env, paths); !errors.Is(got.failure, exec.ErrNotFound) || !strings.Contains(got.failure.Error(), "actionlint") {
		t.Errorf("absent actionlint: %+v", got)
	}
}

func TestScratchCleanupPreservesAnEarlierScanFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not use Unix directory permissions")
	}
	parent := t.TempDir()
	t.Setenv("TMPDIR", parent)
	scanErr := errors.New("scan failed")
	for _, failure := range []error{nil, scanErr} {
		o := withScratch("private-", func(dir string) outcome {
			if err := os.Chmod(parent, 0o500); err != nil {
				t.Fatal(err)
			}
			return outcome{failure: failure}
		})
		if err := os.Chmod(parent, 0o700); err != nil {
			t.Fatal(err)
		}
		if failure == nil && o.failure == nil {
			entries, err := os.ReadDir(parent)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) == 0 {
				t.Skip("the process can clean up a read-only directory")
			}
		}
		expected := failure
		if expected == nil {
			expected = os.ErrPermission
		}
		if !errors.Is(o.failure, expected) {
			t.Errorf("cleanup after %v returned %v, want %v", failure, o.failure, expected)
		}
	}
}

func TestFormattingReportsUnwritableSourceWithoutClaimingARewrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not use Unix write permissions")
	}
	root := t.TempDir()
	t.Chdir(root)
	if git, err := runTool(root, nil, "git", "init", "--quiet"); err != nil || git.exit != 0 {
		t.Fatalf("git init: %v %s", err, git.stderr)
	}
	const src = "package p\nfunc F( ){}"
	if err := os.WriteFile("p.go", []byte(src), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("p.go", []byte(src), 0o400); !errors.Is(err, os.ErrPermission) {
		t.Skip("the process can modify read-only files")
	}
	var out, diag bytes.Buffer
	if code := run([]string{"format"}, &out, &diag); code != statusFailure || out.Len() != 0 || !strings.Contains(diag.String(), "p.go") {
		t.Errorf("unwritable file returned %d, stdout %q, stderr %q", code, out.String(), diag.String())
	}
	if got, err := os.ReadFile("p.go"); err != nil || string(got) != src {
		t.Errorf("unexpected contents after formatting failed: %q, %v", got, err)
	}
}

func TestOnlyTheMessageFileGateCanRunWithoutAWorkingDirectory(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux reports an unlinked working directory through Getwd")
	}
	message := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
	if err := os.WriteFile(message, []byte("fix: preserve the input\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	var diag bytes.Buffer
	if code := run([]string{"commit-message", message}, io.Discard, &diag); code != statusClean {
		t.Errorf("checking an absolute message path returned %d, %q", code, diag.String())
	}
	diag.Reset()
	if code := run([]string{"format"}, io.Discard, &diag); code != statusFailure || !strings.Contains(diag.String(), "getwd") {
		t.Errorf("formatting without a checkout returned %d, %q", code, diag.String())
	}
}
