package report

import (
	"fmt"
	"slices"
	"strings"

	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/patch"
	"github.com/P4suta/mjul/internal/core/verdict"
)

type Run struct {
	verdict.Observation
	Test          string `json:"test"`
	ExitCode      int    `json:"exitCode"`
	LimitNanos    int64  `json:"limitNanos"`
	DurationNanos int64  `json:"durationNanos"`
}

type Mutant struct {
	Reused    bool            `json:"reused,omitempty"`
	ID        string          `json:"id"`
	File      string          `json:"file"`
	Key       identity.Fields `json:"key"`
	Verdict   string          `json:"verdict"`
	Reason    string          `json:"reason"`
	Diff      string          `json:"diff"`
	Tests     []string        `json:"tests"`
	Runs      []Run           `json:"runs"`
	Reproduce []string        `json:"reproduce"`
}

type Skip struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Operator string `json:"operator,omitempty"`
	Reason   string `json:"reason"`
}

type Report struct {
	Inputs        string            `json:"inputs"`
	Interrupted   bool              `json:"interrupted,omitempty"`
	SchemaVersion int               `json:"schemaVersion"`
	Shard         string            `json:"shard"`
	Selection     []string          `json:"selection"`
	Files         map[string]string `json:"files"`
	Mutants       []Mutant          `json:"mutants"`
	Skips         []Skip            `json:"skips"`
	Threshold     string            `json:"threshold"`
	Outcome       string            `json:"outcome"`
}

func NewMutant(k identity.Key, file string, source []byte, args []string) (Mutant, error) {
	p, err := patch.Apply(source, k)
	if err != nil {
		return Mutant{}, err
	}
	id := k.ID().String()
	return Mutant{ID: id, File: file, Key: k.Fields(), Diff: p.Diff(file), Tests: []string{}, Runs: []Run{},
		Reproduce: append([]string{"mjul", "run", "--mutant", id}, args...)}, nil
}

func (r Report) Tally() (verdict.Tally, error) {
	vs := make([]verdict.Verdict, 0, len(r.Mutants))
	for _, m := range r.Mutants {
		v, err := verdict.Parse(m.Verdict)
		if err != nil {
			return verdict.Tally{}, err
		}
		vs = append(vs, v)
	}
	return verdict.Count(vs)
}

func (m Mutant) Command() string {
	const shellWord = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-./:%,+="
	args := slices.Clone(m.Reproduce)
	for i, a := range args {
		if a == "" || strings.Trim(a, shellWord) != "" {
			args[i] = "'" + strings.ReplaceAll(a, "'", "'\\''") + "'"
		}
	}
	return strings.Join(args, " ")
}

func (m Mutant) Detail() string {
	return fmt.Sprintf("%s %s %s:%d:%d\n%sTests: %s\n%s\n", m.Verdict, m.ID, m.File, m.Key.Start.Line,
		m.Key.Start.Column, m.Diff, strings.Join(m.Tests, ", "), m.Command())
}
