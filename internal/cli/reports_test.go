package cli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/report"
	"github.com/P4suta/mjul/internal/core/verdict"
)

func TestSavedCommandsSelectTheRequestedMutantAndPropagateWriteFailures(t *testing.T) {
	dir := t.TempDir()
	const src = "package p\nvar a, b = 1, 2\n"
	r := report.Report{SchemaVersion: 1, Shard: "1/1", Threshold: "0.00%", Files: map[string]string{"p.go": src}, Skips: []report.Skip{}}
	for _, value := range []string{"1", "2"} {
		column := strings.Index(strings.Split(src, "\n")[1], value) + 1
		key, err := identity.NewKey(identity.Fields{Module: "example.org/p", File: "p.go", Start: identity.Position{Line: 2, Column: column},
			End: identity.Position{Line: 2, Column: column + 1}, Operator: "arithmetic", Variant: "replace", Original: value, Replacement: "9"})
		if err != nil {
			t.Fatal(err)
		}
		m, err := report.NewMutant(key, "p.go", []byte(src), []string{"./..."})
		if err != nil {
			t.Fatal(err)
		}
		m.Verdict, m.Reason = "Survived", "the reaching test passed"
		m.Tests = []string{"TestNumber"}
		m.Runs = []report.Run{{Test: m.Tests[0], LimitNanos: 100, DurationNanos: 10, Observation: verdict.Observation{Witness: true}}}
		r.Mutants, r.Selection = append(r.Mutants, m), append(r.Selection, m.ID)
	}
	if err := r.Conclude(); err != nil {
		t.Fatal(err)
	}
	if err := writeReports(dir, outputOptions{Formats: []string{"html"}}, r, io.Discard); err != nil {
		t.Fatal(err)
	}
	reader, writer := io.Pipe()
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := writer.Close(); err != nil {
			t.Error(err)
		}
	}()
	m := r.Mutants[1]
	for _, args := range [][]string{{"show", "--format=html", m.ID}, {"explain", "--compare", "prior.json", m.ID}} {
		var diag bytes.Buffer
		if got := Execute(t.Context(), dir, args, io.Discard, &diag); got != 2 || !strings.Contains(diag.String(), "flag provided but not defined") {
			t.Errorf("unexpected report option %v = %d, %q", args, got, diag.String())
		}
	}
	if err := writeReports(t.TempDir(), outputOptions{Formats: []string{"unsupported"}}, r, io.Discard); err == nil || !strings.Contains(err.Error(), "unknown report format") {
		t.Errorf("invalid projection returned %v", err)
	}
	for _, args := range [][]string{{"show", m.ID, "extra"}, {"explain", m.ID, "extra"}} {
		if got := Execute(t.Context(), dir, args, io.Discard, io.Discard); got != 2 {
			t.Errorf("%v exited %d despite an extra argument", args, got)
		}
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"show", m.ID}, m.Diff},
		{[]string{"explain", m.ID}, m.Detail() + m.Reason + "\n"},
	} {
		var out, diag bytes.Buffer
		if code := Execute(t.Context(), dir, tc.args, &out, &diag); code != 0 || out.String() != tc.want {
			t.Errorf("%v = %d, stdout %q, stderr %q", tc.args, code, out.String(), diag.String())
		}
	}
	input := filepath.Join(dir, nativeFile)
	for _, args := range [][]string{{"show", m.ID}, {"explain", m.ID}, {"report", "--format=html"}, {"report", "--format=github"},
		{"report", "--compare", input}, {"merge", "--output", filepath.Join(dir, "combined.json"), input}} {
		var diag bytes.Buffer
		if code := Execute(t.Context(), dir, args, writer, &diag); code != 5 || diag.Len() == 0 {
			t.Errorf("%v with a failed output writer returned %d, %q", args, code, diag.String())
		}
	}
	if err := compare(writer, r, r); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("comparison with a failed writer returned %v", err)
	}
	var summary bytes.Buffer
	var first rejectFirstWrite
	if err := printSummary(&first, r); !errors.Is(err, io.ErrClosedPipe) || first.calls != 1 {
		t.Errorf("summary continued after a failed patch: %d writes, %v", first.calls, err)
	}
	mixed := report.Report{Mutants: []report.Mutant{m, {Verdict: "Killed", ID: "omitted"}}}
	if err := printSummary(&summary, mixed); err != nil || summary.String() != m.Detail()+"Mutation score 50.00%, covered score 50.00% (2 mutants)\n" {
		t.Errorf("summary = %q, %v", summary.String(), err)
	}
	for _, value := range []report.Report{mixed, {}} {
		if err := printSummary(writer, value); !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("summary lost the output failure: %v", err)
		}
	}
	if err := writeReports(dir, outputOptions{previous: &r}, r, writer); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("comparison lost the output failure: %v", err)
	}
	t.Setenv("GITHUB_STEP_SUMMARY", "")
	if err := writeReports(dir, outputOptions{Formats: []string{"github"}}, r, writer); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("annotation lost the output failure: %v", err)
	}
	if err := writeReports(dir, outputOptions{Formats: []string{"github"}}, r, io.Discard); err != nil {
		t.Errorf("annotations without a summary: %v", err)
	}
	if runtime.GOOS == "linux" {
		t.Setenv("GITHUB_STEP_SUMMARY", "/dev/full")
		var failure *os.PathError
		if err := writeReports(dir, outputOptions{Formats: []string{"github"}}, r, io.Discard); !errors.As(err, &failure) || failure.Op != "write" {
			t.Errorf("full summary device returned %v", err)
		}
	}
	invalid := report.Report{Mutants: []report.Mutant{{Verdict: "unknown"}}}
	summary.Reset()
	if err := printSummary(&summary, invalid); err == nil || summary.Len() != 0 {
		t.Errorf("invalid summary returned %q, %v", summary.String(), err)
	}
	for _, pair := range [][2]report.Report{{invalid, r}, {r, invalid}} {
		var out bytes.Buffer
		if err := compare(&out, pair[0], pair[1]); err == nil || out.Len() != 0 {
			t.Errorf("comparison of an invalid report printed %q, error %v", out.String(), err)
		}
	}
}

