package main

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type finding struct {
	rule    string
	path    string
	line    int
	message string
}

func (f finding) String() string {
	location := f.path
	if f.line > 0 {
		location += ":" + strconv.Itoa(f.line)
	}
	return location + ": " + f.rule + ": " + f.message
}

type outcome struct {
	findings []finding
	failure  error
	checked  int
}

type environment struct {
	root                  string
	repository            string
	vulnerabilityDatabase string
}

type gate struct {
	name   string
	covers func(path string) bool
	check  func(env environment, paths []string) outcome

	acceptsRepository bool
}

type step struct {
	gate    gate
	targets []string
}

const fixtureRoot = "tools/gates/testdata/"

func allGates() []gate {
	return []gate{
		{name: "gofmt", covers: isGoSource, check: checkGofmt},
		{name: "vet", check: checkVet},
		{name: "lint", check: checkLint},
		{name: "vulnerabilities", check: checkVulnerabilities},
		{name: "adr", covers: isRecord, check: checkRecords},
		{name: "comments", covers: anyFile, check: checkComments},
		{name: "workflow-syntax", covers: isWorkflow, check: checkWorkflowSyntax},
		{name: "workflow-security", covers: isWorkflowOrAction, check: checkWorkflowSecurity},
		{name: "secrets", covers: anyFile, check: checkSecrets},
		{name: "reference", check: checkReference, acceptsRepository: true},
	}
}

func anyFile(string) bool { return true }

func isGoSource(p string) bool { return strings.HasSuffix(p, ".go") }

func isRecord(p string) bool {
	return path.Dir(p) == "docs/adr" && strings.HasSuffix(p, ".md") && path.Base(p) != "README.md"
}

func isWorkflow(p string) bool {
	return path.Dir(p) == ".github/workflows" && (strings.HasSuffix(p, ".yml") || strings.HasSuffix(p, ".yaml"))
}

func isWorkflowOrAction(p string) bool {
	return isWorkflow(p) || p == "action.yml" || p == "action.yaml"
}

func selectTargets(g gate, paths []string) []string {
	own := fixtureRoot + g.name + "/rejected/"
	var targets []string
	for _, p := range paths {
		if g.covers(p) && !strings.HasPrefix(p, own) {
			targets = append(targets, p)
		}
	}
	return targets
}

func planStaged(gates []gate, paths []string) []step {
	var steps []step
	for _, g := range gates {
		if g.covers == nil {
			continue
		}
		if targets := selectTargets(g, paths); len(targets) > 0 {
			steps = append(steps, step{gate: g, targets: targets})
		}
	}
	return steps
}

func checkWhole(env environment, g gate) outcome {
	if g.covers == nil {
		return g.check(env, nil)
	}
	files, err := listFiles(env.root)
	if err != nil {
		return outcome{failure: err}
	}
	targets := selectTargets(g, files)
	if len(targets) == 0 {
		return outcome{failure: fmt.Errorf("found no file to check under %s", env.root)}
	}
	o := g.check(env, targets)
	o.checked = len(targets)
	return o
}

func listFiles(root string) ([]string, error) {
	listed, err := runTool(root, nil, "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	if listed.exit != 0 {
		return nil, listed.unexpected("git ls-files")
	}
	var files []string
	for _, p := range strings.Split(string(listed.stdout), "\x00") {
		if p == "" {
			continue
		}
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p)))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.Mode().IsRegular() {
			files = append(files, p)
		}
	}
	slices.Sort(files)
	return slices.Compact(files), nil
}

type toolResult struct {
	stdout []byte
	stderr []byte
	exit   int
}

func (r toolResult) unexpected(name string) error {
	detail := strings.TrimSpace(string(r.stderr))
	if detail == "" {
		detail = strings.TrimSpace(string(r.stdout))
	}
	return fmt.Errorf("%s exited %d: %s", name, r.exit, detail)
}

func runTool(dir string, extraEnv []string, name string, args ...string) (toolResult, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), extraEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	result := toolResult{stdout: stdout.Bytes(), stderr: stderr.Bytes()}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exitErr):
		result.exit = exitErr.ExitCode()
	default:
		return result, fmt.Errorf("start %s: %w", name, err)
	}
	return result, nil
}

func relativeTo(root, p string) string {
	if !filepath.IsAbs(p) {
		return filepath.ToSlash(p)
	}
	for _, base := range []string{root, resolved(root)} {
		if rel, err := filepath.Rel(base, p); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(p)
}

func resolved(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}

func sortFindings(findings []finding) []finding {
	sorted := slices.Clone(findings)
	slices.SortFunc(sorted, func(a, b finding) int {
		return cmp.Or(cmp.Compare(a.path, b.path), cmp.Compare(a.line, b.line), cmp.Compare(a.rule, b.rule), cmp.Compare(a.message, b.message))
	})
	return slices.CompactFunc(sorted, func(a, b finding) bool { return a == b })
}

func withScratch(prefix string, use func(dir string) outcome) outcome {
	created, err := os.MkdirTemp("", prefix)
	if err != nil {
		return outcome{failure: err}
	}
	dir, err := filepath.EvalSymlinks(created)
	if err != nil {
		return outcome{failure: err}
	}
	o := use(dir)
	if err := os.RemoveAll(dir); err != nil && o.failure == nil {
		o.failure = err
	}
	return o
}
