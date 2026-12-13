package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/report"
)

func check(mutants []report.Mutant, exceptions io.Reader) error {
	reasons := map[string]string{}
	lines := bufio.NewScanner(exceptions)
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if line == "" {
			continue
		}
		id, reason, found := strings.Cut(line, " ")
		if _, err := identity.Parse(id); err != nil {
			return err
		}
		if !found || strings.TrimSpace(reason) == "" || reasons[id] != "" {
			return fmt.Errorf("expected one explanation for %s", id)
		}
		reasons[id] = reason
	}
	if err := lines.Err(); err != nil {
		return err
	}
	var findings []error
	for _, m := range mutants {
		switch m.Verdict {
		case "Survived":
			if reasons[m.ID] == "" {
				findings = append(findings, fmt.Errorf("unexplained survivor %s at %s:%d", m.ID, m.File, m.Key.Start.Line))
			}
			delete(reasons, m.ID)
		case "Inconclusive":
			findings = append(findings, fmt.Errorf("inconclusive mutant %s: %s", m.ID, m.Reason))
		}
	}
	for _, id := range slices.Sorted(maps.Keys(reasons)) {
		findings = append(findings, fmt.Errorf("unused survivor explanation for %s", id))
	}
	return errors.Join(findings...)
}

func verify() error {
	data, err := os.ReadFile("mjul-report/report.json")
	if err != nil {
		return err
	}
	var r report.Report
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	if err := r.Validate(); err != nil {
		return err
	}
	if r.Interrupted || r.Shard != "1/1" || len(r.Mutants) == 0 {
		return errors.New("self mutation testing requires a completed, nonempty, unsharded report")
	}
	exceptions, err := os.Open("tools/mutation/survivors.txt")
	if err != nil {
		return err
	}
	return errors.Join(check(r.Mutants, exceptions), exceptions.Close())
}

func main() {
	if err := verify(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
