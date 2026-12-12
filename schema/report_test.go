package schema_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/report"
)

func TestReportEncodingsConformToTheirPublishedSchemas(t *testing.T) {
	k, err := identity.NewKey(identity.Fields{Module: "example.org/sample", File: "sample.go", Start: identity.Position{Line: 1, Column: 5}, End: identity.Position{Line: 1, Column: 6}, Operator: "arithmetic", Variant: "replacement", Original: "n", Replacement: "m"})
	if err != nil {
		t.Fatal(err)
	}
	const source = "var n = 1\n"
	m, err := report.NewMutant(k, "sample.go", []byte(source), nil)
	if err != nil {
		t.Fatal(err)
	}
	m.Verdict, m.Reason = "Inconclusive", "missing activation record"
	r := report.Report{SchemaVersion: 1, Shard: "1/1", Files: map[string]string{"sample.go": source}, Selection: []string{m.ID}, Mutants: []report.Mutant{m}, Threshold: "0.00%", Outcome: "incomplete", Skips: []report.Skip{}}
	t.Run("empty and ignored lists", func(t *testing.T) {
		schema, err := jsonschema.NewCompiler().Compile("report.json")
		if err != nil {
			t.Fatal(err)
		}
		ignored := m
		ignored.Verdict, ignored.Reason = "Ignored", "excluded by configuration"
		ignored.Tests, ignored.Runs, ignored.Reproduce = nil, nil, nil
		for _, mutants := range [][]report.Mutant{{}, {ignored}} {
			got := r
			got.Mutants, got.Skips, got.Outcome = mutants, nil, "passed"
			if len(mutants) == 0 {
				got.Selection = []string{}
			}
			data, err := report.Render(got, "native")
			if err != nil {
				t.Fatal(err)
			}
			value, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if err := schema.Validate(value); err != nil {
				t.Errorf("native report with %d mutants: %v", len(mutants), err)
			}
			for _, item := range mutants {
				if item.Tests != nil || item.Runs != nil || item.Reproduce != nil {
					t.Error("rendering changed the caller's lists")
				}
			}
		}
	})
	for _, tc := range []struct{ format, path, required string }{{"native", "report.json", "mutants"}, {"stryker", "upstream/stryker.json", "files"}, {"sarif", "upstream/sarif.json", "runs"}} {
		t.Run(tc.format, func(t *testing.T) {
			schema, err := jsonschema.NewCompiler().Compile(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			data, err := report.Render(r, tc.format)
			if err != nil {
				t.Fatal(err)
			}
			value, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if err := schema.Validate(value); err != nil {
				t.Fatal(err)
			}
			var broken map[string]any
			if err := json.Unmarshal(data, &broken); err != nil {
				t.Fatal(err)
			}
			delete(broken, tc.required)
			if err := schema.Validate(broken); err == nil {
				t.Errorf("schema accepted a report without %s", tc.required)
			}
		})
	}
}
