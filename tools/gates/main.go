package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

const usage = `usage: gates check | format | generate | staged [path...] | commit-message <message file>`

const commitMessageGate = "commit-message"

type commandKind int

const (
	commandCheck commandKind = iota
	commandFormat
	commandStaged
	commandCommitMessage
	commandGenerate
)

type command struct {
	kind  commandKind
	paths []string
}

const (
	statusClean    = 0
	statusFindings = 1
	statusFailure  = 2
)

type output struct {
	w   io.Writer
	err error
}

func (o *output) printf(format string, args ...any) {
	if o.err == nil {
		_, o.err = fmt.Fprintf(o.w, format, args...)
	}
}

type console struct {
	out, err *output
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	c := console{out: &output{w: stdout}, err: &output{w: stderr}}
	status := dispatch(args, c)
	if c.out.err != nil || c.err.err != nil {
		return statusFailure
	}
	return status
}

func parseCommand(args []string) (command, error) {
	if len(args) == 0 {
		return command{}, errors.New("name a command")
	}
	name, rest := args[0], args[1:]
	switch name {
	case "check", "format", "generate":
		if len(rest) != 0 {
			return command{}, fmt.Errorf("%s takes no argument", name)
		}
		return command{kind: map[string]commandKind{"check": commandCheck, "format": commandFormat, "generate": commandGenerate}[name]}, nil
	case "staged":
		if len(rest) == 0 {
			return command{kind: commandStaged}, nil
		}
		return command{kind: commandStaged, paths: rest}, nil
	case commitMessageGate:
		if len(rest) != 1 {
			return command{}, fmt.Errorf("%s takes the message file", name)
		}
		return command{kind: commandCommitMessage, paths: rest}, nil
	default:
		return command{}, fmt.Errorf("unknown command %q", name)
	}
}

func dispatch(args []string, c console) int {
	cmd, err := parseCommand(args)
	if err != nil {
		c.err.printf("%v\n%s\n", err, usage)
		return statusFailure
	}
	if cmd.kind == commandCommitMessage {
		return runCommitMessage(cmd.paths[0], c)
	}
	root, err := os.Getwd()
	if err != nil {
		c.err.printf("%v\n", err)
		return statusFailure
	}
	env := environment{root: root, repository: root}
	switch cmd.kind {
	case commandCheck:
		return report(c, runSteps(env, wholeSteps(allGates())))
	case commandStaged:
		return report(c, runSteps(env, planStaged(allGates(), existing(root, cmd.paths))))
	case commandFormat:
		return runFormat(env, c)
	case commandGenerate:
		return runGenerate(env, c)
	case commandCommitMessage:
		return runCommitMessage(cmd.paths[0], c)
	}
	return statusFailure
}

func runCommitMessage(path string, c console) int {
	text, err := os.ReadFile(path)
	if err != nil {
		c.err.printf("%v\n", err)
		return statusFailure
	}
	findings := checkCommitMessage(string(text))
	for i := range findings {
		findings[i].path = path
	}
	return report(c, []result{{name: commitMessageGate, outcome: outcome{findings: findings, checked: 1}}})
}

type result struct {
	name    string
	outcome outcome
}

func wholeSteps(gates []gate) []step {
	steps := make([]step, len(gates))
	for i, g := range gates {
		steps[i] = step{gate: g}
	}
	return steps
}

func runSteps(env environment, steps []step) []result {
	results := make([]result, len(steps))
	var wg sync.WaitGroup
	for i, s := range steps {
		wg.Go(func() {
			if s.targets == nil {
				results[i] = result{name: s.gate.name, outcome: checkWhole(env, s.gate)}
				return
			}
			o := s.gate.check(env, s.targets)
			o.checked = len(s.targets)
			results[i] = result{name: s.gate.name, outcome: o}
		})
	}
	wg.Wait()
	return results
}

func report(c console, results []result) int {
	status := statusClean
	for _, r := range results {
		switch {
		case r.outcome.failure != nil:
			c.err.printf("%s: could not run: %v\n", r.name, r.outcome.failure)
			status = statusFailure
		case len(r.outcome.findings) > 0:
			for _, f := range sortFindings(r.outcome.findings) {
				c.out.printf("%s: %s\n", r.name, f)
			}
			if status == statusClean {
				status = statusFindings
			}
		default:
			c.err.printf("%s: ok%s\n", r.name, coverage(r.outcome.checked))
		}
	}
	return status
}

func coverage(checked int) string {
	switch checked {
	case 0:
		return ""
	case 1:
		return " (1 file)"
	default:
		return fmt.Sprintf(" (%d files)", checked)
	}
}

func existing(root string, paths []string) []string {
	var present []string
	for _, p := range paths {
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(p)))
		if err == nil && info.Mode().IsRegular() {
			present = append(present, filepath.ToSlash(p))
		}
	}
	return present
}
