package catalog_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/P4suta/mjul/internal/core/catalog"
)

type row struct {
	operator catalog.Operator
	name     string
	profile  catalog.Profile
	variants []string
}

func table() []row {
	return []row{
		{catalog.Arithmetic, "arithmetic", catalog.Default, []string{"add-to-sub", "sub-to-add", "mul-to-div", "div-to-mul", "rem-to-mul"}},
		{catalog.Boundary, "boundary", catalog.Default, []string{"lt-to-le", "le-to-lt", "gt-to-ge", "ge-to-gt"}},
		{catalog.NegateComparison, "negate-comparison", catalog.Default, []string{"eq-to-ne", "ne-to-eq", "negate-order"}},
		{catalog.Logical, "logical", catalog.Default, []string{"and-to-or", "or-to-and"}},
		{catalog.NegateCondition, "negate-condition", catalog.Default, []string{"negate-if", "negate-for", "remove-not"}},
		{catalog.Boolean, "boolean", catalog.Default, []string{"true-to-false", "false-to-true"}},
		{catalog.Increment, "increment", catalog.Default, []string{"incr-to-decr", "decr-to-incr"}},
		{catalog.ReturnZero, "return-zero", catalog.Default, []string{"zero"}},
		{catalog.Assignment, "assignment", catalog.Strong, []string{"add-to-sub", "sub-to-add", "mul-to-div", "div-to-mul", "rem-to-mul"}},
		{catalog.CallDeletion, "call-deletion", catalog.Strong, []string{"delete"}},
		{catalog.Bitwise, "bitwise", catalog.Strong, []string{"and-to-or", "or-to-and", "xor-to-and", "and-not-to-and", "shl-to-shr", "shr-to-shl"}},
		{catalog.InvertNegative, "invert-negative", catalog.Strong, []string{"remove-minus"}},
		{catalog.BranchConstant, "branch-constant", catalog.All, []string{"if-true", "if-false", "for-false"}},
		{catalog.StatementDeletion, "statement-deletion", catalog.All, []string{"delete-assignment"}},
		{catalog.LoopControl, "loop-control", catalog.All, []string{"break-to-continue", "continue-to-break"}},
	}
}

func TestTheCatalogPinsEveryOperatorToItsProfileAndVariants(t *testing.T) {
	want := table()
	got := catalog.Operators()
	if len(got) != len(want) {
		t.Fatalf("Operators() has %d operators, want %d", len(got), len(want))
	}
	for i, w := range want {
		o := got[i]
		if o != w.operator || o.String() != w.name || o.Profile() != w.profile {
			t.Errorf("operator %d = %s in %s, want %s in %s", i, o, o.Profile(), w.name, w.profile)
		}
		var names []string
		for _, v := range o.Variants() {
			names = append(names, v.Name)
		}
		if !slices.Equal(names, w.variants) {
			t.Errorf("%s variants = %v, want %v", o, names, w.variants)
		}
		if o.Description() == "" {
			t.Errorf("%s has no description", o)
		}
	}
}

func TestEveryVariantChangesItsTextAndIsUniqueWithinItsOperator(t *testing.T) {
	for _, o := range catalog.Operators() {
		seen := map[string]bool{}
		for _, v := range o.Variants() {
			if seen[v.Name] {
				t.Errorf("%s repeats the variant %s", o, v.Name)
			}
			seen[v.Name] = true
			if v.Before == "" || v.Before == v.After {
				t.Errorf("%s/%s rewrites %q to %q", o, v.Name, v.Before, v.After)
			}
			found, ok := o.Variant(v.Name)
			if !ok || found != v {
				t.Errorf("%s.Variant(%q) = %+v, %t", o, v.Name, found, ok)
			}
		}
		if _, ok := o.Variant("no-such-variant"); ok {
			t.Errorf("%s found a variant that it doesn't have", o)
		}
	}
}

func TestParseOperatorAcceptsEveryNameAndRefusesOthers(t *testing.T) {
	for _, o := range catalog.Operators() {
		parsed, err := catalog.ParseOperator(o.String())
		if err != nil || parsed != o {
			t.Errorf("ParseOperator(%q) = %s, %v", o, parsed, err)
		}
	}
	for _, s := range []string{"", "Arithmetic", "arithmetic ", "conditionals", "default"} {
		_, err := catalog.ParseOperator(s)
		var unknown *catalog.UnknownOperatorError
		if !errors.As(err, &unknown) || unknown.Name != s {
			t.Errorf("ParseOperator(%q) error = %v", s, err)
		}
		if err != nil && !strings.Contains(err.Error(), "arithmetic") {
			t.Errorf("ParseOperator(%q) error %q doesn't list the operators", s, err)
		}
	}
}

