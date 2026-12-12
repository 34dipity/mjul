package verdict_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/P4suta/mjul/internal/core/verdict"
)

func TestEachVerdictHasOneNameStrykerStatusAndBucket(t *testing.T) {
	want := []struct {
		verdict verdict.Verdict
		name    string
		stryker string
		bucket  verdict.Bucket
	}{
		{verdict.Killed, "Killed", "Killed", verdict.Detected},
		{verdict.Timeout, "Timeout", "Timeout", verdict.Detected},
		{verdict.Survived, "Survived", "Survived", verdict.Undetected},
		{verdict.NoCoverage, "NoCoverage", "NoCoverage", verdict.Undetected},
		{verdict.CompileError, "CompileError", "CompileError", verdict.Invalid},
		{verdict.Ignored, "Ignored", "Ignored", verdict.Excluded},
		{verdict.Inconclusive, "Inconclusive", "RuntimeError", verdict.Invalid},
	}
	all := verdict.All()
	if len(all) != len(want) {
		t.Fatalf("All() has %d verdicts, want %d", len(all), len(want))
	}
	for i, w := range want {
		v := all[i]
		if v != w.verdict || v.String() != w.name || v.StrykerStatus() != w.stryker || v.Bucket() != w.bucket {
			t.Errorf("verdict %d = %s, %s, %s; want %s, %s, %s",
				i, v, v.StrykerStatus(), v.Bucket(), w.name, w.stryker, w.bucket)
		}
		parsed, err := verdict.Parse(w.name)
		if err != nil || parsed != w.verdict {
			t.Errorf("Parse(%q) = %s, %v", w.name, parsed, err)
		}
	}
}

func TestEachVerdictHasItsOwnOneLineDescription(t *testing.T) {
	seen := map[string]bool{}
	for _, v := range verdict.All() {
		d := v.Description()
		if d == "" || seen[d] || strings.ContainsAny(d, "\n`|") || strings.HasSuffix(d, ".") {
			t.Errorf("%s has the description %q", v, d)
		}
		seen[d] = true
	}
	if d := verdict.Verdict(0).Description(); d != "" {
		t.Errorf("an unknown verdict has the description %q", d)
	}
}

func TestParseRefusesAnythingButAVerdictName(t *testing.T) {
	for _, s := range []string{"", "killed", "KILLED", "RuntimeError", "Pending", " Killed"} {
		_, err := verdict.Parse(s)
		var unknown *verdict.UnknownError
		if !errors.As(err, &unknown) || unknown.Name != s || !strings.Contains(err.Error(), "is not a verdict") {
			t.Errorf("Parse(%q) error = %v, want an UnknownError naming it", s, err)
		}
	}
}

func TestCountRefusesAValueOutsideTheVocabulary(t *testing.T) {
	_, err := verdict.Count([]verdict.Verdict{verdict.Killed, verdict.Verdict(0)})
	var outside *verdict.OutsideError
	if !errors.As(err, &outside) || outside.Index != 1 || !strings.Contains(err.Error(), "verdict 0 at index 1") {
		t.Fatalf("Count error = %v, want an OutsideError at index 1", err)
	}
}

type strykerMetrics struct {
	detected, valid, covered int
}

func strykerFormula(statuses []string) strykerMetrics {
	count := map[string]int{}
	for _, s := range statuses {
		count[s]++
	}
	detected := count["Timeout"] + count["Killed"]
	undetected := count["Survived"] + count["NoCoverage"]
	return strykerMetrics{
		detected: detected,
		valid:    undetected + detected,
		covered:  detected + count["Survived"],
	}
}

func verdicts() *rapid.Generator[[]verdict.Verdict] {
	return rapid.SliceOf(rapid.SampledFrom(verdict.All()))
}

func TestMutationScoreEqualsTheStrykerFormulaOverTheMappedStatuses(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		vs := verdicts().Draw(t, "verdicts")
		statuses := make([]string, len(vs))
		for i, v := range vs {
			statuses[i] = v.StrykerStatus()
		}
		want := strykerFormula(statuses)
		tally, err := verdict.Count(vs)
		if err != nil {
			t.Fatal(err)
		}
		score := tally.MutationScore()
		if score.Defined() != (want.valid > 0) {
			t.Fatalf("Defined() = %t with %d valid mutants", score.Defined(), want.valid)
		}
		if num, den := score.Fraction(); num != want.detected || den != want.valid {
			t.Fatalf("score %d/%d, Stryker %d/%d", num, den, want.detected, want.valid)
		}
		if num, den := tally.CoveredScore().Fraction(); num != want.detected || den != want.covered {
			t.Fatalf("covered score %d/%d, Stryker %d/%d", num, den, want.detected, want.covered)
		}
		if tally.Total() != len(vs) {
			t.Fatalf("Total() = %d, want %d", tally.Total(), len(vs))
		}
		for _, v := range verdict.All() {
			n := 0
			for _, w := range vs {
				if w == v {
					n++
				}
			}
			if tally.Of(v) != n {
				t.Fatalf("Of(%s) = %d, want %d", v, tally.Of(v), n)
			}
		}
	})
}

