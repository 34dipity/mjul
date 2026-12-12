package verdict

type Observation struct {
	Witness bool `json:"witness"`
	Failed  bool `json:"failed,omitempty"`
	Timeout bool `json:"timeout,omitempty"`
	Memory  bool `json:"memory,omitempty"`
}

func Classify(first Observation, retry *Observation) (Verdict, string) {
	run := first
	if first.Timeout {
		if retry == nil {
			return Inconclusive, "the first timeout has no confirmation run"
		}
		if retry.Witness != first.Witness {
			return Inconclusive, "the activation records disagree between runs"
		}
		run = *retry
	}
	switch {
	case !run.Witness:
		return Inconclusive, "the selected test process left no activation record"
	case run.Timeout:
		return Timeout, "both the first run and the run with twice its limit timed out"
	case run.Memory:
		return Killed, "the active test process exceeded its memory limit"
	case run.Failed:
		return Killed, "the active test process failed"
	default:
		return Survived, "the reaching tests passed with an activation record"
	}
}