func TestAProjectionWriteFailurePreservesThePreviousNativeReport(t *testing.T) {
	dir := t.TempDir()
	path, err := reportDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	original := []byte("previous")
	native := filepath.Join(dir, nativeFile)
	if err := os.WriteFile(native, original, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(path, "stryker.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := report.Report{SchemaVersion: 1, Shard: "1/1", Threshold: "0.00%", Outcome: "passed", Files: map[string]string{}, Selection: []string{}, Mutants: []report.Mutant{}, Skips: []report.Skip{}}
	if err := writeReports(dir, outputOptions{Formats: []string{"stryker"}}, r, io.Discard); err == nil {
		t.Error("writing a projection over a directory succeeded")
	}
	if data, err := os.ReadFile(native); err != nil || !bytes.Equal(data, original) {
		t.Errorf("failed projection replaced the native report: %q, %v", data, err)
	}
}

func TestComparisonReportsAddedRemovedChangedAndUnchangedMutants(t *testing.T) {
	before := report.Report{Mutants: []report.Mutant{
		{ID: "same", Verdict: "Killed"}, {ID: "changed", Verdict: "Survived"}, {ID: "lost", Verdict: "NoCoverage"},
	}}
	after := report.Report{Mutants: []report.Mutant{
		{ID: "changed", Verdict: "Killed"}, {ID: "added", Verdict: "Survived"}, {ID: "same", Verdict: "Killed"},
	}}
	var out bytes.Buffer
	if err := compare(&out, before, after); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"Mutation score 33.33% to 66.66%, 1 added, 1 changed, 1 removed, 1 unchanged\n",
		"Changed changed Survived to Killed\n", "Added added Survived\n", "Removed lost NoCoverage\n"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("missing comparison %q in %q", line, out.String())
		}
	}
}

