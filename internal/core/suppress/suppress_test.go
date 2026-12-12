package suppress_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/P4suta/mjul/internal/core/catalog"
	"github.com/P4suta/mjul/internal/core/filter"
	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/suppress"
)

func TestParseTargetNamesEveryOperatorAnOperatorOrAVariant(t *testing.T) {
	for _, s := range []string{"*", "arithmetic", "arithmetic/add-to-sub", "loop-control/break-to-continue"} {
		target, err := suppress.ParseTarget(s)
		if err != nil {
			t.Errorf("ParseTarget(%q): %v", s, err)
			continue
		}
		if target.String() != s {
			t.Errorf("ParseTarget(%q).String() = %q", s, target)
		}
	}
	cases := []struct {
		target, operator, variant string
		want                      bool
	}{
		{"*", "bitwise", "shl-to-shr", true},
		{"arithmetic", "arithmetic", "mul-to-div", true},
		{"arithmetic", "assignment", "add-to-sub", false},
		{"arithmetic/add-to-sub", "arithmetic", "add-to-sub", true},
		{"arithmetic/add-to-sub", "arithmetic", "sub-to-add", false},
		{"arithmetic/add-to-sub", "assignment", "add-to-sub", false},
	}
	for _, c := range cases {
		target, err := suppress.ParseTarget(c.target)
		if err != nil {
			t.Fatal(err)
		}
		if got := target.Covers(c.operator, c.variant); got != c.want {
			t.Errorf("%s covers %s/%s = %t", c.target, c.operator, c.variant, got)
		}
	}
}

func TestParseTargetRefusesUnknownNames(t *testing.T) {
	var operator *catalog.UnknownOperatorError
	for _, s := range []string{"", "nope", "Arithmetic", "*/add-to-sub", "/add-to-sub"} {
		if _, err := suppress.ParseTarget(s); !errors.As(err, &operator) {
			t.Errorf("ParseTarget(%q) error = %v, want an unknown operator", s, err)
		}
	}
	var variant *suppress.UnknownVariantError
	for _, s := range []string{"arithmetic/", "arithmetic/nope", "arithmetic/lt-to-le", "arithmetic/add-to-sub/x"} {
		_, err := suppress.ParseTarget(s)
		if !errors.As(err, &variant) || variant.Operator != catalog.Arithmetic {
			t.Errorf("ParseTarget(%q) error = %v, want an unknown variant of arithmetic", s, err)
		}
	}
	_, err := suppress.ParseTarget("arithmetic/nope")
	const want = `"nope" is not a variant of arithmetic; its variants are add-to-sub, sub-to-add, mul-to-div, div-to-mul, rem-to-mul`
	if err == nil || err.Error() != want {
		t.Errorf("error text = %v", err)
	}
}

func targetNames(targets []suppress.Target) []string {
	var names []string
	for _, target := range targets {
		names = append(names, target.String())
	}
	return names
}

func TestParseDirectiveReadsTargetsAndReason(t *testing.T) {
	cases := []struct {
		comment string
		targets []string
		reason  string
	}{
		{"//mjul:ignore arithmetic the log line is not observable", []string{"arithmetic"}, "the log line is not observable"},
		{"//mjul:ignore arithmetic/add-to-sub,boundary equivalent at the call site", []string{"arithmetic/add-to-sub", "boundary"}, "equivalent at the call site"},
		{"//mjul:ignore\t*\tgenerated  code \t", []string{"*"}, "generated  code"},
	}
	for _, c := range cases {
		d, ok, err := suppress.ParseDirective(c.comment)
		if err != nil || !ok {
			t.Errorf("ParseDirective(%q) = %t, %v", c.comment, ok, err)
			continue
		}
		if got := targetNames(d.Targets()); !slices.Equal(got, c.targets) {
			t.Errorf("targets of %q = %q", c.comment, got)
		}
		if d.Reason() != c.reason {
			t.Errorf("reason of %q = %q", c.comment, d.Reason())
		}
	}
	for _, comment := range []string{"mjul:ignore * outside a comment", "// an ordinary comment", "//go:generate stringer", "/* a block */", "//mjulish", "// mention mjul:ignore later"} {
		if _, ok, err := suppress.ParseDirective(comment); ok || err != nil {
			t.Errorf("ParseDirective(%q) = %t, %v, want no directive", comment, ok, err)
		}
	}
}

