package outcome

import (
	"strconv"

	"github.com/P4suta/mjul/internal/core/verdict"
)

type Outcome int

const (
	Passed Outcome = iota + 1
	ThresholdMissed
	UsageError
	BaselineFailed
	Incomplete
	ToolFailure
)

func All() []Outcome {
	return []Outcome{Passed, ThresholdMissed, UsageError, BaselineFailed, Incomplete, ToolFailure}
}

func (o Outcome) ExitStatus() int {
	switch o {
	case Passed:
		return 0
	case ThresholdMissed:
		return 1
	case UsageError:
		return 2
	case BaselineFailed:
		return 3
	case Incomplete:
		return 4
	case ToolFailure:
		return 5
	}
	return 5
}

func (o Outcome) Description() string {
	switch o {
	case Passed:
		return "The run completed, and every threshold held"
	case ThresholdMissed:
		return "The run completed, and a threshold failed"
	case UsageError:
		return "The command line, the configuration, or a suppression is invalid"
	case BaselineFailed:
		return "The project's tests failed or didn't build without a mutant"
	case Incomplete:
		return "An interruption or an Inconclusive verdict left mutants without a conclusive verdict"
	case ToolFailure:
		return "mjul or its environment failed"
	}
	return ""
}

func (o Outcome) String() string {
	switch o {
	case Passed:
		return "passed"
	case ThresholdMissed:
		return "threshold missed"
	case UsageError:
		return "usage error"
	case BaselineFailed:
		return "baseline failed"
	case Incomplete:
		return "incomplete"
	case ToolFailure:
		return "tool failure"
	}
	return "Outcome(" + strconv.Itoa(int(o)) + ")"
}

type Completion struct {
	Interrupted bool
	Tally       verdict.Tally
	Threshold   verdict.Threshold
}

func Conclude(c Completion) Outcome {
	if c.Interrupted || c.Tally.Of(verdict.Inconclusive) > 0 {
		return Incomplete
	}
	switch c.Threshold.Judge(c.Tally.MutationScore()) {
	case verdict.Met, verdict.Vacuous:
		return Passed
	case verdict.Missed:
		return ThresholdMissed
	}
	return ToolFailure
}