func TestSavedCommandsRequireOneCompleteNativeReport(t *testing.T) {
	const data = `{"schemaVersion":1,"files":{},"mutants":[],"selection":[],"shard":"1/1","threshold":"0.00%","outcome":"passed","skips":[]}`
	dir := t.TempDir()
	write := func(value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "saved.json"), []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{data + "{}", data + "x", strings.Replace(data, "files", "typo", 1), strings.TrimSuffix(data, "}"), strings.Replace(data, "{", "{\"unknown\":1,", 1)} {
		write(bad)
		if _, err := readReport(dir, "saved.json"); err == nil {
			t.Errorf("accepted invalid saved report %q", bad)
		}
		target := t.TempDir()
		var diag bytes.Buffer
		if code := Execute(t.Context(), target, []string{"report", "--input", filepath.Join(dir, "saved.json")}, io.Discard, &diag); code != 5 || diag.Len() == 0 {
			t.Errorf("report returned %d with %q for invalid input %q", code, diag.String(), bad)
		}
		if _, err := os.Lstat(filepath.Join(target, nativeFile)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("report published invalid input %q: %v", bad, err)
		}
	}
	write(data)
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"show"}, 2},
		{[]string{"explain", "a", "b"}, 2},
		{[]string{"report", "extra"}, 2},
		{[]string{"show", "a"}, 5},
		{[]string{"explain", "a"}, 5},
		{[]string{"merge", "saved.json"}, 0},
		{[]string{"merge", "absent.json"}, 5},
		{[]string{"report", "--input", "saved.json", "--format=pdf"}, 2},
		{[]string{"report", "--format=pdf"}, 2},
		{[]string{"merge", "--input", "saved.json", "saved.json"}, 2},
		{[]string{"show", "--format", "html", "missing"}, 2},
		{[]string{"explain", "--compare", "saved.json", "missing"}, 2},
		{[]string{"report", "--output", "other.json"}, 2},
		{[]string{"report", "--input", "saved.json", "extra"}, 2},
		{[]string{"explain", "--input", "saved.json"}, 2},
		{[]string{"show", "--input", "saved.json", "missing"}, 2},
		{[]string{"report", "--input", "saved.json", "--compare", "absent.json"}, 5},
		{[]string{"merge", "--output", "absent/merged.json", "saved.json"}, 5},
	} {
		var out, diagnostic bytes.Buffer
		code := Execute(t.Context(), dir, tc.args, &out, &diagnostic)
		if code != tc.code || (diagnostic.Len() == 0) != (tc.code == 0) {
			t.Errorf("%v = %d, diagnostics %q, want %d", tc.args, code, diagnostic.String(), tc.code)
		}
	}
	if _, err := readReport(dir, nativeFile); err != nil {
		t.Errorf("default merge output is not readable: %v", err)
	}
	if code := Execute(t.Context(), dir, []string{"report", "--input", "saved.json"}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("rendering the default report exited %d", code)
	}
	for _, name := range []string{"report.json", "stryker.json"} {
		if info, err := os.Stat(filepath.Join(dir, "mjul-report", name)); err != nil || info.Size() == 0 {
			t.Errorf("default report %s is absent or empty: %v", name, err)
		}
	}
	for _, command := range []string{"show", "explain"} {
		if code := Execute(t.Context(), dir, []string{command, "--input", "absent.json", "0011223344556677"}, io.Discard, io.Discard); code != 5 {
			t.Errorf("%s with a missing report exited %d", command, code)
		}
	}
}

