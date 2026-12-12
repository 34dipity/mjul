package outcome_test

import (
	"strings"
	"testing"

	"github.com/P4suta/mjul/internal/core/outcome"
	"github.com/P4suta/mjul/internal/core/verdict"
)

func TestEachOutcomeEndsWithItsOwnExitStatus(t *testing.T) {
	want := []struct {
		outcome outcome.Outcome
		status  int
		name    string
	}{
		{outcome.Passed, 0, "passed"},
		{outcome.ThresholdMissed, 1, "threshold missed"},
		{outcome.UsageError, 2, "usage error"},
		{outcome.BaselineFailed, 3, "baseline failed"},
		{outcome.Incomplete, 4, "incomplete"},
		{outcome.ToolFailure, 5, "tool failure"},
	}
	all := outcome.All()
	for _, o := range []outcome.Outcome{0, -1, outcome.ToolFailure + 1} {
		if o.ExitStatus() != outcome.ToolFailure.ExitStatus() {
			t.Errorf("unrecognized outcome %d did not produce a tool failure", o)
		}
	}
	if len(all) != len(want) {
		t.Fatalf("All() has %d outcomes, want %d", len(all), len(want))
	}
	for i, w := range want {
		o := all[i]
		if o != w.outcome || o.ExitStatus() != w.status || o.String() != w.name {
			t.Errorf("outcome %d = %s with status %d, want %s with %d", i, o, o.ExitStatus(), w.name, w.status)
		}
	}
}

func TestEachOutcomeHasItsOwnOneLineDescription(t *testing.T) {
	seen := map[string]bool{}
	for _, o := range outcome.All() {
		d := o.Description()
		if d == "" || seen[d] || strings.ContainsAny(d, "\n`|") || strings.HasSuffix(d, ".") {
			t.Errorf("%s has the description %q", o, d)
		}
		seen[d] = true
	}
	if d := outcome.Outcome(0).Description(); d != "" {
		t.Errorf("an unknown outcome has the description %q", d)
	}
}

func tally(t *testing.T, vs ...verdict.Verdict) verdict.Tally {
	t.Helper()
	counted, err := verdict.Count(vs)
	if err != nil {
		t.Fatal(err)
	}
	return counted
}

func threshold(t *testing.T, s string) verdict.Threshold {
	t.Helper()
	parsed, err := verdict.ParseThreshold(s)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestConcludeChoosesTheOutcomeOfACompletedRun(t *testing.T) {
	cases := []struct {
		name       string
		completion outcome.Completion
		want       outcome.Outcome
	}{
		{"every threshold met", outcome.Completion{
			Tally: tally(t, verdict.Killed, verdict.Survived), Threshold: threshold(t, "50"),
		}, outcome.Passed},
		{"threshold missed", outcome.Completion{
			Tally: tally(t, verdict.Killed, verdict.Survived), Threshold: threshold(t, "50.01"),
		}, outcome.ThresholdMissed},
		{"no scored mutant", outcome.Completion{
			Tally: tally(t, verdict.Ignored, verdict.CompileError), Threshold: threshold(t, "100"),
		}, outcome.Passed},
		{"no mutant at all", outcome.Completion{
			Tally: tally(t), Threshold: threshold(t, "100"),
		}, outcome.Passed},
		{"an inconclusive verdict", outcome.Completion{
			Tally: tally(t, verdict.Killed, verdict.Inconclusive), Threshold: threshold(t, "0"),
		}, outcome.Incomplete},
		{"an inconclusive verdict and a missed threshold", outcome.Completion{
			Tally: tally(t, verdict.Survived, verdict.Inconclusive), Threshold: threshold(t, "100"),
		}, outcome.Incomplete},
		{"interrupted", outcome.Completion{
			Interrupted: true, Tally: tally(t, verdict.Killed), Threshold: threshold(t, "0"),
		}, outcome.Incomplete},
		{"interrupted before any verdict", outcome.Completion{
			Interrupted: true, Tally: tally(t), Threshold: threshold(t, "0"),
		}, outcome.Incomplete},
	}
	for _, c := range cases {
		if got := outcome.Conclude(c.completion); got != c.want {
			t.Errorf("%s: Conclude = %s, want %s", c.name, got, c.want)
		}
	}
}
