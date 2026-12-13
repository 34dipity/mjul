package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

var goEnvironment = []string{"GOWORK=off", "GOFLAGS="}

const testTierTags = "e2e,soundness"

func checkVet(env environment, _ []string) outcome {
	vet, err := runTool(env.root, goEnvironment, "go", "vet", "-json", "-tags="+testTierTags, "./...")
	if err != nil {
		return outcome{failure: err}
	}
	if vet.exit != 0 {
		return outcome{failure: vet.unexpected("go vet")}
	}
	report := vet.stdout
	if len(bytes.TrimSpace(report)) == 0 {
		report = vet.stderr
	}
	findings, err := parseVet(env.root, report)
	if err != nil {
		return outcome{failure: err}
	}
	return outcome{findings: findings}
}

func parseVet(root string, output []byte) ([]finding, error) {
	var kept bytes.Buffer
	for line := range bytes.Lines(output) {
		if !bytes.HasPrefix(line, []byte("#")) {
			kept.Write(line)
		}
	}
	var findings []finding
	decoder := json.NewDecoder(&kept)
	for {
		var report map[string]map[string]json.RawMessage
		err := decoder.Decode(&report)
		if errors.Is(err, io.EOF) {
			return findings, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read go vet output: %w", err)
		}
		for pkg, analyzers := range report {
			for analyzer, raw := range analyzers {
				var diagnostics []struct {
					Posn    string `json:"posn"`
					Message string `json:"message"`
				}
				if err := json.Unmarshal(raw, &diagnostics); err != nil {
					return nil, fmt.Errorf("go vet could not analyze %s with %s: %s", pkg, analyzer, raw)
				}
				for _, d := range diagnostics {
					file, line := splitPosition(d.Posn)
					findings = append(findings, finding{rule: analyzer, path: relativeTo(root, file), line: line, message: d.Message})
				}
			}
		}
	}
}

func splitPosition(position string) (string, int) {
	rest := position
	for range 2 {
		i := strings.LastIndex(rest, ":")
		if i < 0 {
			break
		}
		if _, err := strconv.Atoi(rest[i+1:]); err != nil {
			break
		}
		rest = rest[:i]
	}
	tail := strings.TrimPrefix(position[len(rest):], ":")
	lineText, _, _ := strings.Cut(tail, ":")
	line, _ := strconv.Atoi(lineText)
	return rest, line
}

func checkLint(env environment, _ []string) outcome {
	lint, err := runTool(env.root, goEnvironment, "golangci-lint", "run",
		"--config", filepath.Join(env.repository, ".golangci.yml"),
		"--build-tags", testTierTags,
		"--output.json.path", "stdout",
		"--show-stats=false",
		"--issues-exit-code", "0",
		"./...")
	if err != nil {
		return outcome{failure: err}
	}
	if lint.exit != 0 {
		return outcome{failure: lint.unexpected("golangci-lint")}
	}
	var parsed struct {
		Issues []struct {
			FromLinter string `json:"FromLinter"`
			Text       string `json:"Text"`
			Pos        struct {
				Filename string `json:"Filename"`
				Line     int    `json:"Line"`
			} `json:"Pos"`
		} `json:"Issues"`
	}
	if err := json.Unmarshal(lint.stdout, &parsed); err != nil {
		return outcome{failure: fmt.Errorf("read golangci-lint output: %w", err)}
	}
	var o outcome
	for _, issue := range parsed.Issues {
		o.findings = append(o.findings, finding{rule: issue.FromLinter, path: relativeTo(env.root, issue.Pos.Filename), line: issue.Pos.Line, message: issue.Text})
	}
	return o
}

func checkVulnerabilities(env environment, _ []string) outcome {
	args := []string{"-format", "json"}
	if env.vulnerabilityDatabase != "" {
		args = append(args, "-db", env.vulnerabilityDatabase)
	}
	args = append(args, "./...")
	scan, err := runTool(env.root, goEnvironment, "govulncheck", args...)
	if err != nil {
		return outcome{failure: err}
	}
	if scan.exit != 0 {
		return outcome{failure: scan.unexpected("govulncheck")}
	}
	findings, err := parseVulnerabilities(env.root, scan.stdout)
	if err != nil {
		return outcome{failure: err}
	}
	return outcome{findings: findings}
}

