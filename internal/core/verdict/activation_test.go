package verdict_test

import (
	"testing"

	"github.com/P4suta/mjul/internal/core/verdict"
)

func TestClassificationUsesTheWitnessOfTheActualRun(t *testing.T) {
	for _, test := range []struct {
		name  string
		first verdict.Observation
		retry *verdict.Observation
		want  verdict.Verdict
	}{
		{"pass", verdict.Observation{Witness: true}, nil, verdict.Survived},
		{"fail", verdict.Observation{Witness: true, Failed: true}, nil, verdict.Killed},
		{"memory", verdict.Observation{Witness: true, Memory: true}, nil, verdict.Killed},
		{"no pass witness", verdict.Observation{}, nil, verdict.Inconclusive},
		{"no failure witness", verdict.Observation{Failed: true}, nil, verdict.Inconclusive},
		{"unconfirmed timeout", verdict.Observation{Witness: true, Timeout: true}, nil, verdict.Inconclusive},
		{"confirmed timeout", verdict.Observation{Witness: true, Timeout: true}, &verdict.Observation{Witness: true, Timeout: true}, verdict.Timeout},
		{"rerun passed", verdict.Observation{Witness: true, Timeout: true}, &verdict.Observation{Witness: true}, verdict.Survived},
		{"rerun failed", verdict.Observation{Witness: true, Timeout: true}, &verdict.Observation{Witness: true, Failed: true}, verdict.Killed},
		{"contradictory witness", verdict.Observation{Timeout: true}, &verdict.Observation{Witness: true}, verdict.Inconclusive},
		{"lost witness", verdict.Observation{Timeout: true, Witness: true}, &verdict.Observation{}, verdict.Inconclusive},
	} {
		t.Run(test.name, func(t *testing.T) {
			v, reason := verdict.Classify(test.first, test.retry)
			if v != test.want || reason == "" {
				t.Errorf("classification = %s, %q; want %s with reason", v, reason, test.want)
			}
		})
	}
}