func TestScorePrintsTruncatedHundredthsOrUndefined(t *testing.T) {
	cases := []struct {
		vs   []verdict.Verdict
		want string
	}{
		{nil, "undefined"},
		{[]verdict.Verdict{verdict.Ignored, verdict.CompileError, verdict.Inconclusive}, "undefined"},
		{[]verdict.Verdict{verdict.Killed}, "100.00%"},
		{[]verdict.Verdict{verdict.Survived}, "0.00%"},
		{[]verdict.Verdict{verdict.Killed, verdict.Timeout, verdict.Survived}, "66.66%"},
		{[]verdict.Verdict{verdict.Killed, verdict.NoCoverage, verdict.NoCoverage}, "33.33%"},
	}
	for _, c := range cases {
		tally, err := verdict.Count(c.vs)
		if err != nil {
			t.Fatal(err)
		}
		if got := tally.MutationScore().String(); got != c.want {
			t.Errorf("score of %v = %s, want %s", c.vs, got, c.want)
		}
	}
}

func TestParseThresholdAcceptsAPercentageWithUpToTwoDecimals(t *testing.T) {
	cases := map[string]string{
		"0":      "0.00%",
		"00":     "0.00%",
		"7":      "7.00%",
		"80":     "80.00%",
		"80.5":   "80.50%",
		"66.67":  "66.67%",
		"99.99":  "99.99%",
		"100":    "100.00%",
		"100.0":  "100.00%",
		"100.00": "100.00%",
	}
	for input, want := range cases {
		threshold, err := verdict.ParseThreshold(input)
		if err != nil {
			t.Errorf("ParseThreshold(%q): %v", input, err)
			continue
		}
		if threshold.String() != want {
			t.Errorf("ParseThreshold(%q) = %s, want %s", input, threshold, want)
		}
	}
}

func TestParseThresholdRefusesEveryOtherString(t *testing.T) {
	for _, input := range []string{
		"", "-1", "100.01", "101", "080", "80.125", ".5", "5.", "80%", " 80", "80 ", "1e2", "eighty", "+80", "80,5",
	} {
		_, err := verdict.ParseThreshold(input)
		var invalid *verdict.ThresholdError
		if !errors.As(err, &invalid) || invalid.Input != input || !strings.Contains(err.Error(), "from 0 to 100") {
			t.Errorf("ParseThreshold(%q) error = %v, want a ThresholdError naming it", input, err)
		}
	}
}

func TestThresholdJudgesTheScoreExactly(t *testing.T) {
	count := func(killed, survived int) verdict.Tally {
		vs := make([]verdict.Verdict, 0, killed+survived)
		for range killed {
			vs = append(vs, verdict.Killed)
		}
		for range survived {
			vs = append(vs, verdict.Survived)
		}
		tally, err := verdict.Count(vs)
		if err != nil {
			t.Fatal(err)
		}
		return tally
	}
	cases := []struct {
		threshold string
		tally     verdict.Tally
		want      verdict.Judgment
	}{
		{"80", count(4, 1), verdict.Met},
		{"80", count(79, 21), verdict.Missed},
		{"66.67", count(2, 1), verdict.Missed},
		{"66.66", count(2, 1), verdict.Met},
		{"100", count(1, 0), verdict.Met},
		{"0", count(0, 1), verdict.Met},
		{"100", count(0, 0), verdict.Vacuous},
		{"0", count(0, 0), verdict.Vacuous},
	}
	for _, c := range cases {
		threshold, err := verdict.ParseThreshold(c.threshold)
		if err != nil {
			t.Fatal(err)
		}
		if got := threshold.Judge(c.tally.MutationScore()); got != c.want {
			t.Errorf("%s over %s = %s, want %s", threshold, c.tally.MutationScore(), got, c.want)
		}
	}
}

func TestAThresholdIsMetExactlyWhenThePrintedScoreReachesIt(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		tally, err := verdict.Count(verdicts().Draw(t, "verdicts"))
		if err != nil {
			t.Fatal(err)
		}
		score := tally.MutationScore()
		if !score.Defined() {
			t.Skip("no scored mutant")
		}
		hundredths := rapid.IntRange(0, 10000).Draw(t, "hundredths")
		threshold, err := verdict.ParseThreshold(fmt.Sprintf("%d.%02d", hundredths/100, hundredths%100))
		if err != nil {
			t.Fatal(err)
		}
		printed, err := verdict.ParseThreshold(strings.TrimSuffix(score.String(), "%"))
		if err != nil {
			t.Fatalf("the printed score %s is not a threshold: %v", score, err)
		}
		met := threshold.Judge(score) == verdict.Met
		reached := printed.Hundredths() >= threshold.Hundredths()
		if met != reached {
			t.Fatalf("%s met = %t over %s, printed reaches it = %t", threshold, met, score, reached)
		}
	})
}

func TestEveryJudgmentAndBucketHasADistinctName(t *testing.T) {
	if verdict.Judgment(-1).String() != "Judgment(-1)" || verdict.Bucket(-1).String() != "Bucket(-1)" || verdict.Verdict(-1).String() != "Verdict(-1)" {
		t.Error("unknown values must identify their type and numeric value")
	}
	names := []string{}
	for _, j := range verdict.Judgments() {
		names = append(names, j.String())
	}
	if !slices.Equal(names, []string{"met", "missed", "vacuous"}) {
		t.Errorf("judgment names %v", names)
	}
	names = nil
	for _, b := range verdict.Buckets() {
		names = append(names, b.String())
	}
	if !slices.Equal(names, []string{"detected", "undetected", "invalid", "excluded"}) {
		t.Errorf("bucket names %v", names)
	}
}

func TestUnknownVerdictsHaveNoCount(t *testing.T) {
	counts, err := verdict.Count([]verdict.Verdict{verdict.Killed})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []verdict.Verdict{0, verdict.Inconclusive + 1} {
		if n := counts.Of(v); n != 0 {
			t.Errorf("unknown verdict %d counted %d times", v, n)
		}
	}
}