func TestProfilesNestAndParse(t *testing.T) {
	names := []string{"default", "strong", "all"}
	profiles := catalog.Profiles()
	if len(profiles) != len(names) {
		t.Fatalf("Profiles() = %v", profiles)
	}
	for i, p := range profiles {
		if p.String() != names[i] {
			t.Errorf("profile %d = %s, want %s", i, p, names[i])
		}
		parsed, err := catalog.ParseProfile(names[i])
		if err != nil || parsed != p {
			t.Errorf("ParseProfile(%q) = %s, %v", names[i], parsed, err)
		}
		for j, q := range profiles {
			if p.Includes(q) != (j <= i) {
				t.Errorf("%s.Includes(%s) = %t", p, q, p.Includes(q))
			}
		}
	}
	for _, s := range []string{"", "Default", "full", "none"} {
		_, err := catalog.ParseProfile(s)
		var unknown *catalog.UnknownProfileError
		if !errors.As(err, &unknown) || unknown.Name != s || !strings.Contains(err.Error(), "is not a profile") {
			t.Errorf("ParseProfile(%q) error = %v", s, err)
		}
	}
	for _, other := range []catalog.Profile{0, catalog.All + 1} {
		for _, p := range profiles {
			if p.Includes(other) || other.Includes(p) {
				t.Errorf("an unknown profile participated in profile selection: %s, %s", p, other)
			}
		}
	}
	if got := catalog.Operator(-1).String(); got != "Operator(-1)" {
		t.Errorf("unknown operator lost its numeric identity: %q", got)
	}
}

func TestASelectionHoldsItsProfilePlusAddedMinusRemovedOperators(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		profile := rapid.SampledFrom(catalog.Profiles()).Draw(t, "profile")
		add := rapid.SliceOfDistinct(rapid.SampledFrom(catalog.Operators()), func(o catalog.Operator) catalog.Operator { return o }).Draw(t, "add")
		var remove []catalog.Operator
		for _, o := range rapid.SliceOfDistinct(rapid.SampledFrom(catalog.Operators()), func(o catalog.Operator) catalog.Operator { return o }).Draw(t, "remove") {
			if !slices.Contains(add, o) {
				remove = append(remove, o)
			}
		}
		selection, err := catalog.Select(profile, add, remove)
		if err != nil {
			t.Fatalf("Select(%s, %v, %v): %v", profile, add, remove, err)
		}
		var want []catalog.Operator
		for _, o := range catalog.Operators() {
			if (profile.Includes(o.Profile()) || slices.Contains(add, o)) && !slices.Contains(remove, o) {
				want = append(want, o)
			}
		}
		if !slices.Equal(selection.Operators(), want) {
			t.Fatalf("Select(%s, %v, %v) = %v, want %v", profile, add, remove, selection.Operators(), want)
		}
		for _, o := range catalog.Operators() {
			if selection.Has(o) != slices.Contains(want, o) {
				t.Fatalf("Has(%s) = %t", o, selection.Has(o))
			}
		}
	})
}

func TestSelectRefusesAnOperatorBothAddedAndRemoved(t *testing.T) {
	_, err := catalog.Select(catalog.Default, []catalog.Operator{catalog.Bitwise}, []catalog.Operator{catalog.Logical, catalog.Bitwise})
	var conflict *catalog.ConflictError
	if !errors.As(err, &conflict) || conflict.Operator != catalog.Bitwise {
		t.Fatalf("Select error = %v, want a ConflictError naming bitwise", err)
	}
	if !strings.Contains(err.Error(), "bitwise") {
		t.Fatalf("message %q doesn't name the operator", err)
	}
}

func TestSelectRefusesAValueOutsideTheCatalog(t *testing.T) {
	_, err := catalog.Select(catalog.Profile(9), nil, nil)
	var outside *catalog.OutsideError
	if !errors.As(err, &outside) || outside.Value != 9 || catalog.Profile(9).String() != "Profile(9)" {
		t.Fatalf("Select with profile 9 error = %v", err)
	}
	_, err = catalog.Select(catalog.Default, []catalog.Operator{catalog.Operator(0)}, nil)
	if !errors.As(err, &outside) {
		t.Fatalf("Select adding operator 0 error = %v", err)
	}
	_, err = catalog.Select(catalog.Default, nil, []catalog.Operator{-9})
	if !errors.As(err, &outside) || outside.Value != -9 || !strings.Contains(err.Error(), "-9 is outside the catalog") {
		t.Fatalf("Select removing operator -9 error = %v", err)
	}
}