func TestParseDirectiveRefusesAMalformedDirective(t *testing.T) {
	cases := []struct {
		comment string
		problem suppress.Problem
	}{
		{"//mjul:skip arithmetic reason", suppress.UnknownVerb},
		{"//mjul:", suppress.UnknownVerb},
		{"//mjul: ignore arithmetic reason", suppress.UnknownVerb},
		{"//mjul:ignorearithmetic reason", suppress.UnknownVerb},
		{"// mjul:ignore arithmetic reason", suppress.MisplacedPrefix},
		{"/*mjul:ignore arithmetic reason*/", suppress.MisplacedPrefix},
		{"/* mjul:ignore arithmetic reason */", suppress.MisplacedPrefix},
		{"//mjul:ignore", suppress.MissingTargets},
		{"//mjul:ignore   ", suppress.MissingTargets},
		{"//mjul:ignore arithmetic", suppress.MissingReason},
		{"//mjul:ignore arithmetic \t ", suppress.MissingReason},
		{"//mjul:ignore nope reason", suppress.InvalidTarget},
		{"//mjul:ignore arithmetic, reason", suppress.InvalidTarget},
		{"//mjul:ignore arithmetic/nope reason", suppress.InvalidTarget},
	}
	for _, c := range cases {
		_, ok, err := suppress.ParseDirective(c.comment)
		var refused *suppress.DirectiveError
		if ok || !errors.As(err, &refused) || refused.Problem != c.problem || refused.Comment != c.comment {
			t.Errorf("ParseDirective(%q) = %t, %v, want %v", c.comment, ok, err, c.problem)
		}
	}
	_, _, err := suppress.ParseDirective("//mjul:ignore arithmetic/nope reason")
	var variant *suppress.UnknownVariantError
	if !errors.As(err, &variant) {
		t.Errorf("an invalid target must carry its cause, got %v", err)
	}
}

func TestEveryProblemHasADistinctDescription(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range suppress.Problems() {
		s := p.String()
		if s == "" || seen[s] {
			t.Errorf("problem %d has the description %q", int(p), s)
		}
		seen[s] = true
	}
	if len(seen) != 10 {
		t.Errorf("Problems() = %v", suppress.Problems())
	}
	if s := suppress.Problem(0).String(); s != "Problem(0)" {
		t.Errorf("Problem(0).String() = %q", s)
	}
}

func TestDirectiveDiagnosticsNameTheCommentAndPreserveAnUnderlyingCause(t *testing.T) {
	for _, tc := range []struct {
		comment, message string
		hasCause         bool
	}{
		{"//mjul:ignore arithmetic", `the comment "//mjul:ignore arithmetic" gives no reason`, false},
		{"//mjul:ignore arithmetic/bad reason", `the comment "//mjul:ignore arithmetic/bad reason" names an unknown operator or variant: "bad" is not a variant`, true},
	} {
		_, _, err := suppress.ParseDirective(tc.comment)
		var directive *suppress.DirectiveError
		if !errors.As(err, &directive) {
			t.Fatalf("ParseDirective(%q) returned %v", tc.comment, err)
		}
		matches := directive.Error() == tc.message
		if tc.hasCause {
			matches = strings.HasPrefix(directive.Error(), tc.message)
		}
		if !matches || (errors.Unwrap(directive) != nil) != tc.hasCause {
			t.Errorf("diagnostic for %q = %q with cause %v", tc.comment, directive, errors.Unwrap(directive))
		}
	}
}

