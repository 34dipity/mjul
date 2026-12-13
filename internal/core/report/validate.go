package report

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/outcome"
	"github.com/P4suta/mjul/internal/core/patch"
	"github.com/P4suta/mjul/internal/core/shard"
	"github.com/P4suta/mjul/internal/core/verdict"
)

func (r Report) Validate() error {
	if r.SchemaVersion != 1 || r.Files == nil || r.Mutants == nil || r.Selection == nil {
		return errors.New("invalid native report header")
	}
	for _, s := range r.Skips {
		if s.Line < 0 || s.Reason == "" {
			return fmt.Errorf("invalid skip at %s:%d", s.File, s.Line)
		}
	}
	part, err := shard.Parse(r.Shard)
	if err != nil {
		return err
	}
	expected := map[string]bool{}
	for _, name := range r.Selection {
		id, err := identity.Parse(name)
		if err != nil {
			return err
		}
		if _, exists := expected[name]; exists {
			return fmt.Errorf("duplicate selected mutant %s", name)
		}
		expected[name] = part.Holds(id)
	}
	for _, m := range r.Mutants {
		k, err := identity.NewKey(m.Key)
		if err != nil {
			return err
		}
		if k.ID().String() != m.ID || !expected[m.ID] {
			return fmt.Errorf("unexpected or duplicate mutant %s", m.ID)
		}
		delete(expected, m.ID)
		source, ok := r.Files[m.File]
		if !ok {
			return fmt.Errorf("missing source %s", m.File)
		}
		p, err := patch.Apply([]byte(source), k)
		if err != nil {
			return err
		}
		if p.Diff(m.File) != m.Diff || m.Reason == "" {
			return fmt.Errorf("invalid diff or empty reason for %s", m.ID)
		}
		if err := m.ValidateRuns(); err != nil {
			return err
		}
	}
	for id, required := range expected {
		if required {
			return fmt.Errorf("missing result for %s", id)
		}
	}
	threshold, err := verdict.ParseThreshold(strings.TrimSuffix(r.Threshold, "%"))
	if err != nil {
		return err
	}
	if threshold.String() != r.Threshold {
		return fmt.Errorf("invalid threshold format %q", r.Threshold)
	}
	t, err := r.Tally()
	if err != nil {
		return err
	}
	want := outcome.Conclude(outcome.Completion{Tally: t, Threshold: threshold, Interrupted: r.Interrupted})
	if r.Outcome != want.String() {
		return fmt.Errorf("reported outcome %q differs from %q", r.Outcome, want)
	}
	return nil
}

func (m Mutant) ValidateRuns() error {
	v, err := verdict.Parse(m.Verdict)
	if err != nil {
		return err
	}
	for _, r := range m.Runs {
		if r.Test == "" || r.LimitNanos <= 0 || r.DurationNanos < 0 {
			return fmt.Errorf("invalid activation record for %s", m.ID)
		}
	}
	switch v {
	case verdict.Killed, verdict.Survived, verdict.Timeout:
		if len(m.Runs) == 0 || len(m.Tests) == 0 {
			return fmt.Errorf("missing activation records for %s", m.ID)
		}
	case verdict.NoCoverage, verdict.CompileError, verdict.Ignored:
		if len(m.Runs) != 0 {
			return fmt.Errorf("unexpected executions for %s", m.ID)
		}
		return nil
	case verdict.Inconclusive:
		return nil
	}
	position := 0
	for i := 0; i < len(m.Runs); i++ {
		r := m.Runs[i]
		if position >= len(m.Tests) || r.Test != m.Tests[position] {
			return fmt.Errorf("invalid activation record for %s", m.ID)
		}
		position++
		var retry *verdict.Observation
		if r.Timeout {
			i++
			if i == len(m.Runs) || m.Runs[i].Test != r.Test || r.LimitNanos > 1<<62-1 || m.Runs[i].LimitNanos != 2*r.LimitNanos {
				return fmt.Errorf("missing timeout confirmation for %s", m.ID)
			}
			retry = &m.Runs[i].Observation
		}
		measured, _ := verdict.Classify(r.Observation, retry)
		last := i == len(m.Runs)-1
		if last && measured != v || !last && measured != verdict.Survived {
			return fmt.Errorf("activation records disagree with %s for %s", v, m.ID)
		}
	}
	if v == verdict.Survived && position != len(m.Tests) {
		return fmt.Errorf("some reaching tests did not run for %s", m.ID)
	}
	return nil
}

func Merge(reports []Report) (Report, error) {
	if len(reports) == 0 {
		return Report{}, errors.New("no reports to merge")
	}
	first := reports[0]
	var parts []shard.Part[Mutant]
	interrupted := false
	for _, r := range reports {
		if err := r.Validate(); err != nil {
			return Report{}, err
		}
		if !maps.Equal(first.Files, r.Files) || first.Threshold != r.Threshold || !slices.Equal(first.Skips, r.Skips) || first.Inputs != r.Inputs {
			return Report{}, errors.New("shards have different campaign inputs")
		}
		interrupted = interrupted || r.Interrupted
		s, err := shard.Parse(r.Shard)
		if err != nil {
			return Report{}, err
		}
		p := shard.Part[Mutant]{Shard: s, Results: map[identity.ID]Mutant{}}
		for _, name := range r.Selection {
			id, err := identity.Parse(name)
			if err != nil {
				return Report{}, err
			}
			p.Selection = append(p.Selection, id)
		}
		for _, m := range r.Mutants {
			id, err := identity.Parse(m.ID)
			if err != nil {
				return Report{}, err
			}
			p.Results[id] = m
		}
		parts = append(parts, p)
	}
	all, err := shard.Merge(parts)
	if err != nil {
		return Report{}, err
	}
	first.Shard, first.Mutants, first.Interrupted = "1/1", []Mutant{}, interrupted
	for _, name := range first.Selection {
		id, err := identity.Parse(name)
		if err != nil {
			return Report{}, err
		}
		first.Mutants = append(first.Mutants, all[id])
	}
	if err := first.Conclude(); err != nil {
		return Report{}, err
	}
	return first, first.Validate()
}

func (r *Report) Conclude() error {
	t, err := r.Tally()
	if err != nil {
		return err
	}
	threshold, err := verdict.ParseThreshold(strings.TrimSuffix(r.Threshold, "%"))
	if err != nil {
		return err
	}
	r.Outcome = outcome.Conclude(outcome.Completion{Tally: t, Threshold: threshold, Interrupted: r.Interrupted}).String()
	return nil
}
