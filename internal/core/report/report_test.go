package report_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/patch"
	"github.com/P4suta/mjul/internal/core/report"
	"github.com/P4suta/mjul/internal/core/shard"
	"github.com/P4suta/mjul/internal/core/verdict"
)

func sample(t *testing.T) report.Report {
	t.Helper()
	const source = "package p\nvar n = 5\n"
	k, err := identity.NewKey(identity.Fields{Module: "example.org/p", File: "p.go", Start: identity.Position{Line: 2, Column: 9}, End: identity.Position{Line: 2, Column: 10}, Operator: "arithmetic", Variant: "test", Original: "5", Replacement: "4"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := report.NewMutant(k, "p.go", []byte(source), nil)
	if err != nil {
		t.Fatal(err)
	}
	m.Verdict, m.Reason = "Inconclusive", "the activation record is missing"
	return report.Report{SchemaVersion: 1, Files: map[string]string{"p.go": source}, Mutants: []report.Mutant{m}, Selection: []string{m.ID}, Shard: "1/1", Threshold: "0.00%", Outcome: "incomplete", Skips: []report.Skip{}}
}

func TestProjectionsKeepVerdictsReasonsAndPatches(t *testing.T) {
	r := sample(t)
	for _, format := range []string{"native", "stryker", "sarif", "html", "markdown", "github"} {
		data, err := report.Render(r, format)
		if err != nil {
			t.Errorf("%s: %v", format, err)
			continue
		}
		if format == "native" || format == "stryker" || format == "sarif" {
			if !json.Valid(data) {
				t.Errorf("invalid JSON in %s", format)
			}
		}
		if format == "stryker" && (!bytes.Contains(data, []byte("RuntimeError")) || !bytes.Contains(data, []byte(r.Mutants[0].Reason))) {
			t.Errorf("Stryker lost the reason or invalid status: %s", data)
		}
		if !bytes.Contains(data, []byte(r.Mutants[0].ID)) {
			t.Errorf("%s lost the mutant identifier", format)
		}
	}
}

func TestSavedReportsRequireTheExecutionRecordsOfTheirVerdicts(t *testing.T) {
	r := sample(t)
	r.Mutants[0].Verdict = "Survived"
	r.Outcome = "passed"
	if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "activation") {
		t.Errorf("accepted a survivor without an activation record: %v", err)
	}
}

func TestActionSummaryAndAnnotationsReflectTheMeasuredVerdict(t *testing.T) {
	for _, tc := range []struct {
		result, score, level, sarif string
		failed                      bool
	}{
		{"Killed", "100.00%", "notice", "note", true},
		{"Survived", "0.00%", "warning", "warning", false},
	} {
		r := sample(t)
		m := &r.Mutants[0]
		m.Verdict, m.Tests = tc.result, []string{"TestNumber"}
		m.Runs = []report.Run{{Test: "TestNumber", LimitNanos: 1, Observation: verdict.Observation{Witness: true, Failed: tc.failed}}}
		if err := r.Conclude(); err != nil {
			t.Fatal(err)
		}
		summary, err := r.JobSummary()
		if err != nil || !strings.Contains(string(summary), "Mutation score "+tc.score+" from 1 mutants.") || !strings.Contains(string(summary), "| "+tc.result+" | 1 |") {
			t.Errorf("summary for %s = %q, %v", tc.result, summary, err)
		}
		for format, expected := range map[string]string{"github": "::" + tc.level + " file=", "sarif": `"level": "` + tc.sarif + `"`} {
			data, err := report.Render(r, format)
			if err != nil || !bytes.Contains(data, []byte(expected)) {
				t.Errorf("%s %s = %q, %v", tc.result, format, data, err)
			}
		}
	}
	r := sample(t)
	r.Mutants[0].Verdict = "unrecognized"
	var unknown *verdict.UnknownError
	if _, err := r.Tally(); !errors.As(err, &unknown) || unknown.Name != r.Mutants[0].Verdict {
		t.Errorf("unknown verdict lost its name in Tally: %v", err)
	}
	if _, err := r.JobSummary(); err == nil {
		t.Error("summarized an unknown verdict")
	}
}

func TestHumanReportsListSurvivorsFirstAndKeepTheirOriginalOrder(t *testing.T) {
	r := sample(t)
	fields := r.Mutants[0].Key
	r.Mutants, r.Selection = nil, nil
	for i, variant := range []string{"killed", "first survivor", "second survivor", "ignored"} {
		fields.Variant = variant
		key, err := identity.NewKey(fields)
		if err != nil {
			t.Fatal(err)
		}
		m, err := report.NewMutant(key, fields.File, []byte(r.Files[fields.File]), nil)
		if err != nil {
			t.Fatal(err)
		}
		m.Verdict, m.Reason, m.Tests = "Survived", "the reaching test passed", []string{"TestExample"}
		run := report.Run{Test: "TestExample", LimitNanos: 1, Observation: verdict.Observation{Witness: true}}
		if i == 0 {
			m.Verdict, m.Reason = "Killed", "the reaching test failed"
			run.Failed, run.ExitCode = true, 1
		}
		m.Runs = []report.Run{run}
		if i == 3 {
			m.Verdict, m.Reason, m.Runs, m.Tests = "Ignored", "ignored by directive", nil, nil
		}
		r.Mutants, r.Selection = append(r.Mutants, m), append(r.Selection, m.ID)
	}
	if err := r.Conclude(); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"html", "markdown"} {
		data, err := report.Render(r, format)
		if err != nil {
			t.Fatal(err)
		}
		last := -1
		for _, i := range []int{1, 2, 3, 0} {
			next := bytes.Index(data, []byte(r.Selection[i]))
			if next <= last {
				t.Errorf("%s placed mutant %d at byte %d after byte %d", format, i, next, last)
			}
			last = next
			if r.Mutants[i].ID != r.Selection[i] {
				t.Errorf("%s changed the native mutant order", format)
			}
		}
	}
}

