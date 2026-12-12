//go:build e2e

package cli_test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/P4suta/mjul/internal/core/report"
)

func TestActionKeepsDiagnosticsOutOfAnnotationsAndHonorsProjectThreshold(t *testing.T) {
	bash := "bash"
	if runtime.GOOS == "windows" {
		root, err := exec.CommandContext(t.Context(), "git", "--exec-path").Output()
		if err != nil {
			t.Fatal(err)
		}
		bash = filepath.Join(strings.TrimSpace(string(root)), "../../..", "bin", "bash.exe")
	}
	if _, err := exec.LookPath(bash); err != nil {
		t.Skipf("the composite action requires Bash: %v", err)
	}
	action, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(action, "action.yml"))
	if err != nil {
		t.Fatal(err)
	}
	inputs, script, ok := strings.Cut(string(data), "      run: |\n")
	if !ok {
		t.Fatal("missing composite action script")
	}
	_, score, ok := strings.Cut(inputs, "  min-score:\n")
	if !ok || !strings.Contains(score, "    default: \"\"\n") {
		t.Error("the action overrides a missing score")
	}
	work := t.TempDir()
	project := filepath.Join(work, "services", "api,one")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(project, path), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.org/sample\ngo 1.26\n")
	write("mjul.toml", "min-score = \"100\"\nworkers = 1\n")
	write("sign.go", "package sample\nfunc Sign(n int) bool { return n > 0 }\n")
	write("sign_test.go", "package sample\nimport \"testing\"\nfunc TestSign(t *testing.T) { if !Sign(2) { t.Fatal(2) } }\n")
	temp := t.TempDir()
	t.Setenv("GITHUB_WORKSPACE", filepath.ToSlash(work))
	t.Setenv("GITHUB_ACTION_PATH", filepath.ToSlash(action))
	t.Setenv("GITHUB_STEP_SUMMARY", filepath.ToSlash(filepath.Join(work, "summary.md")))
	t.Setenv("RUNNER_TEMP", filepath.ToSlash(temp))
	t.Setenv("MJUL_DIRECTORY", "services/api,one")
	t.Setenv("MJUL_SINCE", "")
	t.Setenv("GOWORK", "off")
	markers := map[string]bool{}
	run := func(score string, status int) (string, string) {
		t.Helper()
		t.Setenv("MJUL_MIN_SCORE", score)
		cmd := exec.CommandContext(t.Context(), bash, "--noprofile", "--norc", "-eo", "pipefail", "-c", script)
		cmd.Dir = work
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			t.Fatal(err)
		}
		if cmd.ProcessState.ExitCode() != status {
			t.Errorf("score %q: exit %v, want %d, output %.600s", score, err, status, out)
		}
		lines := strings.ReplaceAll(string(out), "\r\n", "\n")
		first, rest, _ := strings.Cut(lines, "\n")
		marker, found := strings.CutPrefix(first, "::stop-commands::")
		log, annotations, resumed := strings.Cut(rest, "::"+marker+"::\n")
		if !found || len(marker) < 16 || markers[marker] || !resumed {
			t.Errorf("unexpected diagnostic boundary: %.400s", lines)
		}
		markers[marker] = true
		if files, err := os.ReadDir(temp); err != nil || len(files) > 0 {
			t.Errorf("action left temporary files: %v, %v", files, err)
		}
		return log, annotations
	}
	for _, tc := range []struct {
		score  string
		status int
	}{{"", 1}, {"0", 0}} {
		log, annotations := run(tc.score, tc.status)
		if !strings.Contains(log, "Mutation score") || !strings.Contains(annotations, "::warning file=services/api%2Cone/sign.go,line=2,") || strings.Contains(annotations, "Mutation score") {
			t.Errorf("unexpected log %.400s and annotations %.400s", log, annotations)
		}
		data, err := os.ReadFile(filepath.Join(project, "mjul-report", "report.json"))
		if err != nil {
			t.Fatal(err)
		}
		var r report.Report
		if err := json.Unmarshal(data, &r); err != nil || len(r.Files) != 1 || r.Files["sign.go"] == "" {
			t.Errorf("project paths changed: %v, %v", r.Files, err)
		}
	}
	write("sign_test.go", "package sample\nimport \"testing\"\nfunc TestSign(t *testing.T) { t.Fatal(\"diagnostic\\n::notice::test output\") }\n")
	log, annotations := run("", 3)
	if !strings.Contains(log, "::notice::test output") || strings.TrimSpace(annotations) != "" {
		t.Errorf("unexpected failure log %.400s and annotations %.400s", log, annotations)
	}
}
