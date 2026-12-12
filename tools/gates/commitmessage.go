package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const subjectLimit = 72

const scissors = "# ------------------------ >8 ------------------------"

var commitTypes = []string{"build", "chore", "ci", "docs", "feat", "fix", "perf", "refactor", "revert", "style", "test"}

var (
	subjectPattern = regexp.MustCompile(`^([a-z]+)(\(([^)]*)\))?(!)?:(?: (.*))?$`)
	scopePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
)

func checkCommitMessage(message string) []finding {
	lines := meaningfulLines(message)
	if len(lines) == 0 {
		return []finding{{rule: "empty", message: "write a subject line"}}
	}
	subject := lines[0]
	if strings.HasPrefix(subject, "Merge ") {
		return nil
	}
	var findings []finding
	add := func(line int, rule, text string) {
		findings = append(findings, finding{rule: rule, line: line, message: text})
	}
	if n := utf8.RuneCountInString(subject); n > subjectLimit {
		add(1, "subject-length", fmt.Sprintf("the subject has %d characters; keep it within %d", n, subjectLimit))
	}
	if len(lines) > 1 && lines[1] != "" {
		add(2, "blank-line", "separate the subject from the body with a blank line")
	}
	conventional := subject
	for _, prefix := range []string{"fixup! ", "squash! ", "amend! "} {
		conventional = strings.TrimPrefix(conventional, prefix)
	}
	m := subjectPattern.FindStringSubmatch(conventional)
	if m == nil || !slices.Contains(commitTypes, m[1]) {
		add(1, "type", "start with one of "+strings.Join(commitTypes, ", ")+", an optional (scope), an optional !, then \": \"")
		return findings
	}
	if m[2] != "" && !scopePattern.MatchString(m[3]) {
		add(1, "scope", fmt.Sprintf("scope %q is not lowercase words joined by hyphens", m[3]))
	}
	description := m[5]
	switch {
	case strings.TrimSpace(description) == "":
		add(1, "description", "describe the change after the colon")
	case strings.HasSuffix(description, "."):
		add(1, "period", "end the subject without a period")
	}
	return findings
}

func meaningfulLines(message string) []string {
	message = strings.ReplaceAll(message, "\r\n", "\n")
	if before, _, found := strings.Cut(message, scissors); found {
		message = before
	}
	var lines []string
	for line := range strings.SplitSeq(message, "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimRight(line, " \t")
		if line == "" && len(lines) == 0 {
			continue
		}
		lines = append(lines, line)
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}
