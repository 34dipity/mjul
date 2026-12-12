package campaign

import (
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestTestEventsRequirePackageCompletionAndTheRequestedTopLevelTest(t *testing.T) {
	const pass = `{"Action":"pass","Package":"p"}`
	const first = `{"Action":"run","Package":"p","Test":"TestFirst"}`
	const second = `{"Action":"run","Package":"p","Test":"TestSecond"}`
	const subtest = `{"Action":"run","Package":"p","Test":"TestFirst/child"}`
	for _, tc := range []struct {
		events []string
		target string
		want   []string
		valid  bool
	}{
		{[]string{pass}, "", nil, true},
		{[]string{`{"Action":"run","Package":"p"}`, `{"Action":"output","Package":"p","Test":"TestSkipped"}`, pass}, "", nil, true},
		{[]string{first, subtest, second, first, pass}, "TestFirst", []string{"TestFirst", "TestSecond"}, true},
		{[]string{first, second}, "TestFirst", nil, false},
		{[]string{first, subtest, pass}, "TestSecond", nil, false},
		{[]string{first, `{"Action":"pass","Package":"p","Test":"TestFirst"}`}, "", nil, false},
		{[]string{`{"Action":"run","Test":"TestFirst","Package":"wrong"}`, pass}, "", nil, false},
		{[]string{first, pass, "truncated"}, "", nil, false},
		{[]string{first, pass, `{"Action":true,"Package":"p"}`}, "", nil, false},
	} {
		target := testTarget{binary: &binary{pkg: "p"}, test: tc.target}
		got, err := testEvents(strings.NewReader(strings.Join(tc.events, "\n")), target)
		if (err == nil) != tc.valid || !slices.Equal(got, tc.want) {
			t.Errorf("%s with %s = %q, %v", target.name(), tc.events, got, err)
		}
	}
}

func TestBaselineEnvironmentDropsInheritedActivationAndKeepsTheWorkspace(t *testing.T) {
	t.Setenv("MJUL_ACTIVE", "other mutant")
	t.Setenv("mjul_active", "case-sensitive value")
	t.Setenv("MJUL_TRACE", "another trace")
	t.Setenv("MJUL_GITHUB_ACTION", "1")
	t.Setenv("GOWORK", "original workspace")
	t.Setenv("MJUL_TEST_PRESERVED", "present")
	env := environment("copied workspace")
	var workspace []string
	for _, field := range env {
		key, value, _ := strings.Cut(field, "=")
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		switch key {
		case "GOWORK":
			workspace = append(workspace, value)
		case "MJUL_ACTIVE", "MJUL_TRACE", "MJUL_GITHUB_ACTION":
			t.Errorf("baseline inherited %s", field)
		}
	}
	if runtime.GOOS != "windows" && !slices.Contains(env, "mjul_active=case-sensitive value") {
		t.Error("a case-distinct environment key disappeared")
	}
	if !slices.Equal(workspace, []string{"copied workspace"}) || !slices.Contains(env, "MJUL_TEST_PRESERVED=present") {
		t.Errorf("workspace %q or unrelated setting changed", workspace)
	}
}

func TestReachingTargetsIdentifyTheirPackageAndTest(t *testing.T) {
	b := &binary{pkg: "example.org/project/sub"}
	for name, want := range map[string]string{"": b.pkg + " (package)", "TestExample": b.pkg + ".TestExample"} {
		if got := (testTarget{binary: b, test: name}).name(); got != want {
			t.Errorf("name of %q = %q, want %q", name, got, want)
		}
	}
}
