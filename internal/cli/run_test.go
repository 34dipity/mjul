//go:build e2e

package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/P4suta/mjul/internal/cli"
	"github.com/P4suta/mjul/internal/core/report"
)

func TestRunStillChecksTheBaselineWhenThereAreNoGuards(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	for name, source := range map[string]string{
		"go.mod": "module example.org/fixed\ngo 1.26\n", "fixed.go": "package fixed\nconst Number = 7\n",
		"fixed_test.go": "package fixed\nimport \"testing\"\nfunc TestNumber(t *testing.T) { if Number != 7 { t.Fatal(Number) } }\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out, diagnostic bytes.Buffer
	if code := cli.Execute(t.Context(), dir, []string{"run"}, &out, &diagnostic); code != 0 || !strings.Contains(out.String(), "(0 mutants)") {
		t.Fatalf("empty selection = %d, %q, %q", code, out.String(), diagnostic.String())
	}
	if err := os.WriteFile(filepath.Join(dir, "fixed_test.go"), []byte("package fixed\nimport \"testing\"\nfunc TestNumber(t *testing.T) { t.Fatal(Number) }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := cli.Execute(t.Context(), dir, []string{"run"}, &out, &diagnostic); code != 3 {
		t.Errorf("failing unmodified test with no guards = %d, %q", code, diagnostic.String())
	}
}

func TestRunMeasuresCodeReachedOnlyByAnExternalTestPackage(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	for name, source := range map[string]string{
		"go.mod":  "module example.org/calc\ngo 1.26\n",
		"calc.go": "package calc\nfunc Add(a, b int) int { return a + b }\n",
		"public_test.go": `package calc_test
import ("testing"; "example.org/calc")
const len = 3
func TestAdd(t *testing.T) { if got := calc.Add(2, 1); got != len { t.Fatal(got) } }
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out, diagnostic bytes.Buffer
	if code := cli.Execute(t.Context(), dir, []string{"run", "--operator=arithmetic"}, &out, &diagnostic); code != 0 {
		t.Fatalf("run exited %d: %s", code, diagnostic.String())
	}
	data, err := os.ReadFile(filepath.Join(dir, "mjul-report", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var r report.Report
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	for _, m := range r.Mutants {
		if m.Key.Operator == "arithmetic" && m.Verdict == "Killed" && len(m.Runs) == 1 && m.Runs[0].Witness && strings.HasSuffix(m.Runs[0].Test, ".TestAdd") {
			return
		}
	}
	t.Errorf("the external test did not kill Add's arithmetic mutant: %s", out.String())
}

func TestRunReadsSuccessfulTestEventsAfterLargeLogs(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	for name, source := range map[string]string{
		"go.mod":   "module example.org/verbose\ngo 1.26\n",
		"ready.go": "package verbose\nfunc Ready() bool { return true }\n",
		"ready_test.go": `package verbose
import ("fmt"; "strings"; "testing")
func TestVerbose(t *testing.T) {
	line := strings.Repeat("x", 1024)
	for range 8200 { fmt.Println(line) }
}
func TestReady(t *testing.T) { if !Ready() { t.Fatal("ready") } }
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out, diagnostic bytes.Buffer
	if code := cli.Execute(t.Context(), dir, []string{"run", "--workers=1"}, &out, &diagnostic); code != 0 {
		t.Fatalf("verbose test run exited %d: %s", code, diagnostic.String())
	}
	file, err := os.ReadFile(filepath.Join(dir, "mjul-report", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var r report.Report
	if err := json.Unmarshal(file, &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Mutants) == 0 {
		t.Fatal("no mutants reported for Ready")
	}
	for _, m := range r.Mutants {
		if m.Verdict != "Killed" || len(m.Tests) != 2 || m.Tests[0] != "example.org/verbose.TestReady" || m.Tests[1] != "example.org/verbose (package)" || len(m.Runs) != 1 || !m.Runs[0].Witness {
			t.Fatalf("missing the reaching test after the log output: %+v", m)
		}
	}
}

func TestRunReportsSurvivingPatchesAndOnlyTheTestsThatReachedThem(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	files := map[string]string{
		"go.mod":       "module example.org/sample\ngo 1.26\n",
		"sign.go":      "package sample\nfunc Positive(x int) bool { return x > 0 }\nfunc Idle(x int) int { return x+1 }\n",
		"sign_test.go": "package sample\nimport \"testing\"\nfunc TestPositive(t *testing.T) { if !Positive(1) { t.Fatal(1) } }\nfunc TestUnrelated(t *testing.T) {}\n",
	}
	before := map[string]os.FileInfo{}
	for name, src := range files {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(src), 0o640); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		before[name] = info
	}
	var stdout, stderr bytes.Buffer
	if code := cli.Execute(t.Context(), dir, []string{"run"}, &stdout, &stderr); code != 0 {
		t.Fatalf("mjul run exited %d: %s\n%s", code, stderr.String(), stdout.String())
	}
	output := stdout.String()
	if !strings.HasPrefix(output, "Survived ") || !strings.Contains(output, "+++ b/sign.go") || !strings.Contains(output, "TestPositive") || !strings.Contains(output, "mjul run --mutant") {
		t.Errorf("survivor output:\n%s", output)
	}
	data, err := os.ReadFile(filepath.Join(dir, "mjul-report", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Mutants []struct {
			ID, Verdict string
			Tests       []string
			Runs        []struct{ Witness bool }
		}
	}
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, m := range report.Mutants {
		seen[m.Verdict]++
		if m.Verdict == "Killed" || m.Verdict == "Survived" {
			if len(m.Runs) == 0 || !m.Runs[len(m.Runs)-1].Witness || len(m.Tests) != 2 || !strings.HasSuffix(m.Tests[0], "TestPositive") || m.Tests[1] != "example.org/sample (package)" {
				t.Errorf("activation or selection missing for %+v", m)
			}
		}
	}
	if seen["Killed"] == 0 || seen["Survived"] == 0 || seen["NoCoverage"] == 0 {
		t.Fatalf("verdicts = %v", seen)
	}
	for name, src := range files {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		content, err := os.ReadFile(path)
		if err != nil || string(content) != src || !info.ModTime().Equal(before[name].ModTime()) || info.Mode() != before[name].Mode() {
			t.Errorf("input changed: %s", name)
		}
	}
}

func TestResumeAndShardMergeKeepMeasuredVerdicts(t *testing.T) {
	dir, records := t.TempDir(), t.TempDir()
	t.Setenv("GOWORK", "off")
	write := func(file, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.org/resume\ngo 1.26\n")
	write("count.go", "package sample\nfunc Count(n int) int { return n + 1 }\n")
	test := `package sample
import ("testing"; "time")
func TestCount(t *testing.T) {
	time.Sleep(250 * time.Millisecond)
	if Count(1) != 2 { t.Fatal(1) }
}
`
	write("count_test.go", test)
	if err := os.Mkdir(filepath.Join(dir, "mjul-report"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) report.Report {
		t.Helper()
		if args[0] == "run" {
			args = append(args, "--timeout=1s")
		}
		var out, diagnostics bytes.Buffer
		if code := cli.Execute(t.Context(), dir, args, &out, &diagnostics); code != 0 {
			t.Fatalf("%v exited %d: %s", args, code, diagnostics.String())
		}
		data, err := os.ReadFile(filepath.Join(dir, "mjul-report", "report.json"))
		if err != nil {
			t.Fatal(err)
		}
		var r report.Report
		if err := json.Unmarshal(data, &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	full := run("run", "--workers", "1", "--no-cache")
	resumed := run("run", "--workers", "1", "--no-cache", "--resume")
	if len(resumed.Mutants) == 0 || len(resumed.Mutants) != len(full.Mutants) {
		t.Fatalf("mutants before and after resume: %d, %d", len(full.Mutants), len(resumed.Mutants))
	}
	for i, m := range resumed.Mutants {
		if !m.Reused || len(m.Runs) == 0 || m.Runs[0].LimitNanos != 1_000_000_000 {
			t.Errorf("the matching journal did not restore %s with its configured time limit: first %+v, second %+v", m.ID, full.Mutants[i].Runs, m.Runs)
		}
	}
	var inputs []string
	for i, part := range []string{"1/2", "2/2"} {
		r := run("run", "--workers", "1", "--shard", part)
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(records, []string{"first.json", "second.json"}[i])
		if err := os.WriteFile(file, data, 0o600); err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, file)
	}
	merged := run(append([]string{"merge"}, inputs...)...)
	if len(merged.Mutants) != len(full.Mutants) {
		t.Fatalf("merged %d mutants, want %d", len(merged.Mutants), len(full.Mutants))
	}
	for i, m := range full.Mutants {
		if merged.Mutants[i].ID != m.ID || merged.Mutants[i].Verdict != m.Verdict {
			t.Errorf("merged result for %s differs", m.ID)
		}
	}
	write("count_test.go", strings.Replace(test, "!= 2", "< 0", 1))
	changed := run("run", "--workers", "1", "--resume")
	for _, m := range changed.Mutants {
		if m.Reused {
			t.Errorf("changed tests reused the verdict for %s", m.ID)
		}
	}
}

func TestRunConfirmsTimeoutWithTwiceTheLimitAndBothWitnesses(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	for name, src := range map[string]string{
		"go.mod":       "module example.org/slow\ngo 1.26\n",
		"slow.go":      "package slow\nfunc Positive(n int) bool { return n > 0 }\n",
		"slow_test.go": "package slow\nimport (\"testing\"; \"time\")\nfunc TestPositive(t *testing.T) { if !Positive(1) { time.Sleep(4*time.Second) } }\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var stdout, stderr bytes.Buffer
	if code := cli.Execute(t.Context(), dir, []string{"run", "--workers", "1", "--timeout", "1s"}, &stdout, &stderr); code != 0 {
		t.Fatalf("run exited %d: %s", code, stderr.String())
	}
	data, err := os.ReadFile(filepath.Join(dir, "mjul-report", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var r report.Report
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	for _, m := range r.Mutants {
		if m.Verdict == "Timeout" {
			if len(m.Runs) != 2 || !m.Runs[0].Timeout || !m.Runs[1].Timeout || !m.Runs[0].Witness || !m.Runs[1].Witness || m.Runs[1].LimitNanos != 2*m.Runs[0].LimitNanos {
				t.Fatalf("unexpected timeout confirmation: %+v", m.Runs)
			}
			return
		}
	}
	t.Fatalf("no witnessed timeout among %d mutants", len(r.Mutants))
}