func TestFromSettingRefusesAnIncompleteSetting(t *testing.T) {
	const id = "0123456789abcdef"
	cases := []struct {
		setting suppress.Setting
		problem suppress.Problem
	}{
		{suppress.Setting{Files: []string{"gen/**"}}, suppress.MissingReason},
		{suppress.Setting{Files: []string{"gen/**"}, Reason: " \t"}, suppress.MissingReason},
		{suppress.Setting{Reason: "r"}, suppress.MissingScope},
		{suppress.Setting{Operators: []string{"arithmetic"}, Reason: "r"}, suppress.MissingScope},
		{suppress.Setting{Files: []string{"gen/**"}, Mutants: []string{id}, Reason: "r"}, suppress.BothScopes},
		{suppress.Setting{Mutants: []string{id}, Operators: []string{"arithmetic"}, Reason: "r"}, suppress.NarrowedMutants},
		{suppress.Setting{Files: []string{"gen/"}, Reason: "r"}, suppress.InvalidFile},
		{suppress.Setting{Mutants: []string{"0123"}, Reason: "r"}, suppress.InvalidMutant},
		{suppress.Setting{Files: []string{"gen/**"}, Operators: []string{"nope"}, Reason: "r"}, suppress.InvalidTarget},
	}
	for i, c := range cases {
		_, err := suppress.FromSetting(i+1, c.setting)
		var refused *suppress.SettingError
		if !errors.As(err, &refused) || refused.Problem != c.problem || refused.Index != i+1 {
			t.Errorf("FromSetting(%+v) error = %v, want %v", c.setting, err, c.problem)
		}
	}
	_, err := suppress.FromSetting(4, suppress.Setting{Files: []string{"gen/"}, Reason: "r"})
	var glob *filter.GlobError
	if !errors.As(err, &glob) {
		t.Errorf("an invalid file pattern must carry its cause, got %v", err)
	}
	if err == nil || err.Error() != `suppression #4: the pattern "gen/" ends with a slash; write dir/** for a directory` {
		t.Errorf("error text = %q", err)
	}
	_, err = suppress.FromSetting(5, suppress.Setting{Reason: "r"})
	if err == nil || err.Error() != "suppression #5 names neither files nor mutants" {
		t.Errorf("error text = %q", err)
	}
}

func TestFromDirectiveRefusesAnEmptySpan(t *testing.T) {
	d, _, err := suppress.ParseDirective("//mjul:ignore * generated")
	if err != nil {
		t.Fatal(err)
	}
	for _, span := range [][2]int{{0, 1}, {3, 2}, {-1, 4}} {
		_, err := suppress.FromDirective(d, "a.go", span[0], span[1])
		var refused *suppress.SpanError
		if !errors.As(err, &refused) || refused.First != span[0] || refused.Last != span[1] || !strings.Contains(err.Error(), "a.go") {
			t.Errorf("FromDirective(%v) error = %v", span, err)
		}
	}
	if _, err := suppress.FromDirective(d, "", 1, 1); err == nil {
		t.Error("FromDirective must refuse an empty file")
	}
}

type fataler interface {
	Helper()
	Fatal(args ...any)
}