type vulnerabilityFrame struct {
	Package  string `json:"package"`
	Function string `json:"function"`
	Receiver string `json:"receiver"`
	Position *struct {
		Filename string `json:"filename"`
		Line     int    `json:"line"`
	} `json:"position"`
}

func parseVulnerabilities(root string, output []byte) ([]finding, error) {
	summaries := map[string]string{}
	reported := map[string]bool{}
	var findings []finding
	decoder := json.NewDecoder(bytes.NewReader(output))
	for {
		var message struct {
			OSV *struct {
				ID      string `json:"id"`
				Summary string `json:"summary"`
			} `json:"osv"`
			Finding *struct {
				OSV   string               `json:"osv"`
				Trace []vulnerabilityFrame `json:"trace"`
			} `json:"finding"`
		}
		err := decoder.Decode(&message)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read govulncheck output: %w", err)
		}
		if message.OSV != nil {
			summaries[message.OSV.ID] = message.OSV.Summary
		}
		f := message.Finding
		if f == nil || len(f.Trace) == 0 || f.Trace[0].Function == "" || reported[f.OSV] {
			continue
		}
		reported[f.OSV] = true
		symbol := f.Trace[0]
		called := finding{rule: f.OSV, message: "reachable call to " + symbol.Package + "." + symbol.Function}
		for _, frame := range f.Trace {
			if frame.Position != nil {
				called.path = relativeTo(root, frame.Position.Filename)
				called.line = frame.Position.Line
			}
		}
		findings = append(findings, called)
	}
	for i := range findings {
		if summary := summaries[findings[i].rule]; summary != "" {
			findings[i].message += ": " + summary
		}
	}
	return findings, nil
}

func checkWorkflowSyntax(env environment, paths []string) outcome {
	if _, err := exec.LookPath("shellcheck"); err != nil {
		return outcome{failure: fmt.Errorf("actionlint checks run steps with shellcheck: %w", err)}
	}
	args := append([]string{"-format={{json .}}", "-shellcheck=shellcheck", "-pyflakes=", "-no-color"}, paths...)
	lint, err := runTool(env.root, nil, "actionlint", args...)
	if err != nil {
		return outcome{failure: err}
	}
	if lint.exit != 0 && lint.exit != 1 {
		return outcome{failure: lint.unexpected("actionlint")}
	}
	var problems []struct {
		Message  string `json:"message"`
		Filepath string `json:"filepath"`
		Line     int    `json:"line"`
		Kind     string `json:"kind"`
	}
	if err := json.Unmarshal(lint.stdout, &problems); err != nil {
		return outcome{failure: fmt.Errorf("read actionlint output: %w (%w)", err, lint.unexpected("actionlint"))}
	}
	var o outcome
	for _, p := range problems {
		o.findings = append(o.findings, finding{rule: p.Kind, path: relativeTo(env.root, p.Filepath), line: p.Line, message: p.Message})
	}
	if lint.exit == 1 && len(o.findings) == 0 {
		return outcome{failure: lint.unexpected("actionlint")}
	}
	return o
}

func checkWorkflowSecurity(env environment, paths []string) outcome {
	args := append([]string{"--offline", "--no-exit-codes", "--persona", "pedantic", "--strict-collection", "--no-config", "--format", "json", "--"}, paths...)
	audit, err := runTool(env.root, nil, "zizmor", args...)
	if err != nil {
		return outcome{failure: err}
	}
	if audit.exit != 0 {
		return outcome{failure: audit.unexpected("zizmor")}
	}
	var results []struct {
		Ident     string `json:"ident"`
		Desc      string `json:"desc"`
		Locations []struct {
			Symbolic struct {
				Key struct {
					Local *struct {
						Path string `json:"verbatim_path"`
					} `json:"Local"`
				} `json:"key"`
				Annotation string `json:"annotation"`
				Kind       string `json:"kind"`
			} `json:"symbolic"`
			Concrete struct {
				Location struct {
					Start struct {
						Row int `json:"row"`
					} `json:"start_point"`
				} `json:"location"`
			} `json:"concrete"`
		} `json:"locations"`
	}
	if err := json.Unmarshal(audit.stdout, &results); err != nil {
		return outcome{failure: fmt.Errorf("read zizmor output: %w", err)}
	}
	var o outcome
	for _, r := range results {
		f := finding{rule: r.Ident, message: r.Desc}
		for _, l := range r.Locations {
			if l.Symbolic.Kind != "Primary" {
				continue
			}
			if l.Symbolic.Key.Local != nil {
				f.path = relativeTo(env.root, l.Symbolic.Key.Local.Path)
			}
			f.line = l.Concrete.Location.Start.Row + 1
			f.message = r.Desc + ": " + l.Symbolic.Annotation
			break
		}
		o.findings = append(o.findings, f)
	}
	return o
}

