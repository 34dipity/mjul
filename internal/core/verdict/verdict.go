package verdict

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type Verdict int

const (
	Killed Verdict = iota + 1
	Timeout
	Survived
	NoCoverage
	CompileError
	Ignored
	Inconclusive
)

func All() []Verdict {
	return []Verdict{Killed, Timeout, Survived, NoCoverage, CompileError, Ignored, Inconclusive}
}

func (v Verdict) known() bool {
	return v >= Killed && v <= Inconclusive
}

func (v Verdict) String() string {
	switch v {
	case Killed:
		return "Killed"
	case Timeout:
		return "Timeout"
	case Survived:
		return "Survived"
	case NoCoverage:
		return "NoCoverage"
	case CompileError:
		return "CompileError"
	case Ignored:
		return "Ignored"
	case Inconclusive:
		return "Inconclusive"
	}
	return "Verdict(" + strconv.Itoa(int(v)) + ")"
}

func (v Verdict) Description() string {
	switch v {
	case Killed:
		return "The witness exists, and a reaching test failed, the binary crashed, or it exceeded its memory limit"
	case Timeout:
		return "The run exceeded its time limit, and a rerun with twice the limit did too"
	case Survived:
		return "The witness exists, and every reaching test passed"
	case NoCoverage:
		return "No test reached the mutant in the baseline"
	case CompileError:
		return "Type checking or compilation rejected the candidate"
	case Ignored:
		return "A suppression directive or setting excluded the mutant"
	case Inconclusive:
		return "A reached mutant left no witness, or a rerun contradicted the first run"
	}
	return ""
}

func (v Verdict) StrykerStatus() string {
	switch v {
	case Killed, Timeout, Survived, NoCoverage, CompileError, Ignored:
		return v.String()
	case Inconclusive:
		return "RuntimeError"
	}
	return ""
}

func (v Verdict) Bucket() Bucket {
	switch v {
	case Killed, Timeout:
		return Detected
	case Survived, NoCoverage:
		return Undetected
	case CompileError, Inconclusive:
		return Invalid
	case Ignored:
		return Excluded
	}
	return 0
}

type UnknownError struct {
	Name string
}

func (e *UnknownError) Error() string {
	return fmt.Sprintf("%q is not a verdict", e.Name)
}

func Parse(s string) (Verdict, error) {
	for _, v := range All() {
		if v.String() == s {
			return v, nil
		}
	}
	return 0, &UnknownError{Name: s}
}

type Bucket int

const (
	Detected Bucket = iota + 1
	Undetected
	Invalid
	Excluded
)

func Buckets() []Bucket {
	return []Bucket{Detected, Undetected, Invalid, Excluded}
}

func (b Bucket) String() string {
	switch b {
	case Detected:
		return "detected"
	case Undetected:
		return "undetected"
	case Invalid:
		return "invalid"
	case Excluded:
		return "excluded"
	}
	return "Bucket(" + strconv.Itoa(int(b)) + ")"
}

type OutsideError struct {
	Index   int
	Verdict Verdict
}

func (e *OutsideError) Error() string {
	return fmt.Sprintf("verdict %d at index %d is outside the vocabulary", int(e.Verdict), e.Index)
}

type Tally struct {
	counts [Inconclusive + 1]int
}

func Count(vs []Verdict) (Tally, error) {
	var t Tally
	for i, v := range vs {
		if !v.known() {
			return Tally{}, &OutsideError{Index: i, Verdict: v}
		}
		t.counts[v]++
	}
	return t, nil
}

func (t Tally) Of(v Verdict) int {
	if !v.known() {
		return 0
	}
	return t.counts[v]
}

func (t Tally) Total() int {
	total := 0
	for _, v := range All() {
		total += t.counts[v]
	}
	return total
}

func (t Tally) in(b Bucket) int {
	n := 0
	for _, v := range All() {
		if v.Bucket() == b {
			n += t.counts[v]
		}
	}
	return n
}

func (t Tally) MutationScore() Score {
	detected := t.in(Detected)
	return Score{detected: detected, scored: detected + t.in(Undetected)}
}

func (t Tally) CoveredScore() Score {
	detected := t.in(Detected)
	return Score{detected: detected, scored: detected + t.counts[Survived]}
}

type Score struct {
	detected int
	scored   int
}

func (s Score) Defined() bool {
	return s.scored > 0
}

func (s Score) Fraction() (detected, scored int) {
	return s.detected, s.scored
}

func (s Score) hundredths() int {
	return s.detected * 10000 / s.scored
}

func (s Score) String() string {
	if !s.Defined() {
		return "undefined"
	}
	return formatHundredths(s.hundredths()) + "%"
}

func formatHundredths(h int) string {
	return fmt.Sprintf("%d.%02d", h/100, h%100)
}

type Threshold struct {
	hundredths int
}

type ThresholdError struct {
	Input string
}

func (e *ThresholdError) Error() string {
	return fmt.Sprintf("%q is not a percentage from 0 to 100 with at most two decimals", e.Input)
}

var thresholdPattern = regexp.MustCompile(`^(?:100(?:\.0{1,2})?|[0-9]{1,2}(?:\.[0-9]{1,2})?)$`)

func ParseThreshold(s string) (Threshold, error) {
	if !thresholdPattern.MatchString(s) {
		return Threshold{}, &ThresholdError{Input: s}
	}
	whole, fraction, _ := strings.Cut(s, ".")
	fraction = (fraction + "00")[:2]
	w, err := strconv.Atoi(whole)
	if err != nil {
		return Threshold{}, &ThresholdError{Input: s}
	}
	f, err := strconv.Atoi(fraction)
	if err != nil {
		return Threshold{}, &ThresholdError{Input: s}
	}
	return Threshold{hundredths: w*100 + f}, nil
}

func (t Threshold) Hundredths() int {
	return t.hundredths
}

func (t Threshold) String() string {
	return formatHundredths(t.hundredths) + "%"
}

type Judgment int

const (
	Met Judgment = iota + 1
	Missed
	Vacuous
)

func Judgments() []Judgment {
	return []Judgment{Met, Missed, Vacuous}
}

func (j Judgment) String() string {
	switch j {
	case Met:
		return "met"
	case Missed:
		return "missed"
	case Vacuous:
		return "vacuous"
	}
	return "Judgment(" + strconv.Itoa(int(j)) + ")"
}

func (t Threshold) Judge(s Score) Judgment {
	switch {
	case !s.Defined():
		return Vacuous
	case s.detected*10000 >= t.hundredths*s.scored:
		return Met
	}
	return Missed
}