func key(t fataler, file string, first, last int, operator, variant string) identity.Key {
	t.Helper()
	k, err := identity.NewKey(identity.Fields{
		Module:      "example.com/m",
		File:        file,
		Start:       identity.Position{Line: first, Column: 1},
		End:         identity.Position{Line: last, Column: 2},
		Operator:    operator,
		Variant:     variant,
		Original:    fmt.Sprintf("o%d", first),
		Replacement: fmt.Sprintf("r%d", last),
	})
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func directive(t *testing.T, comment, file string, first, last int) suppress.Rule {
	t.Helper()
	d, ok, err := suppress.ParseDirective(comment)
	if err != nil || !ok {
		t.Fatalf("ParseDirective(%q) = %t, %v", comment, ok, err)
	}
	r, err := suppress.FromDirective(d, file, first, last)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func setting(t *testing.T, index int, s suppress.Setting) suppress.Rule {
	t.Helper()
	r, err := suppress.FromSetting(index, s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestApplyIgnoresCoveredMutantsWithTheFirstReasonAndReportsUnusedRules(t *testing.T) {
	add := key(t, "pkg/a.go", 10, 10, "arithmetic", "add-to-sub")
	spanning := key(t, "pkg/a.go", 9, 11, "boundary", "lt-to-le")
	generated := key(t, "gen/b.go", 3, 3, "arithmetic", "mul-to-div")
	named := key(t, "pkg/c.go", 7, 7, "logical", "and-to-or")
	free := key(t, "pkg/a.go", 20, 20, "arithmetic", "add-to-sub")

	rules := []suppress.Rule{
		directive(t, "//mjul:ignore arithmetic,boundary the log line is not observable", "pkg/a.go", 10, 10),
		directive(t, "//mjul:ignore loop-control no loop here", "pkg/a.go", 30, 40),
		setting(t, 1, suppress.Setting{Files: []string{"gen/**", "pkg/a.go"}, Operators: []string{"arithmetic/mul-to-div"}, Reason: "generated"}),
		setting(t, 2, suppress.Setting{Mutants: []string{named.ID().String()}, Reason: "equivalent"}),
		setting(t, 3, suppress.Setting{Files: []string{"pkg/**"}, Operators: []string{"boundary"}, Reason: "shadowed"}),
		setting(t, 4, suppress.Setting{Files: []string{"vendor/**"}, Reason: "unused"}),
	}
	applied := suppress.Apply(rules, []identity.Key{add, spanning, generated, named, free})
	for _, c := range []struct {
		key    identity.Key
		reason string
		origin string
	}{
		{add, "the log line is not observable", "pkg/a.go:10"},
		{spanning, "the log line is not observable", "pkg/a.go:10"},
		{generated, "generated", "suppression #1"},
		{named, "equivalent", "suppression #2"},
	} {
		rule, ok := applied.Ignored(c.key.ID())
		if !ok || rule.Reason() != c.reason || rule.String() != c.origin {
			t.Errorf("Ignored(%s) = %v, %t, want %q from %s", c.key.ID(), rule, ok, c.reason, c.origin)
		}
	}
	if rule, ok := applied.Ignored(free.ID()); ok {
		t.Errorf("Ignored(free) = %v", rule)
	}
	var unused []string
	for _, rule := range applied.Unused() {
		unused = append(unused, rule.String())
	}
	if !slices.Equal(unused, []string{"pkg/a.go:30-40", "suppression #4"}) {
		t.Errorf("Unused() = %q", unused)
	}
}

type modelRule struct {
	file        string
	first, last int
	glob        string
	named       int
	operator    string
	variant     string
}

func (m modelRule) targets(f identity.Fields) bool {
	return m.operator == "" || (m.operator == f.Operator && (m.variant == "" || m.variant == f.Variant))
}

func (m modelRule) covers(t *rapid.T, keys []identity.Key, index int) bool {
	f := keys[index].Fields()
	switch {
	case m.named >= 0:
		return m.named == index
	case m.glob != "":
		g, err := filter.ParseGlob(m.glob)
		if err != nil {
			t.Fatal(err)
		}
		return g.Match(f.File) && m.targets(f)
	default:
		return m.file == f.File && f.Start.Line <= m.last && m.first <= f.End.Line && m.targets(f)
	}
}

var (
	modelFiles     = []string{"a.go", "x/b.go", "x/y/c.go"}
	modelGlobs     = []string{"**", "x/**", "a.go", "x/*.go"}
	modelOperators = []catalog.Operator{catalog.Arithmetic, catalog.Boundary, catalog.Logical}
)

func drawKeys(t *rapid.T) []identity.Key {
	var keys []identity.Key
	seen := map[identity.ID]bool{}
	for range rapid.IntRange(0, 12).Draw(t, "keys") {
		o := rapid.SampledFrom(modelOperators).Draw(t, "operator")
		v := rapid.SampledFrom(o.Variants()).Draw(t, "variant")
		first := rapid.IntRange(1, 8).Draw(t, "first")
		last := first + rapid.IntRange(0, 2).Draw(t, "length")
		k := key(t, rapid.SampledFrom(modelFiles).Draw(t, "file"), first, last, o.String(), v.Name)
		if !seen[k.ID()] {
			seen[k.ID()] = true
			keys = append(keys, k)
		}
	}
	return keys
}

func drawRule(t *rapid.T, index int, keys []identity.Key) (modelRule, suppress.Rule) {
	m := modelRule{named: -1}
	targets := "*"
	if rapid.Bool().Draw(t, "narrowed") {
		o := rapid.SampledFrom(modelOperators).Draw(t, "target operator")
		m.operator, targets = o.String(), o.String()
		if rapid.Bool().Draw(t, "variant target") {
			m.variant = rapid.SampledFrom(o.Variants()).Draw(t, "target variant").Name
			targets += "/" + m.variant
		}
	}
	var rule suppress.Rule
	var err error
	switch scope := rapid.IntRange(0, 2).Draw(t, "scope"); {
	case scope == 2 && len(keys) > 0:
		m.named = rapid.IntRange(0, len(keys)-1).Draw(t, "named")
		m.operator, m.variant = "", ""
		rule, err = suppress.FromSetting(index, suppress.Setting{Mutants: []string{keys[m.named].ID().String()}, Reason: "reason"})
	case scope == 1:
		m.glob = rapid.SampledFrom(modelGlobs).Draw(t, "glob")
		var narrowed []string
		if m.operator != "" {
			narrowed = []string{targets}
		}
		rule, err = suppress.FromSetting(index, suppress.Setting{Files: []string{m.glob}, Operators: narrowed, Reason: "reason"})
	default:
		m.file = rapid.SampledFrom(modelFiles).Draw(t, "directive file")
		m.first = rapid.IntRange(1, 10).Draw(t, "directive first")
		m.last = m.first + rapid.IntRange(0, 3).Draw(t, "directive length")
		d, ok, parseErr := suppress.ParseDirective("//mjul:ignore " + targets + " reason")
		if parseErr != nil || !ok {
			t.Fatalf("ParseDirective: %t, %v", ok, parseErr)
		}
		rule, err = suppress.FromDirective(d, m.file, m.first, m.last)
	}
	if err != nil {
		t.Fatal(err)
	}
	return m, rule
}

func TestApplyIgnoresAMutantExactlyWhenARuleCoversIt(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		keys := drawKeys(t)
		var models []modelRule
		var rules []suppress.Rule
		for i := range rapid.IntRange(0, 6).Draw(t, "rules") {
			m, rule := drawRule(t, i+1, keys)
			models = append(models, m)
			rules = append(rules, rule)
		}
		applied := suppress.Apply(rules, keys)
		used := make([]bool, len(rules))
		for index, k := range keys {
			first := -1
			for r, m := range models {
				if m.covers(t, keys, index) {
					used[r] = true
					if first < 0 {
						first = r
					}
				}
			}
			rule, ok := applied.Ignored(k.ID())
			if ok != (first >= 0) {
				t.Fatalf("Ignored(%s) = %t, want %t", k.ID(), ok, first >= 0)
			}
			if ok && rule.String() != rules[first].String() {
				t.Fatalf("Ignored(%s) names %s, want the first covering rule %s", k.ID(), rule, rules[first])
			}
		}
		var want, got []string
		for r, rule := range rules {
			if !used[r] {
				want = append(want, rule.String())
			}
		}
		for _, rule := range applied.Unused() {
			got = append(got, rule.String())
		}
		if !slices.Equal(got, want) {
			t.Fatalf("Unused() = %q, want %q", got, want)
		}
	})
}
