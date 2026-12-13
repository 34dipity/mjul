package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/P4suta/mjul/internal/core/catalog"
	coreoutcome "github.com/P4suta/mjul/internal/core/outcome"
	"github.com/P4suta/mjul/internal/core/verdict"
)

func renderedPage(t *testing.T, name string) string {
	t.Helper()
	for _, p := range referencePages() {
		if p.path == "docs/reference/"+name {
			return string(p.content)
		}
	}
	t.Fatalf("no page %s among %v", name, referencePages())
	return ""
}

func TestReferencePagesHaveDistinctPathsUnderTheReferenceDirectory(t *testing.T) {
	var paths []string
	for _, p := range referencePages() {
		if !strings.HasPrefix(p.path, "docs/reference/") || !strings.HasSuffix(p.path, ".md") || !bytes.HasSuffix(p.content, []byte("\n")) {
			t.Errorf("page %s is outside docs/reference or lacks a final newline", p.path)
		}
		paths = append(paths, p.path)
	}
	slices.Sort(paths)
	if len(slices.Compact(paths)) != 3 {
		t.Errorf("pages = %q", paths)
	}
}

func TestTheOperatorPageListsEveryOperatorAndVariantWithEscapedPipes(t *testing.T) {
	page := renderedPage(t, "operators.md")
	for _, o := range catalog.Operators() {
		row := fmt.Sprintf("| `%s` | `%s` | %s |", o, o.Profile(), o.Description())
		if !strings.Contains(page, row+"\n") {
			t.Errorf("the operator page lacks the row %q", row)
		}
		if !strings.Contains(page, fmt.Sprintf("\n## `%s`\n", o)) {
			t.Errorf("the operator page lacks a section for %s", o)
		}
	}
	for _, row := range []string{
		"| `or-to-and` | `a \\|\\| b` | `a && b` |",
		"| `and-to-or` | `a & b` | `a \\| b` |",
		"| `delete` | `f(x)` | deleted |",
	} {
		if !strings.Contains(page, row+"\n") {
			t.Errorf("the operator page lacks the row %q", row)
		}
	}
}

func TestTheVerdictAndExitStatusPagesListEveryValue(t *testing.T) {
	verdicts := renderedPage(t, "verdicts.md")
	for _, v := range verdict.All() {
		row := fmt.Sprintf("| `%s` | %s | `%s` | %s |", v, v.Description(), v.StrykerStatus(), v.Bucket())
		if !strings.Contains(verdicts, row+"\n") {
			t.Errorf("the verdict page lacks the row %q", row)
		}
	}
	statuses := renderedPage(t, "exit-statuses.md")
	for _, o := range coreoutcome.All() {
		row := fmt.Sprintf("| %d | %s | %s |", o.ExitStatus(), o, o.Description())
		if !strings.Contains(statuses, row+"\n") {
			t.Errorf("the exit status page lacks the row %q", row)
		}
	}
}

func referenceRules(t *testing.T, root string) []string {
	t.Helper()
	result := checkReference(environment{root: root, repository: root}, nil)
	if result.failure != nil {
		t.Fatalf("checkReference: %v", result.failure)
	}
	return rules(result.findings)
}

func TestGeneratedPagesPassTheGateUntilAPageDrifts(t *testing.T) {
	root := t.TempDir()
	var stdout, stderr bytes.Buffer
	c := console{out: &output{w: &stdout}, err: &output{w: &stderr}}
	if status := runGenerate(environment{root: root, repository: root}, c); status != statusClean {
		t.Fatalf("runGenerate = %d: %s", status, stderr.String())
	}
	for _, page := range referencePages() {
		if !strings.Contains(stdout.String(), "wrote "+page.path+"\n") {
			t.Errorf("missing generated page %q in %q", page.path, stdout.String())
		}
	}
	if got := referenceRules(t, root); len(got) != 0 {
		t.Fatalf("freshly generated pages drew %q", got)
	}
	dir := filepath.Join(root, "docs", "reference")
	if err := os.WriteFile(filepath.Join(dir, "operators.md"), []byte("# Operators\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "verdicts.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "flags.md"), []byte("# Flags\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := referenceRules(t, root)
	slices.Sort(got)
	if !slices.Equal(got, []string{"missing", "stale", "unowned"}) {
		t.Errorf("drifted pages drew %q", got)
	}
	if status := runGenerate(environment{root: root, repository: root}, c); status != statusClean {
		t.Fatalf("runGenerate = %d: %s", status, stderr.String())
	}
	if got := referenceRules(t, root); !slices.Equal(got, []string{"unowned"}) {
		t.Errorf("regenerated pages drew %q, want only the unowned page", got)
	}
}

func TestReferenceReadFailuresAreReportedAsToolErrors(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, filepath.FromSlash(referenceDir))
	check := func(root string) {
		t.Helper()
		result := checkReference(environment{root: root}, nil)
		if result.failure == nil || len(result.findings) != 0 {
			t.Errorf("unreadable references reported %+v", result)
		}
	}
	check(root + "\x00")
	if err := os.MkdirAll(filepath.Join(dir, "not-a-page"), 0o755); err != nil {
		t.Fatal(err)
	}
	check(root)
}

func TestGenerationReportsDirectoryAndPageWriteFailures(t *testing.T) {
	for _, block := range []string{referenceDir, referencePages()[0].path} {
		root := t.TempDir()
		dest := filepath.Join(root, filepath.FromSlash(block))
		if block == referenceDir {
			if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dest, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		} else if err := os.MkdirAll(dest, 0o700); err != nil {
			t.Fatal(err)
		}
		var out, diag bytes.Buffer
		c := console{out: &output{w: &out}, err: &output{w: &diag}}
		if code := runGenerate(environment{root: root}, c); code != statusFailure || out.Len() != 0 || !strings.Contains(diag.String(), dest+":") {
			t.Errorf("blocked %q: %d, %q, %q", block, code, out.String(), diag.String())
		}
	}
}