func TestNewMutantRequiresItsExactSourceAndQuotesReproductionArguments(t *testing.T) {
	r := sample(t)
	m := r.Mutants[0]
	key, err := identity.NewKey(m.Key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := report.NewMutant(key, m.File, []byte("package p\nvar n = 9\n"), nil); err == nil {
		t.Error("created a mutant from a source with a different original expression")
	}
	m.Reproduce = []string{"mjul", "run", "", "a'b", "x$y", "a b", "./p"}
	if got, want := m.Command(), `mjul run '' 'a'\''b' 'x$y' 'a b' ./p`; got != want {
		t.Errorf("reproduction command = %q, want %q", got, want)
	}
	m.Reproduce = []string{"mjul", "run", "--", "#test", "~", "{one,two}", "two\nlines"}
	if got, want := m.Command(), "mjul run -- '#test' '~' '{one,two}' 'two\nlines'"; got != want {
		t.Errorf("reproduction lost literal shell arguments: %q, want %q", got, want)
	}
}

func TestReportFormatsPreserveUnicodeLocationsAndEscapeFileAndReason(t *testing.T) {
	const path = "aAzZ09-._~/é %,x.go"
	const source = "/*😀*/5"
	r := sample(t)
	fields := r.Mutants[0].Key
	fields.File = path
	fields.Start = identity.Position{Line: 1, Column: len(source)}
	fields.End = identity.Position{Line: 1, Column: len(source) + 1}
	key, err := identity.NewKey(fields)
	if err != nil {
		t.Fatal(err)
	}
	m, err := report.NewMutant(key, path, []byte(source), []string{"./space dir"})
	if err != nil {
		t.Fatal(err)
	}
	m.Verdict, m.Reason = "Inconclusive", "missing 50%\r\nevidence <tag> "+strings.Repeat("`", 4)
	r.Files, r.Selection, r.Mutants = map[string]string{path: source}, []string{m.ID}, []report.Mutant{m}
	for format, fragments := range map[string][]string{
		"sarif":    {`"uri": "aAzZ09-._~/%C3%A9%20%25%2Cx.go"`, `"level": "warning"`, `"columnKind": "utf16CodeUnits"`, `"startColumn": 7`, `"endColumn": 8`},
		"stryker":  {`"column": 7`, `"column": 8`, `"status": "RuntimeError"`},
		"github":   {"::warning file=aAzZ09-._~/é %25%2Cx.go,line=1,col=7::", "50%25%0D%0A"},
		"markdown": {"\n" + strings.Repeat("`", 5) + "\n", "'./space dir'"},
		"html":     {"&lt;tag&gt;", "Reproduce"},
	} {
		data, err := report.Render(r, format)
		if err != nil {
			t.Fatal(err)
		}
		for _, fragment := range fragments {
			if !strings.Contains(string(data), fragment) {
				t.Errorf("%s omitted %q: %s", format, fragment, data)
			}
		}
	}
}

func TestStrykerThresholdsUseWholePercentagePoints(t *testing.T) {
	for threshold, expected := range map[string][2]int{"12.75%": {12, 80}, "80.00%": {80, 80}, "91.50%": {91, 91}} {
		r := sample(t)
		r.Threshold = threshold
		data, err := report.Render(r, "stryker")
		if err != nil {
			t.Fatal(err)
		}
		var decoded struct{ Thresholds struct{ Low, High int } }
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatal(err)
		}
		if got := [2]int{decoded.Thresholds.Low, decoded.Thresholds.High}; got != expected {
			t.Errorf("Stryker thresholds for %s = %v, want %v", threshold, got, expected)
		}
	}
}