func TestReportDirectoryAndMergePreserveObstructions(t *testing.T) {
	const data = `{"schemaVersion":1,"files":{},"mutants":[],"selection":[],"shard":"1/1","threshold":"0.00%","outcome":"passed","skips":[]}`
	for _, block := range []string{"mjul-report", "mjul-report/.gitignore", "mjul-report/" + projectionList, nativeFile} {
		root := t.TempDir()
		file := filepath.Join(root, "single.json")
		if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, filepath.FromSlash(block))
		if block == "mjul-report" {
			if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
		} else if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"report", "--input", file}, {"merge", file}} {
			var diag bytes.Buffer
			if code := Execute(t.Context(), root, args, io.Discard, &diag); code != 5 || diag.Len() == 0 {
				t.Errorf("%s: %v exited %d with %q despite a blocked report output", block, args, code, diag.String())
			}
			if block != "mjul-report" && (!strings.Contains(diag.String(), "not a regular file") || !strings.Contains(diag.String(), path)) {
				t.Errorf("missing report path diagnostic: %q", diag.String())
			}
		}
		if code := Execute(t.Context(), root, []string{"merge", "--output", "separate.json", file}, io.Discard, io.Discard); code != 0 {
			t.Errorf("unrelated report obstruction %s blocked a custom merge destination: %d", block, code)
		}
		if got, err := os.Stat(path); err != nil || got.IsDir() != (block != "mjul-report") {
			t.Errorf("obstruction %q changed: %v, %v", block, got, err)
		}
	}
	missing := filepath.Join(t.TempDir(), "missing")
	var pathErr *os.PathError
	if _, err := reportDirectory(missing); !errors.As(err, &pathErr) || pathErr.Op != "mkdir" {
		t.Errorf("missing report parent: %v", err)
	}
}

func TestNativeReportErrorsIdentifyTheReadAndDecodeSteps(t *testing.T) {
	dir := t.TempDir()
	if _, err := readReport(dir, "absent.json"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing report returned %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readReport(dir, "broken.json"); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("invalid JSON returned %v", err)
	}
}

type rejectFirstWrite struct{ calls int }

func (w *rejectFirstWrite) Write(p []byte) (int, error) {
	w.calls++
	if w.calls == 1 {
		return 0, io.ErrClosedPipe
	}
	return len(p), nil
}

func TestCommandDiagnosticsStayOnTheSelectedStream(t *testing.T) {
	unexpected, err := os.CreateTemp(t.TempDir(), "process-stderr")
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = unexpected
	defer func() {
		os.Stderr = stderr
		if err := unexpected.Close(); err != nil {
			t.Error(err)
		}
	}()
	for _, args := range [][]string{{"report", "--unknown"}, {"run", "--workers=invalid"}} {
		var diag bytes.Buffer
		if code := Execute(t.Context(), t.TempDir(), args, io.Discard, &diag); code != 2 || strings.Count(diag.String(), "\n") != 1 {
			t.Errorf("invalid option %v returned %d, %q", args, code, diag.String())
		}
	}
	if info, err := unexpected.Stat(); err != nil || info.Size() != 0 {
		t.Errorf("flag parser also wrote to process stderr: %v, %v", info, err)
	}
}

type comparisonWrite func()

func (publish comparisonWrite) Write(data []byte) (int, error) {
	publish()
	return len(data), nil
}

