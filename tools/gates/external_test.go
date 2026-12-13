package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestExternalGatesDistinguishDiagnosticsFromAnIncompleteScan(t *testing.T) {
	bin := t.TempDir()
	source := filepath.Join(bin, "responder.go")
	const responder = `package main

import (
	"fmt"
	"os"
	"strconv"
)

func main() {
	for _, arg := range os.Args[1:] {
		if arg == "" {
			fmt.Fprint(os.Stderr, "unexpected empty argument")
			os.Exit(9)
		}
	}
	fmt.Fprint(os.Stderr, os.Getenv("MJUL_TEST_DIAGNOSTICS"))
	fmt.Print(os.Getenv("MJUL_TEST_FINDINGS"))
	code, _ := strconv.Atoi(os.Getenv("MJUL_TEST_TOOL_EXIT"))
	os.Exit(code)
}
`
	if err := os.WriteFile(source, []byte(responder), 0o600); err != nil {
		t.Fatal(err)
	}
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	program := filepath.Join(bin, "responder"+suffix)
	build := exec.CommandContext(t.Context(), "go", "build", "-o", program, source)
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build diagnostic responder: %v\n%s", err, output)
	}
	for _, name := range []string{"go", "golangci-lint", "govulncheck", "shellcheck", "actionlint", "zizmor", "gitleaks", "ocomment"} {
		if err := os.Link(program, filepath.Join(bin, name+suffix)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	root := t.TempDir()
	for _, name := range []string{"input.go", ".ocomment.toml"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := environment{root: root, repository: root}
	run := func(check func(environment, []string) outcome, status, data string) outcome {
		t.Helper()
		t.Setenv("MJUL_TEST_TOOL_EXIT", status)
		t.Setenv("MJUL_TEST_FINDINGS", data)
		return check(env, []string{"input.go"})
	}
	for _, tool := range []struct {
		name  string
		check func(environment, []string) outcome
	}{
		{"go vet", checkVet}, {"golangci-lint", checkLint}, {"govulncheck", checkVulnerabilities},
		{"actionlint", checkWorkflowSyntax}, {"zizmor", checkWorkflowSecurity}, {"gitleaks", checkSecrets}, {"ocomment", checkComments},
	} {
		for _, bad := range [][2]string{{"7", ""}, {"0", "malformed tool output"}} {
			got := run(tool.check, bad[0], bad[1])
			if got.failure == nil || !strings.Contains(got.failure.Error(), tool.name) || len(got.findings) != 0 ||
				bad[0] == "7" && !strings.Contains(got.failure.Error(), "exited 7") {
				t.Errorf("%s with exit %s and %q = %+v", tool.name, bad[0], bad[1], got)
			}
		}
	}
	t.Setenv("MJUL_TEST_DIAGNOSTICS", `{"p":{"printf":[{"posn":"p.go:2:3","message":"missing argument"}]}}`)
	if got := run(checkVet, "0", " "); got.failure != nil || !slices.Equal(got.findings, []finding{{"printf", "p.go", 2, "missing argument"}}) {
		t.Errorf("go vet diagnostics on stderr: %+v", got)
	}
	if got := run(checkVulnerabilities, "0", ""); got.failure != nil {
		t.Errorf("default database: %v", got.failure)
	}
	t.Setenv("MJUL_TEST_DIAGNOSTICS", "")
	if got := run(checkWorkflowSyntax, "7", `[{"kind":"syntax-check","message":"partial result"}]`); got.failure == nil || !strings.Contains(got.failure.Error(), "exited 7") || len(got.findings) != 0 {
		t.Errorf("accepted partial diagnostics after actionlint failed: %+v", got)
	}
	for _, tool := range []struct {
		name, empty string
		check       func(environment, []string) outcome
	}{{"actionlint", "[]", checkWorkflowSyntax}, {"ocomment", "{}", checkComments}} {
		got := run(tool.check, "1", tool.empty)
		if got.failure == nil || !strings.Contains(got.failure.Error(), tool.name) {
			t.Errorf("%s accepted an unsuccessful check with no findings: %+v", tool.name, got)
		}
	}
	const workflow = `[{"ident":"rule","desc":"problem","locations":[
		{"symbolic":{"kind":"Secondary","annotation":"secondary"}},
		{"symbolic":{"kind":"Primary","annotation":"first","key":{"Local":{"verbatim_path":"workflow.yml"}}},"concrete":{"location":{"start_point":{"row":4}}}},
		{"symbolic":{"kind":"Primary","annotation":"later"}}]},
		{"ident":"remote","desc":"another","locations":[{"symbolic":{"kind":"Primary","annotation":"external"}}]}]`
	want := []finding{{"rule", "workflow.yml", 5, "problem: first"}, {"remote", "", 1, "another: external"}}
	if got := run(checkWorkflowSecurity, "0", workflow); got.failure != nil || !slices.Equal(got.findings, want) {
		t.Errorf("workflow diagnostic locations = %+v, want %v", got, want)
	}
	const comments = `{"files":[{"path":"a.go","changed":true},{"path":"b.go","changed":true},{"path":"c.go","changed":false}],
		"decisions":[{"decision":"clarify","instruction":"Explain the constraint","findings":[{"path":"a.go","line":3,"old":[" a","comment "]}]}]}`
	want = []finding{{"clarify", "a.go", 3, "Explain the constraint: a comment"}, {"style", "b.go", 0, "ocomment fix --tidy rewrites a comment in this file"}}
	if got := run(checkComments, "1", comments); got.failure != nil || !slices.Equal(got.findings, want) {
		t.Errorf("comment diagnostics = %+v, want %v", got, want)
	}
}