func TestValidationRejectsEachInconsistentReportField(t *testing.T) {
	for name, change := range map[string]func(*report.Report){
		"version":          func(r *report.Report) { r.SchemaVersion++ },
		"files":            func(r *report.Report) { r.Files = nil },
		"mutants":          func(r *report.Report) { r.Mutants = nil },
		"selection":        func(r *report.Report) { r.Selection = nil },
		"shard":            func(r *report.Report) { r.Shard = "0/1" },
		"selected ID":      func(r *report.Report) { r.Selection[0] = "invalid" },
		"duplicate ID":     func(r *report.Report) { r.Selection = append(r.Selection, r.Selection[0]) },
		"duplicate result": func(r *report.Report) { r.Mutants = append(r.Mutants, r.Mutants[0]) },
		"missing result":   func(r *report.Report) { r.Mutants = r.Mutants[:0] },
		"key":              func(r *report.Report) { r.Mutants[0].Key.Variant = "" },
		"wrong ID":         func(r *report.Report) { r.Mutants[0].ID = "0000000000000000" },
		"missing source":   func(r *report.Report) { delete(r.Files, "p.go") },
		"stale source":     func(r *report.Report) { r.Files["p.go"] = "package p\nvar n = 6\n" },
		"patch":            func(r *report.Report) { r.Mutants[0].Diff = "different" },
		"reason":           func(r *report.Report) { r.Mutants[0].Reason = "" },
		"threshold":        func(r *report.Report) { r.Threshold = "-1" },
		"threshold format": func(r *report.Report) { r.Threshold = "10" },
		"skip line":        func(r *report.Report) { r.Skips = []report.Skip{{Line: -1, Reason: "missing"}} },
		"skip reason":      func(r *report.Report) { r.Skips = []report.Skip{{File: "p.go"}} },
		"outcome":          func(r *report.Report) { r.Outcome = "passed" },
	} {
		t.Run(name, func(t *testing.T) {
			r := sample(t)
			if err := r.Validate(); err != nil {
				t.Fatal(err)
			}
			change(&r)
			if err := r.Validate(); err == nil {
				t.Error("accepted an inconsistent native report")
			}
		})
	}
}

func TestEmptyShardsStillRequireAValidShardAndSelection(t *testing.T) {
	empty := report.Report{SchemaVersion: 1, Shard: "1/1", Threshold: "0.00%", Outcome: "passed",
		Files: map[string]string{}, Selection: []string{}, Mutants: []report.Mutant{}}
	if err := empty.Validate(); err != nil {
		t.Fatal(err)
	}
	empty.Shard = "invalid"
	if err := empty.Validate(); err == nil {
		t.Error("accepted an invalid shard with no results")
	}
	empty.Shard, empty.Selection = "2/2", []string{"invalid"}
	if err := empty.Validate(); err == nil {
		t.Error("accepted an invalid selected identifier in an empty shard")
	}
}

func TestInvalidCampaignDataCannotReplaceAnExistingConclusion(t *testing.T) {
	for name, change := range map[string]func(*report.Report){
		"verdict":   func(r *report.Report) { r.Mutants[0].Verdict = "unknown" },
		"threshold": func(r *report.Report) { r.Threshold = "101.00%" },
	} {
		t.Run(name, func(t *testing.T) {
			r := sample(t)
			change(&r)
			if err := r.Conclude(); err == nil || r.Outcome != "incomplete" {
				t.Errorf("invalid %s produced outcome %q and error %v", name, r.Outcome, err)
			}
		})
	}
}