func TestAddingFormatsCannotReplaceAConcurrentReport(t *testing.T) {
	dir := t.TempDir()
	r := report.Report{SchemaVersion: 1, Shard: "1/1", Threshold: "0.00%", Outcome: "passed", Files: map[string]string{}, Selection: []string{}, Mutants: []report.Mutant{}}
	if err := writeReports(dir, outputOptions{Formats: []string{"markdown"}}, r, io.Discard); err != nil {
		t.Fatal(err)
	}
	r.Inputs = "second"
	var other error
	duringComparison := comparisonWrite(func() {
		other = writeReports(dir, outputOptions{Formats: []string{"html"}}, r, io.Discard)
	})
	var diag bytes.Buffer
	code := Execute(t.Context(), dir, []string{"report", "--format", "stryker", "--compare", nativeFile}, duringComparison, &diag)
	if code != 0 || other == nil || !strings.Contains(other.Error(), "lock ") {
		t.Fatalf("report returned %d (%s), concurrent write returned %v", code, diag.String(), other)
	}
	current, err := readReport(dir, nativeFile)
	if err != nil {
		t.Fatal(err)
	}
	if current.Inputs != "" {
		t.Fatalf("the concurrent report replaced the input with %q", current.Inputs)
	}
	for _, name := range []string{"summary.md", "stryker.json"} {
		if _, err := os.Stat(filepath.Join(dir, "mjul-report", name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "mjul-report", "index.html")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("concurrent report left an HTML projection: %v", err)
	}
}

func TestNativeDestinationRequiresTheReportDirectoryAndName(t *testing.T) {
	dir := t.TempDir()
	path, err := reportDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	native := filepath.Join(path, "report.json")
	folded := filepath.Join(path, "REPORT.JSON")
	if err := os.Mkdir(folded, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := nativeDestination(dir, folded); err == nil {
		t.Fatal("accepted a directory in place of the report")
	}
	if err := os.Remove(folded); err != nil {
		t.Fatal(err)
	}
	if same, err := sameEntryIgnoringCase(native, native); err != nil || !same {
		t.Fatalf("the missing report didn't match its own spelling: %v", err)
	}
	other := filepath.Join(dir, "report.json")
	for _, file := range []string{native, other} {
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if single, err := sameEntryIgnoringCase(native, native); err != nil || !single {
		t.Fatalf("the report has only one directory entry: %v", err)
	}
	_, err = os.Lstat(folded)
	caseInsensitive := err == nil
	if errors.Is(err, os.ErrNotExist) {
		if got, err := nativeDestination(dir, folded); err != nil || got {
			t.Fatalf("missing, differently named file matched the native report: %v", err)
		}
		if got, err := sameEntryIgnoringCase(native, folded); err != nil || got {
			t.Fatalf("a missing report matched a directory entry: %v", err)
		}
		if err := os.Link(native, folded); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := nativeDestination(t.TempDir(), native); err != nil || got {
		t.Fatalf("missing report directory matched another directory: %v", err)
	}
	if native, err := nativeDestination(dir, filepath.Join(dir, "absent", "report.json")); native || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing output directory returned %t, %v", native, err)
	}
	for file, want := range map[string]bool{
		native:                               true,
		folded:                               caseInsensitive,
		other:                                false,
		filepath.Join(path, "separate.json"): false,
	} {
		if got, err := nativeDestination(dir, file); err != nil || got != want {
			t.Errorf("nativeDestination(%q) = %v, %v, want %v", file, got, err, want)
		}
	}
}

func TestMergeReservesReportFilesOnlyInTheReportDirectory(t *testing.T) {
	dir := t.TempDir()
	r := report.Report{SchemaVersion: 1, Shard: "1/1", Threshold: "0.00%", Outcome: "passed", Files: map[string]string{}, Selection: []string{}, Mutants: []report.Mutant{}}
	if err := writeReports(dir, outputOptions{Formats: []string{"stryker"}}, r, io.Discard); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "mjul-report")
	for _, name := range []string{"index.html", "report.sarif", "summary.md", "stryker.json", ".gitignore", projectionList, ".mjul-lock"} {
		file := filepath.Join(path, name)
		before, err := os.Lstat(file)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		var diag bytes.Buffer
		if code := Execute(t.Context(), dir, []string{"merge", "--output", file, nativeFile}, io.Discard, &diag); code != 5 || !strings.Contains(diag.String(), name) {
			t.Errorf("merge to %s exited %d with %q", file, code, diag.String())
		}
		after, err := os.Lstat(file)
		if before == nil {
			if !errors.Is(err, os.ErrNotExist) {
				t.Errorf("merge created %s: %v", file, err)
			}
		} else if err != nil || !os.SameFile(before, after) {
			t.Errorf("merge replaced %s: %v", file, err)
		}
		if code := Execute(t.Context(), dir, []string{"merge", "--output", name, nativeFile}, io.Discard, io.Discard); code != 0 {
			t.Errorf("merge to a separate %s exited %d", name, code)
		}
	}
}

func TestMergeRecognizesAliasesOfTheProjectionList(t *testing.T) {
	dir := t.TempDir()
	path, err := reportDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(path, strings.ToUpper(projectionList))
	for _, exists := range []bool{false, true} {
		if exists {
			if err := os.WriteFile(filepath.Join(path, projectionList), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		_, lookup := os.Lstat(filepath.Join(path, ".GITIGNORE"))
		if lookup != nil && !errors.Is(lookup, os.ErrNotExist) {
			t.Fatal(lookup)
		}
		if managed, err := nativeDestination(dir, alias); managed || (err != nil) != (lookup == nil) {
			t.Errorf("projection list exists %t, case lookup %v, got %t and %v", exists, lookup, managed, err)
		}
	}
}

func TestMergeRejectsAmbiguousWindowsReportNames(t *testing.T) {
	dir := t.TempDir()
	path, err := reportDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"report.json.", "REPORT.JSON ", ".mjul-lock. ", "summary.md.."} {
		if native, err := nativeDestination(dir, filepath.Join(path, name)); native || (err != nil) != (runtime.GOOS == "windows") {
			t.Errorf("ambiguous name %q returned %t, %v", name, native, err)
		}
	}
}

func TestFirstMergeHonorsTheLockForCaseAliases(t *testing.T) {
	dir, source := t.TempDir(), t.TempDir()
	r := report.Report{SchemaVersion: 1, Shard: "1/1", Threshold: "0.00%", Outcome: "passed", Files: map[string]string{}, Selection: []string{}, Mutants: []report.Mutant{}}
	if err := writeReports(source, outputOptions{}, r, io.Discard); err != nil {
		t.Fatal(err)
	}
	args := []string{"merge", "--output", "mjul-report/REPORT.JSON", filepath.Join(source, nativeFile)}
	var folded bool
	if err := withReportLock(dir, func(path string) error {
		_, err := os.Lstat(filepath.Join(path, ".MJUL-LOCK"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		folded = err == nil
		var diag bytes.Buffer
		code := Execute(t.Context(), dir, args, io.Discard, &diag)
		if folded {
			if code != 5 || !strings.Contains(diag.String(), "lock ") {
				t.Errorf("first merge through a case alias returned %d and %q under lock", code, diag.String())
			}
		} else if code != 0 {
			t.Errorf("merge into a distinct file returned %d and %q", code, diag.String())
		}
		if _, err := os.Lstat(filepath.Join(dir, nativeFile)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("merge changed the locked report: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if code := Execute(t.Context(), dir, args, io.Discard, io.Discard); code != 0 {
		t.Fatalf("unlocked merge returned %d", code)
	}
	if _, err := readReport(dir, args[2]); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "mjul-report")
	if exists, err := regularReportFile(filepath.Join(path, projectionList)); err != nil || exists != folded {
		t.Errorf("projection list after first merge with case folding %t: %t, %v", folded, exists, err)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			t.Errorf("merge left a temporary directory: %s", entry.Name())
		}
	}
}

func TestMergeCannotReplaceAnAmbiguousNameWithoutDirectoryAccess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows directory permissions do not enforce Unix read bits")
	}
	dir := t.TempDir()
	r := report.Report{SchemaVersion: 1, Shard: "1/1", Threshold: "0.00%", Outcome: "passed", Files: map[string]string{}, Selection: []string{}, Mutants: []report.Mutant{}}
	if err := writeReports(dir, outputOptions{}, r, io.Discard); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "mjul-report")
	output := filepath.Join(path, "REPORT.JSON")
	linkErr := os.Link(filepath.Join(dir, nativeFile), output)
	if linkErr != nil && !errors.Is(linkErr, os.ErrExist) {
		t.Fatal(linkErr)
	}
	if err := os.Chmod(path, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(path, 0o700); err != nil {
			t.Error(err)
		}
	})
	if same, err := nativeDestination(dir, output); err != nil || same != errors.Is(linkErr, os.ErrExist) {
		t.Errorf("existing report names in a read-only directory matched %t: %v", same, err)
	}
	before, err := os.Stat(output)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o300); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadDir(path); err == nil {
		t.Skip("the test process can list a directory without read permission")
	} else if !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	unsearchable := filepath.Join(dir, "unsearchable")
	if err := os.Mkdir(unsearchable, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{dir, unsearchable} {
		var diag bytes.Buffer
		args := []string{"merge", "--output", output, filepath.Join(dir, nativeFile)}
		if code := Execute(t.Context(), root, args, io.Discard, &diag); code != 5 || diag.Len() == 0 {
			t.Errorf("merge in %s returned %d with %q for an ambiguous output", root, code, diag.String())
		}
		if after, err := os.Stat(output); err != nil || !os.SameFile(before, after) {
			t.Errorf("merge in %s replaced an ambiguous output: %v", root, err)
		}
	}
}

func TestMergeThroughDirectoryAliasRetiresPreviousProjections(t *testing.T) {
	dir := t.TempDir()
	target, err := reportDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias")
	const privilegeNotHeld = syscall.Errno(1314)
	if err := os.Symlink(target, alias); err != nil {
		if runtime.GOOS == "windows" && (errors.Is(err, os.ErrPermission) || errors.Is(err, privilegeNotHeld)) {
			t.Skipf("symbolic links require permission: %v", err)
		}
		t.Fatal(err)
	}
	output := filepath.Join(alias, "report.json")
	if got, err := nativeDestination(dir, output); err != nil || !got {
		t.Fatalf("the first merge through the alias would bypass the publication lock: %v", err)
	}
	if native, err := nativeDestination(dir, filepath.Join(alias, ".mjul-lock")); native || err == nil {
		t.Fatal("merge through the alias could replace the publication lock")
	}
	r := report.Report{SchemaVersion: 1, Shard: "1/1", Threshold: "0.00%", Outcome: "passed", Files: map[string]string{}, Selection: []string{}, Mutants: []report.Mutant{}}
	if err := writeReports(dir, outputOptions{Formats: []string{"html"}}, r, io.Discard); err != nil {
		t.Fatal(err)
	}
	var diag bytes.Buffer
	if code := Execute(t.Context(), dir, []string{"merge", "--output", output, nativeFile}, io.Discard, &diag); code != 0 {
		t.Fatalf("merge returned %d: %s", code, diag.String())
	}
	if _, err := os.Lstat(filepath.Join(target, "index.html")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("obsolete projection after merge: %v", err)
	}
}

func TestReportPublicationRetiresOnlyPreviousProjections(t *testing.T) {
	dir := t.TempDir()
	r := report.Report{SchemaVersion: 1, Shard: "1/1", Threshold: "0.00%", Outcome: "passed", Files: map[string]string{}, Selection: []string{}, Mutants: []report.Mutant{}}
	path, err := reportDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"notes.txt", "report.sarif", ".gitignore"} {
		if err := os.WriteFile(filepath.Join(path, name), []byte("private"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeReports(dir, outputOptions{Formats: []string{"html", "markdown"}}, r, io.Discard); err != nil {
		t.Fatal(err)
	}
	native := filepath.Join(dir, nativeFile)
	before, err := os.Stat(native)
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(path, "backup.json")
	if err := os.WriteFile(backup, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := Execute(t.Context(), dir, []string{"merge", "--output", backup, nativeFile}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("merging into an existing custom file exited %d", code)
	}
	if _, err := readReport(dir, backup); err != nil {
		t.Fatalf("custom merge did not update the requested file: %v", err)
	}
	if code := Execute(t.Context(), dir, []string{"report", "--format", "stryker"}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("adding a format exited %d", code)
	}
	if after, err := os.Stat(native); err != nil || !os.SameFile(before, after) {
		t.Errorf("a custom merge or added format replaced the native report: %v", err)
	}
	for _, name := range []string{"index.html", "summary.md", "stryker.json"} {
		if _, err := os.Stat(filepath.Join(path, name)); err != nil {
			t.Fatal(err)
		}
	}
	r.Inputs = "second"
	if err := writeReports(dir, outputOptions{Formats: []string{"stryker"}}, r, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"index.html", "summary.md"} {
		if _, err := os.Lstat(filepath.Join(path, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("obsolete projection %q remains: %v", name, err)
		}
	}
	for _, name := range []string{"notes.txt", "report.sarif", ".gitignore"} {
		if data, err := os.ReadFile(filepath.Join(path, name)); err != nil || string(data) != "private" {
			t.Errorf("unrelated file %q changed: %q, %v", name, data, err)
		}
	}
	alias := path + filepath.FromSlash("/.//report.json")
	if code := Execute(t.Context(), dir, []string{"merge", "--output", alias, nativeFile}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("publishing a merged report exited %d", code)
	}
	if _, err := os.Lstat(filepath.Join(path, "stryker.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("obsolete projection after merge: %v", err)
	}
}

func TestReportDirectoryPropagatesAnIgnoreFileWriteError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows directory permissions do not enforce Unix write bits")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "mjul-report")
	if err := os.Mkdir(path, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(path, 0o700); err != nil {
			t.Error(err)
		}
	})
	if err := os.WriteFile(filepath.Join(path, "probe"), nil, 0o600); err == nil {
		t.Skip("the test process can write to a read-only directory")
	} else if !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	if _, err := reportDirectory(dir); !errors.Is(err, os.ErrPermission) {
		t.Errorf("creating the ignore file returned %v", err)
	}
	if _, err := nativeDestination(dir, filepath.Join(path, "REPORT.JSON")); !errors.Is(err, os.ErrPermission) {
		t.Errorf("checking the first report name in a read-only directory returned %v", err)
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(path, alias); err != nil {
		t.Fatal(err)
	}
	if same, err := nativeDestination(dir, filepath.Join(alias, "report.json")); err != nil || !same {
		t.Errorf("checking an exact name through a directory link required write permission: %v", err)
	}
}

func TestAnnotationPathsAreRelativeOnlyWithinTheActionWorkspace(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	t.Setenv("GITHUB_WORKSPACE", workspace)
	for dir, want := range map[string]string{
		workspace:                      "",
		filepath.Join(root, "sibling"): "",
		filepath.Join(workspace, "pkg", "nested"): "pkg/nested/",
	} {
		if got := annotationPrefix(dir); got != want {
			t.Errorf("annotation prefix for %q = %q, want %q", dir, got, want)
		}
	}
	t.Setenv("GITHUB_WORKSPACE", "")
	if got := annotationPrefix("local"); got != "" {
		t.Errorf("local invocation added prefix %q", got)
	}
}

func TestAddingFormatsPreservesUnreadableReportFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not enforce Unix read permissions")
	}
	for _, name := range []string{"report.json", projectionList} {
		dir := t.TempDir()
		files := map[string][]byte{"report.json": []byte("previous")}
		if err := publishReports(dir, files, false); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "mjul-report", name)
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := os.ReadFile(path); !errors.Is(err, os.ErrPermission) {
			t.Skip("the process can read a file without read permission")
		}
		files["report.json"] = []byte("replacement")
		if err := publishReports(dir, files, true); !errors.Is(err, os.ErrPermission) {
			t.Errorf("publishing with unreadable %s returned %v", name, err)
		}
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(filepath.Join(dir, nativeFile)); err != nil || string(data) != "previous" {
			t.Errorf("previous report: %q, %v", data, err)
		}
	}
}
