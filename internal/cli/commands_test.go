package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/P4suta/mjul/internal/adapter/stage"
	"github.com/P4suta/mjul/internal/cli"
	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/report"
)

func TestCommandErrorsDistinguishUsageAndOutputFailures(t *testing.T) {
	dir := t.TempDir()
	reader, broken := io.Pipe()
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := broken.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, tc := range []struct {
		args []string
		out  io.Writer
		code int
	}{
		{nil, io.Discard, 2}, {[]string{"unknown"}, io.Discard, 2}, {[]string{"operators", "arg"}, io.Discard, 2},
		{[]string{"version", "arg"}, io.Discard, 2}, {[]string{"list", "--unknown"}, io.Discard, 2},
		{[]string{"merge"}, io.Discard, 2}, {[]string{"report", "--input", "missing.json"}, io.Discard, 5},
		{[]string{"help"}, broken, 5}, {[]string{"operators"}, broken, 5}, {[]string{"--version"}, broken, 5},
	} {
		var diagnostic bytes.Buffer
		if got := cli.Execute(t.Context(), dir, tc.args, tc.out, &diagnostic); got != tc.code || diagnostic.Len() == 0 {
			t.Errorf("%v exited %d with %q, want %d with a diagnostic", tc.args, got, diagnostic.String(), tc.code)
		}
	}
	if got := cli.Execute(t.Context(), dir, []string{"unknown"}, io.Discard, broken); got != 5 {
		t.Errorf("failed diagnostic write exited %d", got)
	}
}

type refusedLine struct {
	prefix string
}

func (w refusedLine) Write(p []byte) (int, error) {
	if bytes.HasPrefix(p, []byte(w.prefix)) {
		return 0, io.ErrClosedPipe
	}
	return len(p), nil
}