func TestNativeReportDiagnosticsIdentifyTheInvalidMutationField(t *testing.T) {
	for _, tc := range []struct {
		change func(*report.Report)
		want   string
	}{
		{func(r *report.Report) { r.Mutants = append(r.Mutants, r.Mutants[0]) }, "unexpected or duplicate mutant"},
		{func(r *report.Report) { r.Mutants[0].Key.Variant = "" }, "variant"},
		{func(r *report.Report) { r.Mutants[0].File = "unknown.go" }, "missing source unknown.go"},
		{func(r *report.Report) { r.Mutants[0].Diff = "invalid" }, "invalid diff"},
		{func(r *report.Report) { r.Mutants = r.Mutants[:0] }, "missing result"},
	} {
		r := sample(t)
		tc.change(&r)
		if err := r.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Validate returned %v, want %q", err, tc.want)
		}
		if _, err := report.Merge([]report.Report{r}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Merge returned %v, want %q", err, tc.want)
		}
	}
}

func TestMergeKeepsIndependentInputChecksAndPropagatesInterruption(t *testing.T) {
	part := func(n string) report.Report {
		return report.Report{SchemaVersion: 1, Inputs: "baseline", Shard: n, Threshold: "0.00%", Outcome: "passed",
			Files: map[string]string{"p.go": "package p\n"}, Selection: []string{}, Mutants: []report.Mutant{}, Skips: []report.Skip{}}
	}
	for name, change := range map[string]func(*report.Report){
		"source":    func(r *report.Report) { r.Files["p.go"] = "package other\n" },
		"threshold": func(r *report.Report) { r.Threshold = "40.00%" },
		"skips":     func(r *report.Report) { r.Skips = []report.Skip{{File: "p.go", Reason: "unsupported"}} },
		"inputs":    func(r *report.Report) { r.Inputs = "different" },
	} {
		t.Run(name, func(t *testing.T) {
			left, right := part("1/2"), part("2/2")
			change(&right)
			if err := right.Validate(); err != nil {
				t.Fatal(err)
			}
			if _, err := report.Merge([]report.Report{left, right}); err == nil || !strings.Contains(err.Error(), "inputs") {
				t.Errorf("merged incompatible shards: %v", err)
			}
		})
	}
	left, right := part("1/2"), part("2/2")
	complete, err := report.Merge([]report.Report{left, right})
	if err != nil || complete.Interrupted || complete.Outcome != "passed" {
		t.Fatalf("merged complete campaign = %+v, %v", complete, err)
	}
	right.Interrupted, right.Outcome = true, "incomplete"
	for _, order := range [][]report.Report{{left, right}, {right, left}} {
		merged, err := report.Merge(order)
		if err != nil || !merged.Interrupted || merged.Outcome != "incomplete" {
			t.Errorf("merged interrupted campaign = %+v, %v", merged, err)
		}
	}
}

func TestMergingANonemptySelectionRequiresEveryShardIncludingTheEmptyOne(t *testing.T) {
	whole := sample(t)
	id, err := identity.Parse(whole.Selection[0])
	if err != nil {
		t.Fatal(err)
	}
	var parts []report.Report
	for _, name := range []string{"2/2", "1/2"} {
		part, err := shard.Parse(name)
		if err != nil {
			t.Fatal(err)
		}
		r := sample(t)
		r.Shard = name
		if !part.Holds(id) {
			r.Mutants = r.Mutants[:0]
		}
		if err := r.Conclude(); err != nil {
			t.Fatal(err)
		}
		if err := r.Validate(); err != nil {
			t.Fatal(err)
		}
		if _, err := report.Merge([]report.Report{r}); err == nil || !strings.Contains(err.Error(), "shard is missing") {
			t.Errorf("merging only %s returned %v", name, err)
		}
		parts = append(parts, r)
	}
	merged, err := report.Merge(parts)
	if err != nil || merged.Shard != "1/1" || len(merged.Mutants) != 1 || merged.Mutants[0].ID != whole.Selection[0] || merged.Outcome != whole.Outcome {
		t.Errorf("merged report = %+v, %v", merged, err)
	}
}

