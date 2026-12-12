package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/report"
	"github.com/P4suta/mjul/internal/core/shard"
)

func TestSurvivorsNeedAnExplanationAndEveryExplanationMustApply(t *testing.T) {
	m := report.Mutant{ID: "0011223344556677", Verdict: "Survived"}
	for _, tc := range []struct {
		verdict, exceptions string
		valid               bool
	}{
		{"Killed", "", true},
		{"Survived", "", false},
		{"Survived", m.ID + " the two branches return equal values", true},
		{"Survived", "\n  " + m.ID + " equivalent for every input \n", true},
		{"Survived", "  # ignored\n" + m.ID + " a reason", false},
		{"Killed", "# the file contains no exceptions\n  \n", false},
		{"Killed", "  \n", true},
		{"Survived", "invalid a reason", false},
		{"Survived", m.ID, false},
		{"Killed", m.ID + " the two branches return equal values", false},
		{"Survived", m.ID + " same\n" + m.ID + " duplicate", false},
		{"Inconclusive", "", false},
	} {
		m.Verdict = tc.verdict
		err := check([]report.Mutant{m}, strings.NewReader(tc.exceptions))
		if (err == nil) != tc.valid {
			t.Errorf("%s, %q: %v", tc.verdict, tc.exceptions, err)
		}
	}
	if err := check(nil, iotest.ErrReader(io.ErrUnexpectedEOF)); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("reading an incomplete exception list returned %v", err)
	}
	var invalid *identity.ParseError
	if err := check(nil, strings.NewReader("broken an explanation")); !errors.As(err, &invalid) || invalid.Input != "broken" {
		t.Errorf("invalid identifier returned %v", err)
	}
}

func TestReleaseGateRequiresACompleteUnshardedReportAndItsReviewedExceptions(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	if err := verify(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing native report returned %v", err)
	}
	for _, dir := range []string{"mjul-report", "tools/mutation"} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const src = "package p\nvar value = true\n"
	key, err := identity.NewKey(identity.Fields{Module: "example.org/p", File: "p.go", Operator: "boolean", Variant: "true-to-false",
		Start: identity.Position{Line: 2, Column: 13}, End: identity.Position{Line: 2, Column: 17}, Original: "true", Replacement: "false"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := report.NewMutant(key, "p.go", []byte(src), nil)
	if err != nil {
		t.Fatal(err)
	}
	m.Verdict, m.Reason = "NoCoverage", "no test reached the key"
	r := report.Report{Files: map[string]string{"p.go": src}, Mutants: []report.Mutant{m}, Selection: []string{m.ID}, Skips: []report.Skip{},
		SchemaVersion: 1, Shard: "1/1", Threshold: "0.00%"}
	write := func(value report.Report) {
		t.Helper()
		if err := value.Conclude(); err != nil {
			t.Fatal(err)
		}
		if err := value.Validate(); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join("mjul-report", "report.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(r)
	if err := verify(); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing survivor list returned %v", err)
	}
	if err := os.WriteFile(filepath.Join("tools", "mutation", "survivors.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verify(); err != nil {
		t.Fatalf("complete native report failed the gate: %v", err)
	}
	if err := os.WriteFile(filepath.Join("tools", "mutation", "survivors.txt"), []byte(m.ID+" stale reason\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verify(); err == nil || !strings.Contains(err.Error(), "unused survivor explanation for "+m.ID) {
		t.Errorf("stale explanation: %v", err)
	}
	if err := os.WriteFile(filepath.Join("tools", "mutation", "survivors.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("mjul-report", "report.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	var syntax *json.SyntaxError
	if err := verify(); !errors.As(err, &syntax) {
		t.Errorf("unreadable native report: %v", err)
	}
	invalid := r
	if err := invalid.Conclude(); err != nil {
		t.Fatal(err)
	}
	invalid.SchemaVersion++
	encoded, err := json.Marshal(invalid)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verify(); err == nil || !strings.Contains(err.Error(), "invalid native report header") {
		t.Errorf("unsupported report version: %v", err)
	}
	first, err := shard.New(1, 2)
	if err != nil {
		t.Fatal(err)
	}
	containing := "2/2"
	if first.Holds(key.ID()) {
		containing = "1/2"
	}
	for name, change := range map[string]func(*report.Report){
		"interrupted": func(r *report.Report) { r.Interrupted = true },
		"empty":       func(r *report.Report) { r.Mutants, r.Selection = []report.Mutant{}, []string{} },
		"sharded":     func(r *report.Report) { r.Shard = containing },
	} {
		t.Run(name, func(t *testing.T) {
			changed := r
			if err := changed.Conclude(); err != nil {
				t.Fatal(err)
			}
			change(&changed)
			write(changed)
			if err := verify(); err == nil {
				t.Errorf("accepted a %s report", name)
			}
		})
	}
}