func TestListPrintsSelectedPatchesAndHonorsCancellation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	for file, data := range map[string]string{
		"go.mod":    "module example.org/list\ngo 1.26\n",
		"mjul.toml": "compare = 'missing.json'\n",
		"add.go":    "package list\nfunc Add(a, b int) int { return a + b }\nconst fixed = 2 + 3\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out, diagnostic bytes.Buffer
	args := []string{"list", "--workers", "1"}
	if code := cli.Execute(t.Context(), dir, args, &out, &diagnostic); code != 0 || diagnostic.Len() != 0 {
		t.Fatalf("list exited %d, diagnostics %q", code, diagnostic.String())
	}
	if _, err := os.Lstat(filepath.Join(dir, "mjul-report")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("list changed the report directory: %v", err)
	}
	if !strings.Contains(out.String(), "add.go:2:") || !strings.Contains(out.String(), "arithmetic/add-to-sub") || !strings.Contains(out.String(), "Skipped add.go:3 constant expression") {
		t.Errorf("missing patch or skip in list output: %s", out.String())
	}
	var ids []string
	for line := range strings.SplitSeq(out.String(), "\n") {
		id, _, _ := strings.Cut(line, " ")
		if _, err := identity.Parse(id); err == nil {
			ids = append(ids, id)
		}
	}
	if len(ids) < 2 || !slices.IsSorted(ids) {
		t.Fatalf("candidate identifiers are missing or out of order: %v", ids)
	}
	for _, prefix := range []string{ids[0], "Skipped "} {
		var failure bytes.Buffer
		if got := cli.Execute(t.Context(), dir, args, refusedLine{prefix}, &failure); got != 5 || !strings.Contains(failure.String(), io.ErrClosedPipe.Error()) {
			t.Errorf("list ignored failure at %q: %d, %q", prefix, got, failure.String())
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if code := cli.Execute(ctx, dir, args, &out, &diagnostic); code != 4 || diagnostic.Len() == 0 {
		t.Errorf("interrupted list exited %d, diagnostics %q", code, diagnostic.String())
	}
}

type inspectSummary func([]byte) (int, error)

func (inspect inspectSummary) Write(data []byte) (int, error) {
	return inspect(data)
}

func TestRunValidatesComparisonBeforeStartingAndLocksThroughPublication(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GOWORK", "off")
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.org/locked\ngo 1.26\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "f.go"), []byte("package locked\nconst N = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	comparison := filepath.Join(root, "previous.json")
	args := []string{"run", "--compare", comparison, "--workers=1", "--no-cache"}
	for _, invalid := range []string{"", "{}"} {
		if invalid != "" {
			if err := os.WriteFile(comparison, []byte(invalid), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		var out, diag bytes.Buffer
		if code := cli.Execute(t.Context(), root, args, &out, &diag); code != 5 || diag.Len() == 0 || out.Len() != 0 {
			t.Errorf("invalid comparison returned %d with output %q and diagnostic %q", code, out.String(), diag.String())
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "mjul-report")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("invalid comparison changed the report directory: %v", err)
	}
	const empty = `{"schemaVersion":1,"files":{},"mutants":[],"selection":[],"shard":"1/1","threshold":"0.00%","outcome":"passed","skips":[]}`
	if err := os.WriteFile(comparison, []byte(empty), 0o600); err != nil {
		t.Fatal(err)
	}
	checked := false
	writer := inspectSummary(func(data []byte) (int, error) {
		if !checked {
			checked = true
			if err := os.Remove(comparison); err != nil {
				t.Fatal(err)
			}
		}
		if s, err := stage.Open(root, "off", "", cache); err == nil {
			t.Error("another run acquired the project lock before publication")
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		} else if !strings.Contains(err.Error(), "lock ") {
			t.Errorf("failed to check the project lock: %v", err)
		}
		return len(data), nil
	})
	var diag bytes.Buffer
	if code := cli.Execute(t.Context(), root, args, writer, &diag); code != 0 || !checked {
		t.Errorf("comparison read again or missing output: %d, %s", code, &diag)
	}
	s, err := stage.Open(root, "off", "", cache)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRunRejectsAnOccupiedReportPathBeforeMeasurement(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/occupied\ngo 1.26\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mjul-report"), []byte("occupied"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	if code := cli.Execute(t.Context(), dir, []string{"run"}, &out, &diag); code != 5 || out.Len() != 0 || !strings.Contains(diag.String(), "report path is not a directory") {
		t.Errorf("occupied path returned %d with output %q and diagnostic %q", code, out.String(), diag.String())
	}
}

func TestRunWithoutTestsReportsEveryCandidateAsUncovered(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GOWORK", "off")
	for name, data := range map[string]string{
		"go.mod": "module example.org/uncovered\ngo 1.26\n",
		"sum.go": "package uncovered\nfunc Sum(a, b int) int { return a+b }\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out, diagnostic bytes.Buffer
	code := cli.Execute(t.Context(), root, []string{"run", "--workers=1", "--format=native"}, &out, &diagnostic)
	if code != 0 || !strings.Contains(out.String(), "(2 mutants)") {
		t.Fatalf("uncovered run exited %d: %s, %s", code, &out, &diagnostic)
	}
	data, err := os.ReadFile(filepath.Join(root, "mjul-report", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var r report.Report
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(); err != nil || r.Interrupted || len(r.Mutants) != 2 || !slices.IsSorted(r.Selection) {
		t.Fatalf("invalid uncovered report: %+v, %v", r, err)
	}
	for _, m := range r.Mutants {
		if m.Verdict != "NoCoverage" || len(m.Tests) != 0 || len(m.Runs) != 0 {
			t.Errorf("uncovered candidate %s was classified as %+v", m.ID, m)
		}
	}
	t.Run("action output", func(t *testing.T) {
		t.Setenv("MJUL_GITHUB_ACTION", "1")
		t.Setenv("GITHUB_WORKSPACE", filepath.Dir(root))
		t.Setenv("GITHUB_STEP_SUMMARY", "")
		var annotations, log bytes.Buffer
		code := cli.Execute(t.Context(), root, []string{"run", "--workers=1", "--format=github"}, &annotations, &log)
		prefix := "::notice file=" + filepath.Base(root) + "/sum.go,"
		if code != 0 || strings.Count(annotations.String(), prefix) != 2 || strings.Contains(annotations.String(), "Mutation score") ||
			!strings.Contains(log.String(), "Mutation score") || strings.Contains(log.String(), "::notice") {
			t.Fatalf("action streams: status %d, declarations %q, log %q", code, annotations.String(), log.String())
		}
	})
	for _, tc := range []struct {
		flags  []string
		writer io.Writer
		code   int
	}{
		{[]string{"--min-score=1"}, io.Discard, 1},
		{[]string{"--compare=missing.json"}, io.Discard, 5},
		{nil, refusedLine{"Mutation score"}, 5},
	} {
		diagnostic.Reset()
		args := append([]string{"run", "--workers=1", "--no-cache"}, tc.flags...)
		if got := cli.Execute(t.Context(), root, args, tc.writer, &diagnostic); got != tc.code || (got == 5) != (diagnostic.Len() > 0) {
			t.Errorf("%v returned %d with %q, want %d", args, got, diagnostic.String(), tc.code)
		}
	}
}

func TestListMeasuresEachWorkspaceMemberAndRejectsUnmatchedInputs(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOWORK", filepath.Join(dir, "go.work"))
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if err := os.WriteFile(filepath.Join(dir, "go.work"), []byte("go 1.26\nuse (\n ./left\n ./right\n)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"left", "right"} {
		member := filepath.Join(dir, name)
		if err := os.Mkdir(member, 0o700); err != nil {
			t.Fatal(err)
		}
		for path, data := range map[string]string{"go.mod": "module example.org/" + name + "\ngo 1.26\n", "value.go": "package " + name + "\nfunc Add(a, b int) int {return a+b}\n"} {
			if err := os.WriteFile(filepath.Join(member, path), []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	var out, diagnostic bytes.Buffer
	if code := cli.Execute(t.Context(), dir, []string{"list"}, &out, &diagnostic); code != 0 || !strings.Contains(out.String(), "left/value.go:") || !strings.Contains(out.String(), "right/value.go:") {
		t.Fatalf("workspace inventory = %d, %q, %q", code, out.String(), diagnostic.String())
	}
	for _, tc := range []struct{ flag, value, message string }{
		{"--include", "absent/*.go", "matched no file"}, {"--mutant", "0000000000000000", "unknown mutant"},
	} {
		diagnostic.Reset()
		if code := cli.Execute(t.Context(), dir, []string{"list", tc.flag, tc.value}, io.Discard, &diagnostic); code != 2 || !strings.Contains(diagnostic.String(), tc.message) {
			t.Errorf("%s %s returned %d, %q", tc.flag, tc.value, code, diagnostic.String())
		}
	}
}

func TestListKeepsTheReasonForEachSuppressionAndRejectsUnusedRules(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	file := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	file("go.mod", "module example.org/suppress\ngo 1.26\n")
	file("add.go", "package sample\nfunc Add(a, b int) int { return a+b } //mjul:ignore arithmetic the inline sum\n")
	file("sub.go", "package sample\nfunc Sub(a, b int) int { return a-b }\n")
	const config = "[[suppress]]\nfiles = ['*.go']\noperators = ['arithmetic']\nreason = 'the configured arithmetic'\n"
	file("mjul.toml", config)
	var out, diagnostic bytes.Buffer
	run := func(args ...string) int {
		out.Reset()
		diagnostic.Reset()
		return cli.Execute(t.Context(), dir, append([]string{"list"}, args...), &out, &diagnostic)
	}
	if code := run(); code != 0 {
		t.Fatalf("listing suppressed operators exited %d: %s", code, &diagnostic)
	}
	var id string
	for line := range strings.SplitSeq(out.String(), "\n") {
		if strings.Contains(line, "add.go:") && strings.Contains(line, "arithmetic/add-to-sub Ignored the inline sum") {
			id, _, _ = strings.Cut(line, " ")
		}
	}
	if id == "" || !strings.Contains(out.String(), "arithmetic/sub-to-add Ignored the configured arithmetic") {
		t.Fatalf("suppressed mutations lack their reasons: %s", &out)
	}
	if code := run("--mutant", id); code != 0 || strings.Count(out.String(), "\n") != 1 || !strings.HasPrefix(out.String(), id+" ") {
		t.Errorf("selected mutant %s returned %d: %s, %s", id, code, &out, &diagnostic)
	}
	if code := run("--include", "sub.go", "--exclude-operator", "return-zero"); code != 0 || strings.Contains(out.String(), "add.go") || strings.Contains(out.String(), "return-zero/") || !strings.Contains(out.String(), "sub.go") {
		t.Errorf("filtered inventory returned %d: %s, %s", code, &out, &diagnostic)
	}
	file("mjul.toml", strings.Replace(config, "*.go", "absent.go", 1))
	if code := run(); code != 2 || !strings.Contains(diagnostic.String(), "unused suppression") {
		t.Errorf("unused configured rule returned %d: %s", code, &diagnostic)
	}
	file("mjul.toml", config)
	file("add.go", "package sample\nfunc Add(a, b int) int { return a+b } //mjul:ignore increment an absent increment\n")
	if code := run(); code != 2 || !strings.Contains(diagnostic.String(), "unused suppression") {
		t.Errorf("unused inline rule returned %d: %s", code, &diagnostic)
	}
}

func TestCommandsReadOneNativeReport(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mjul-report")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	const src = "package p\nvar n = 5\n"
	k, err := identity.NewKey(identity.Fields{Module: "example.org/p", File: "p.go", Start: identity.Position{Line: 2, Column: 9}, End: identity.Position{Line: 2, Column: 10}, Operator: "arithmetic", Variant: "replace", Original: "5", Replacement: "4"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := report.NewMutant(k, "p.go", []byte(src), nil)
	if err != nil {
		t.Fatal(err)
	}
	m.Verdict, m.Reason = "NoCoverage", "no reaching test"
	r := report.Report{SchemaVersion: 1, Shard: "1/1", Outcome: "passed", Threshold: "0.00%", Selection: []string{m.ID}, Mutants: []report.Mutant{m}, Files: map[string]string{"p.go": src}, Skips: []report.Skip{}}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(path, "report.json")
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	summary := filepath.Join(t.TempDir(), "summary.md")
	if err := os.WriteFile(summary, []byte("Earlier step\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_STEP_SUMMARY", summary)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"operators"}, "arithmetic"}, {[]string{"version"}, "mjul"},
		{[]string{"show", m.ID}, "+++ b/p.go"}, {[]string{"explain", m.ID}, m.Reason},
		{[]string{"report", "--format", "stryker,html,markdown,sarif", "--compare", file}, "unchanged"},
		{[]string{"report", "--format", "github"}, "::notice file=p.go,line=2,col=9::NoCoverage"},
		{[]string{"merge", "--output", filepath.Join(dir, "merged.json"), file}, "1 mutant"},
	} {
		var out, diagnostics bytes.Buffer
		code := cli.Execute(t.Context(), dir, tc.args, &out, &diagnostics)
		if code != 0 || !strings.Contains(out.String(), tc.want) {
			t.Errorf("%v: %d, %s, %s", tc.args, code, out.String(), diagnostics.String())
		}
	}
	merged, err := os.ReadFile(filepath.Join(dir, "merged.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved report.Report
	if err := json.Unmarshal(merged, &saved); err != nil {
		t.Fatal(err)
	}
	if err := saved.Validate(); err != nil || len(saved.Mutants) != 1 || saved.Mutants[0].ID != m.ID {
		t.Fatalf("wrong custom merge output: %v, %v", saved.Selection, err)
	}
	text, err := os.ReadFile(summary)
	if err != nil || !strings.HasPrefix(string(text), "Earlier step\n") || strings.Count(string(text), "| NoCoverage | 1 |") != 1 {
		t.Errorf("GitHub job summary = %q, %v", text, err)
	}
	t.Setenv("GITHUB_STEP_SUMMARY", dir)
	var diagnostics bytes.Buffer
	if code := cli.Execute(t.Context(), dir, []string{"report", "--format", "github"}, io.Discard, &diagnostics); code != 5 || !strings.Contains(diagnostics.String(), dir) {
		t.Errorf("an unwritable job summary exited %d with %q", code, diagnostics.String())
	}
	for _, name := range []string{"stryker.json", "index.html", "summary.md", "report.sarif"} {
		if _, err := os.Stat(filepath.Join(path, name)); err != nil {
			t.Error(err)
		}
	}
}