func TestActivationRecordsFollowSelectionAndConfirmTimeouts(t *testing.T) {
	active := verdict.Observation{Witness: true}
	timeout := verdict.Observation{Witness: true, Timeout: true}
	failed := verdict.Observation{Witness: true, Failed: true}
	run := func(test string, limit int64, observation verdict.Observation) report.Run {
		return report.Run{Observation: observation, Test: test, LimitNanos: limit}
	}
	for _, tc := range []struct {
		name, result string
		runs         []report.Run
		valid        bool
	}{
		{"both pass", "Survived", []report.Run{run("A", 1, active), run("B", 1, active)}, true},
		{"unknown verdict", "Unknown", nil, false},
		{"extra test after all selections", "Survived", []report.Run{run("A", 1, active), run("B", 1, active), run("C", 1, active)}, false},
		{"first fails", "Killed", []report.Run{run("A", 1, failed)}, true},
		{"doubled limit", "Timeout", []report.Run{run("A", 1, timeout), run("A", 2, timeout)}, true},
		{"largest doubled limit", "Timeout", []report.Run{run("A", 1<<62-1, timeout), run("A", 1<<63-2, timeout)}, true},
		{"doubled larger limit", "Timeout", []report.Run{run("A", 250000000, timeout), run("A", 500000000, timeout)}, true},
		{"longer but not doubled", "Timeout", []report.Run{run("A", 3, timeout), run("A", 7, timeout)}, false},
		{"recovered timeout", "Survived", []report.Run{run("A", 1, timeout), run("A", 2, active), run("B", 1, active)}, true},
		{"missing passing test", "Survived", []report.Run{run("A", 1, active)}, false},
		{"wrong order", "Survived", []report.Run{run("B", 1, active), run("A", 1, active)}, false},
		{"unconfirmed timeout", "Timeout", []report.Run{run("A", 1, timeout)}, false},
		{"different retry test", "Timeout", []report.Run{run("A", 1, timeout), run("B", 2, timeout)}, false},
		{"short retry", "Timeout", []report.Run{run("A", 1, timeout), run("A", 1, timeout)}, false},
		{"negative retry duration", "Timeout", []report.Run{run("A", 1, timeout), {Observation: timeout, Test: "A", LimitNanos: 2, DurationNanos: -1}}, false},
		{"negative interrupted duration", "Inconclusive", []report.Run{{Observation: active, Test: "A", LimitNanos: 1, DurationNanos: -1}}, false},
		{"different witness", "Killed", []report.Run{run("A", 1, timeout), run("A", 2, verdict.Observation{Failed: true})}, false},
		{"no witness", "Survived", []report.Run{run("A", 1, verdict.Observation{}), run("B", 1, active)}, false},
		{"continued after failure", "Killed", []report.Run{run("A", 1, failed), run("B", 1, failed)}, false},
		{"ran uncovered test", "NoCoverage", []report.Run{run("A", 1, active)}, false},
		{"zero limit", "Killed", []report.Run{run("A", 0, failed)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := report.Mutant{Verdict: tc.result, Tests: []string{"A", "B"}, Runs: tc.runs}
			if err := m.ValidateRuns(); (err == nil) != tc.valid {
				t.Errorf("ValidateRuns = %v, want valid %t", err, tc.valid)
			}
		})
	}
}

func TestAllRenderersPreserveTheCauseOfAStalePatch(t *testing.T) {
	r := sample(t)
	r.Files["p.go"] = "package p\nvar n = 7\n"
	for _, format := range []string{"native", "stryker", "sarif", "html", "markdown", "github"} {
		data, err := report.Render(r, format)
		var stale *patch.StaleError
		if !errors.As(err, &stale) || stale.Found != "7" || len(data) != 0 {
			t.Errorf("%s returned %d bytes and %v for a stale patch", format, len(data), err)
		}
	}
}

func TestMarkdownKeepsTheHeadingAndFencesEachBlockOfSource(t *testing.T) {
	r := sample(t)
	m := &r.Mutants[0]
	m.Reason = "use `a`, `b`, or ```quoted```"
	data, err := report.Render(r, "markdown")
	if err != nil {
		t.Fatal(err)
	}
	header := "## Inconclusive " + m.ID + "\n\n````\np.go:2\n" + m.Reason + "\n"
	if !bytes.Contains(data, []byte(header)) || !bytes.HasSuffix(data, []byte("\n````\n")) {
		t.Fatalf("unexpected Markdown block:\n%s", data)
	}
}

func TestValidationRetainsTheInvalidThresholdValue(t *testing.T) {
	r := sample(t)
	r.Threshold = "101.00%"
	var issue *verdict.ThresholdError
	if err := r.Validate(); !errors.As(err, &issue) || issue.Input != "101.00" {
		t.Errorf("unexpected threshold diagnostic: %v", err)
	}
}
