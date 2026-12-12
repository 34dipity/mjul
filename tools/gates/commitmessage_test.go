package main

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCheckCommitMessageAcceptsConventionalMessages(t *testing.T) {
	cases := []string{
		"feat: run each mutant in a private copy\n",
		"fix(instrument): keep the order of operands\n\nThe body explains the change.\n",
		"refactor!: rename the report schema\n",
		"feat(report)!: rename the report schema\n",
		"docs(adr): propose identifying a mutant by its patch\n# Please enter the commit message.\n",
		"fixup! feat: run each mutant in a private copy\n",
		"squash! fix: keep the order\n",
		"Merge branch 'main' into stage-the-build\n",
		"test: pin the witness\n# ------------------------ >8 ------------------------\ndiff --git a/x b/x\n",
		"build: pin the toolchain\r\n",
		"chore: " + strings.Repeat("x", 65) + "\n",
	}
	for _, message := range cases {
		if findings := checkCommitMessage(message); len(findings) != 0 {
			t.Errorf("checkCommitMessage(%q) = %v, want no finding", message, findings)
		}
	}
}

func TestCommitMessageRetainsContentBetweenCommentsAndEmptyLines(t *testing.T) {
	original := "\r\n# instruction\r\n\r\nfix: restore files  \r\n\r\n# comment\r\nThe body.\t\r\n\r\n\r\n" + scissors + "\r\ndiff\n"
	want := []string{"fix: restore files", "", "The body."}
	if got := meaningfulLines(original); !slices.Equal(got, want) {
		t.Errorf("read message lines %q, want %q", got, want)
	}
}

func TestCheckCommitMessageRefusesEachDefectWithItsRule(t *testing.T) {
	cases := []struct {
		message string
		rule    string
	}{
		{"", "empty"},
		{"\n\n", "empty"},
		{"# only a comment\n", "empty"},
		{"Add a feature\n", "type"},
		{"feature: add a thing\n", "type"},
		{"feat add a thing\n", "type"},
		{"feat:add a thing\n", "type"},
		{"fixup! not conventional\n", "type"},
		{"feat(Scope): add a thing\n", "scope"},
		{"feat(): add a thing\n", "scope"},
		{"feat: \n", "description"},
		{"feat: add a thing.\n", "period"},
		{"feat: " + strings.Repeat("x", 67) + "\n", "subject-length"},
		{"feat: add a thing\nbody without a blank line\n", "blank-line"},
	}
	for _, c := range cases {
		findings := checkCommitMessage(c.message)
		if !slices.Contains(rules(findings), c.rule) {
			t.Errorf("checkCommitMessage(%q) = %v, want %s", c.message, findings, c.rule)
		}
	}
}

func TestTheCommitMessageCommandJudgesItsFixtures(t *testing.T) {
	dir := filepath.Join("testdata", commitMessageGate)
	for _, c := range subdirectories(t, filepath.Join(dir, "accepted")) {
		var stdout, stderr bytes.Buffer
		path := filepath.Join(dir, "accepted", c, "COMMIT_EDITMSG")
		if status := run([]string{commitMessageGate, path}, &stdout, &stderr); status != 0 {
			t.Errorf("accepted %s exited %d: %s%s", c, status, stdout.String(), stderr.String())
		}
	}
	for _, rule := range subdirectories(t, filepath.Join(dir, "rejected")) {
		for _, c := range subdirectories(t, filepath.Join(dir, "rejected", rule)) {
			var stdout, stderr bytes.Buffer
			path := filepath.Join(dir, "rejected", rule, c, "COMMIT_EDITMSG")
			status := run([]string{commitMessageGate, path}, &stdout, &stderr)
			if status != 1 || !strings.Contains(stdout.String(), ": "+rule+": ") {
				t.Errorf("rejected %s/%s exited %d with %q, want status 1 naming %s", rule, c, status, stdout.String(), rule)
			}
		}
	}
}

func TestTheCommitMessageCommandFailsOnAMissingFile(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if status := run([]string{commitMessageGate, filepath.Join(t.TempDir(), "absent")}, &stdout, &stderr); status != 2 {
		t.Errorf("a missing message file exited %d, want 2", status)
	}
}
