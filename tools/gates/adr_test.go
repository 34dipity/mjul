package main

import (
	"slices"
	"strings"
	"testing"
)

const validRecord = `---
status: proposed
date: 2026-12-12
---
# Keep the record short

## Context

A reader needs the problem.

## Decision

The record states the choice.

## Alternatives

A longer record repeats itself.

## Consequences

Some detail moves to the architecture.

## Confirmation

The gate counts the words.
`

const recordPath = "docs/adr/keep-the-record-short.md"

func TestCheckRecordAcceptsAValidRecord(t *testing.T) {
	if findings := checkRecord(recordPath, []byte(validRecord)); len(findings) != 0 {
		t.Fatalf("findings for a valid record: %v", findings)
	}
}

func TestCheckRecordAcceptsEveryStatusAndASuccessorLink(t *testing.T) {
	for _, status := range []string{"proposed", "accepted", "deprecated"} {
		record := strings.Replace(validRecord, "status: proposed", "status: "+status, 1)
		if findings := checkRecord(recordPath, []byte(record)); len(findings) != 0 {
			t.Errorf("status %s: %v", status, findings)
		}
	}
	for _, status := range []string{"amended", "superseded"} {
		record := strings.Replace(validRecord, "status: proposed", "status: "+status+"\nchanged_by: [a-later-record]", 1)
		if findings := checkRecord(recordPath, []byte(record)); len(findings) != 0 {
			t.Errorf("status %s with a successor: %v", status, findings)
		}
	}
}

func TestCheckRecordRefusesEachDefectWithItsRule(t *testing.T) {
	cases := []struct {
		name   string
		path   string
		record string
		rule   string
	}{
		{"missing front matter", recordPath, strings.TrimPrefix(validRecord, "---\nstatus: proposed\ndate: 2026-12-12\n---\n"), "front-matter"},
		{"unterminated front matter", recordPath, strings.Replace(validRecord, "date: 2026-12-12\n---\n", "date: 2026-12-12\n", 1), "front-matter"},
		{"unknown key", recordPath, strings.Replace(validRecord, "date: 2026-12-12", "date: 2026-12-12\nowner: someone", 1), "front-matter"},
		{"line without a key", recordPath, strings.Replace(validRecord, "date: 2026-12-12", "date: 2026-12-12\njust words", 1), "front-matter"},
		{"unknown status", recordPath, strings.Replace(validRecord, "status: proposed", "status: draft", 1), "status"},
		{"missing status", recordPath, strings.Replace(validRecord, "status: proposed\n", "", 1), "status"},
		{"invalid date", recordPath, strings.Replace(validRecord, "date: 2026-12-12", "date: 2026-13-40", 1), "date"},
		{"missing date", recordPath, strings.Replace(validRecord, "date: 2026-12-12\n", "", 1), "date"},
		{"superseded without a successor", recordPath, strings.Replace(validRecord, "status: proposed", "status: superseded", 1), "changed-by"},
		{"successor on a record nothing changed", recordPath, strings.Replace(validRecord, "status: proposed", "status: proposed\nchanged_by: [a-later-record]", 1), "changed-by"},
		{"title differs from the file name", "docs/adr/another-name.md", validRecord, "file-name"},
		{"missing title", recordPath, strings.Replace(validRecord, "# Keep the record short\n", "", 1), "file-name"},
		{"missing section", recordPath, strings.Replace(validRecord, "## Alternatives\n\nA longer record repeats itself.\n\n", "", 1), "sections"},
		{"sections out of order", recordPath, strings.NewReplacer("## Context", "## Decision", "## Decision", "## Context").Replace(validRecord), "sections"},
		{"extra section", recordPath, validRecord + "\n## Notes\n\nMore.\n", "sections"},
		{"empty section", recordPath, strings.Replace(validRecord, "A reader needs the problem.\n", "", 1), "empty-section"},
		{"section holding only a code block", recordPath, strings.Replace(validRecord, "A reader needs the problem.\n", "```\ncode\n```\n", 1), "empty-section"},
		{"over the word budget", recordPath, strings.Replace(validRecord, "A reader needs the problem.", strings.Repeat("word ", 200), 1), "word-budget"},
		{"over the character budget", recordPath, strings.Replace(validRecord, "A reader needs the problem.", strings.Repeat("x", 2000), 1), "character-budget"},
	}
	for _, c := range cases {
		findings := checkRecord(c.path, []byte(c.record))
		if !slices.Contains(rules(findings), c.rule) {
			t.Errorf("%s: findings %v lack %s", c.name, findings, c.rule)
		}
	}
}

func TestRecordWordsCountTokensHoldingALetterOrDigit(t *testing.T) {
	cases := []struct {
		text  string
		words int
	}{
		{"", 0},
		{"---\n# A title\n", 2},
		{"one two\tthree\nfour", 4},
		{"- `x` -- 2026-12-12 | |", 2},
	}
	for _, c := range cases {
		if got := recordWords(c.text); got != c.words {
			t.Errorf("recordWords(%q) = %d, want %d", c.text, got, c.words)
		}
	}
}

func TestTheWordBudgetAdmitsTwoHundredWordsAndRefusesTwoHundredAndOne(t *testing.T) {
	base := recordWords(validRecord)
	filler := func(n int) string {
		return strings.Replace(validRecord, "A reader needs the problem.", "A reader needs the problem."+strings.Repeat(" w", n), 1)
	}
	if findings := checkRecord(recordPath, []byte(filler(recordWordLimit-base))); slices.Contains(rules(findings), "word-budget") {
		t.Errorf("a record of %d words was refused: %v", recordWordLimit, findings)
	}
	if findings := checkRecord(recordPath, []byte(filler(recordWordLimit-base+1))); !slices.Contains(rules(findings), "word-budget") {
		t.Errorf("a record of %d words was admitted", recordWordLimit+1)
	}
}

func TestRecordSlugJoinsLowercaseWords(t *testing.T) {
	cases := map[string]string{
		"Keep the record short":                             "keep-the-record-short",
		"Build every mutant into one test binary":           "build-every-mutant-into-one-test-binary",
		"Prove the scheduling and merge invariants in Lean": "prove-the-scheduling-and-merge-invariants-in-lean",
		"Export the Stryker report schema":                  "export-the-stryker-report-schema",
	}
	for title, want := range cases {
		if got := recordSlug(title); got != want {
			t.Errorf("recordSlug(%q) = %q, want %q", title, got, want)
		}
	}
}