func checkSecrets(env environment, paths []string) outcome {
	return withScratch("mjul-gates-secrets-", func(scratch string) outcome { return scanSecrets(env, scratch, paths) })
}

func scanSecrets(env environment, scratch string, paths []string) outcome {
	for _, p := range paths {
		if err := copyFile(filepath.Join(env.root, filepath.FromSlash(p)), filepath.Join(scratch, filepath.FromSlash(p))); err != nil {
			return outcome{failure: err}
		}
	}
	scan, err := runTool(scratch, nil, "gitleaks", "dir", "--no-banner", "--redact", "--exit-code", "0",
		"--log-level", "error", "--report-format", "json", "--report-path", "-", ".")
	if err != nil {
		return outcome{failure: err}
	}
	if scan.exit != 0 {
		return outcome{failure: scan.unexpected("gitleaks")}
	}
	var leaks []struct {
		RuleID      string `json:"RuleID"`
		Description string `json:"Description"`
		File        string `json:"File"`
		StartLine   int    `json:"StartLine"`
	}
	if err := json.Unmarshal(scan.stdout, &leaks); err != nil {
		return outcome{failure: fmt.Errorf("read gitleaks output: %w", err)}
	}
	var o outcome
	for _, l := range leaks {
		o.findings = append(o.findings, finding{rule: l.RuleID, path: relativeTo(scratch, l.File), line: l.StartLine, message: l.Description})
	}
	return o
}

func copyFile(from, to string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	return os.WriteFile(to, data, 0o600)
}

func checkComments(env environment, paths []string) outcome {
	return withScratch("mjul-gates-ocomment-", func(isolated string) outcome { return scanComments(env, isolated, paths) })
}

func scanComments(env environment, scratch string, paths []string) outcome {
	tree := filepath.Join(scratch, "tree")
	for _, p := range append([]string{".ocomment.toml"}, paths...) {
		from := filepath.Join(env.root, filepath.FromSlash(p))
		if p == ".ocomment.toml" {
			from = filepath.Join(env.repository, p)
		}
		if err := copyFile(from, filepath.Join(tree, filepath.FromSlash(p))); err != nil {
			return outcome{failure: err}
		}
	}
	args := append([]string{"check", "--format", "json", "--progress", "never", "--color", "never",
		"--config", filepath.Join(tree, ".ocomment.toml"), "--"}, paths...)
	scan, err := runTool(tree, []string{"XDG_CONFIG_HOME=" + filepath.Join(scratch, "config")}, "ocomment", args...)
	if err != nil {
		return outcome{failure: err}
	}
	if scan.exit != 0 && scan.exit != 1 {
		return outcome{failure: scan.unexpected("ocomment")}
	}
	var parsed struct {
		Files []struct {
			Path    string `json:"path"`
			Changed bool   `json:"changed"`
		} `json:"files"`
		Decisions []struct {
			Decision    string `json:"decision"`
			Instruction string `json:"instruction"`
			Findings    []struct {
				Path string   `json:"path"`
				Line int      `json:"line"`
				Old  []string `json:"old"`
			} `json:"findings"`
		} `json:"decisions"`
	}
	if err := json.Unmarshal(scan.stdout, &parsed); err != nil {
		return outcome{failure: fmt.Errorf("read ocomment output: %w", err)}
	}
	var o outcome
	decided := map[string]bool{}
	for _, d := range parsed.Decisions {
		for _, f := range d.Findings {
			p := relativeTo(tree, f.Path)
			decided[p] = true
			o.findings = append(o.findings, finding{rule: d.Decision, path: p, line: f.Line, message: d.Instruction + ": " + strings.TrimSpace(strings.Join(f.Old, " "))})
		}
	}
	for _, f := range parsed.Files {
		p := relativeTo(tree, f.Path)
		if f.Changed && !decided[p] {
			o.findings = append(o.findings, finding{rule: "style", path: p, message: "ocomment fix --tidy rewrites a comment in this file"})
		}
	}
	if scan.exit == 1 && len(o.findings) == 0 {
		return outcome{failure: scan.unexpected("ocomment")}
	}
	return o
}
