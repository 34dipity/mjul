package campaign

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/P4suta/mjul/internal/adapter/gotool"
	"github.com/P4suta/mjul/internal/adapter/stage"
	"github.com/P4suta/mjul/internal/core/catalog"
	"github.com/P4suta/mjul/internal/core/filter"
	"github.com/P4suta/mjul/internal/core/identity"
	"github.com/P4suta/mjul/internal/core/outcome"
	"github.com/P4suta/mjul/internal/core/patch"
	"github.com/P4suta/mjul/internal/core/report"
	"github.com/P4suta/mjul/internal/core/shard"
	"github.com/P4suta/mjul/internal/core/suppress"
	"github.com/P4suta/mjul/internal/instrument"
)

func project(t *testing.T, files map[string]string) Options {
	t.Helper()
	t.Setenv("GOWORK", "auto")
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	part, err := shard.New(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	all, err := catalog.Select(catalog.All, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return Options{Root: root, Cache: t.TempDir(), Operators: all, Shard: part}
}

func TestListSelectsChangedLinesAndKeepsTheEntireShardSelection(t *testing.T) {
	opts := project(t, map[string]string{
		"go.mod":   "module example.org/p\ngo 1.26\n",
		"a.go":     "package p\nfunc A(x int) int { return x+1 }\n",
		"sub/b.go": "package sub\nfunc B(x int) int { return x+2 }\nfunc C(x int) int { return x+3-x/2 }\n",
	})
	changes, err := filter.ParseDiff([]byte("diff --git a/sub/b.go b/sub/b.go\n--- a/sub/b.go\n+++ b/sub/b.go\n@@ -2,0 +3 @@\n+func C(x int) int { return x+3-x/2 }\n"))
	if err != nil {
		t.Fatal(err)
	}
	opts.Changes = &changes
	full, err := Measure(t.Context(), opts, true)
	if err != nil {
		t.Fatal(err)
	}
	if full.Inputs == "" || len(full.Mutants) == 0 || len(full.Selection) != len(full.Mutants) || !slices.IsSorted(full.Selection) {
		t.Fatalf("unexpected inventory %+v", full)
	}
	var shards []string
	for i := 1; i <= 2; i++ {
		opts.Shard, err = shard.New(i, 2)
		if err != nil {
			t.Fatal(err)
		}
		part, err := Measure(t.Context(), opts, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(part.Mutants) == 0 {
			t.Fatalf("the changed line needs a candidate on shard %d", i)
		}
		if part.Inputs != full.Inputs || !slices.Equal(part.Selection, full.Selection) {
			t.Errorf("shard %d changed the campaign or selection", i)
		}
		for _, m := range part.Mutants {
			if m.File != "sub/b.go" || m.Key.Start.Line != 3 || m.Verdict != "" || len(m.Runs) != 0 {
				t.Errorf("list returned a measurement or a site outside the diff: %+v", m)
			}
			shards = append(shards, m.ID)
		}
	}
	slices.Sort(shards)
	if !slices.Equal(shards, full.Selection) {
		t.Errorf("combined shards %v, want %v", shards, full.Selection)
	}
	left, err := filepath.Glob(filepath.Join(opts.Cache, "mjul", "*", "campaign-*"))
	if err != nil || len(left) != 0 {
		t.Errorf("campaign scratch directories after listing: %q, %v", left, err)
	}
}

func TestDiscoveryUsesWorkspaceModulesUnlessTheCallerNamesPackages(t *testing.T) {
	opts := project(t, map[string]string{
		"go.work":  "go 1.26\nuse (\n ./z\n ./a\n)\n",
		"z/go.mod": "module example.org/z\ngo 1.26\n",
		"z/z.go":   "package z\nfunc Z(x int) int { return x+1 }\n",
		"a/go.mod": "module example.org/a\ngo 1.26\n",
		"a/a.go":   "package a\nfunc A(x int) int { return x-1 }\n",
	})
	s, err := stage.Open(opts.Root, "auto", "", opts.Cache)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	for _, tc := range []struct{ patterns, want []string }{
		{nil, []string{"example.org/a", "example.org/z"}},
		{[]string{"./z"}, []string{"example.org/z"}},
		{[]string{"./z", "./a"}, []string{"example.org/a", "example.org/z"}},
	} {
		opts.Patterns = tc.patterns
		c := campaign{stage: s, options: opts, result: report.Report{Files: map[string]string{}}, results: map[string]*report.Mutant{}}
		if err := c.discover(t.Context()); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, u := range c.units {
			got = append(got, u.loaded.Package.ImportPath)
			if len(u.embedding.Guards) == 0 || len(u.candidates) != len(u.embedding.Guards) {
				t.Errorf("missing guards for %s", u.loaded.Package.ImportPath)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("packages for %q = %q, want %q", tc.patterns, got, tc.want)
		}
	}
	opts.Root, opts.Patterns = filepath.Join(opts.Root, "a"), nil
	r, err := Measure(t.Context(), opts, true)
	if err != nil || len(r.Files) != 1 || r.Files["a.go"] == "" {
		t.Errorf("listing one workspace member returned %v, %v", r.Files, err)
	}
}

func TestListReportsInvalidDirectivesAndOmitsUnguardedChanges(t *testing.T) {
	opts := project(t, map[string]string{
		"go.mod": "module example.org/p\ngo 1.26\n",
		"p.go":   "package p\n//mjul:ignore arithmetic\nfunc F(n int) int { return n+1 }\n",
	})
	_, err := Measure(t.Context(), opts, true)
	var directive *instrument.DirectiveError
	if !errors.As(err, &directive) || directive.Line != 2 || directive.File != "p.go" {
		t.Fatalf("invalid directive returned %v", err)
	}
	if err := os.WriteFile(filepath.Join(opts.Root, "p.go"), []byte(deferredRecovery), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := Measure(t.Context(), opts, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Selection) == 0 || !slices.ContainsFunc(r.Skips, func(s report.Skip) bool {
		return s.Line == 6 && s.Operator == "arithmetic" && s.Reason == instrument.RecoverInFunctionLiteral.String()
	}) {
		t.Fatalf("missing evaluation order skip in %+v", r)
	}
	for _, m := range r.Mutants {
		if m.Key.Start.Line == 6 && m.Key.Operator == "arithmetic" {
			t.Fatalf("unguarded arithmetic change in the inventory: %+v", m)
		}
	}
}

func TestListReturnsStageAndWorkspaceErrors(t *testing.T) {
	opts := project(t, map[string]string{"go.work": "go 1.26\n"})
	_, err := Measure(t.Context(), opts, true)
	var failure *Failure
	if !errors.As(err, &failure) || failure.Outcome != outcome.UsageError || !strings.Contains(err.Error(), "workspace has no modules") {
		t.Errorf("empty workspace returned %v", err)
	}
	opts.Cache = "relative"
	if _, err := Measure(t.Context(), opts, true); err == nil || !strings.Contains(err.Error(), "cache directory") {
		t.Errorf("invalid stage returned %v", err)
	}
}

func TestMeasureTracksReachingTestsAndWitnessesAcrossPackages(t *testing.T) {
	opts := project(t, map[string]string{
		"go.mod": "module example.org/p\ngo 1.26\n",
		"calc.go": `package calc
func Pair(x, y int) (int, int) { return x+y, x-y }
func Unused(x int) int { return x*2 }
`,
		"client/client.go": "package client\n",
		"client/client_test.go": `package client
import (
	"testing"
	calc "example.org/p"
)
func TestSum(t *testing.T) {
	sum, _ := calc.Pair(4, 2)
	if sum != 6 { t.Fatal(sum) }
}
func TestIndependent(t *testing.T) {}
`,
	})
	operators := catalog.Operators()
	withoutArithmetic := slices.DeleteFunc(slices.Clone(operators), func(o catalog.Operator) bool { return o == catalog.Arithmetic })
	var err error
	opts.Operators, err = catalog.Select(catalog.All, nil, withoutArithmetic)
	if err != nil {
		t.Fatal(err)
	}
	opts.Workers, opts.Limit, opts.NoCache = 1, 10*time.Second, true
	r, err := Measure(t.Context(), opts, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(); err != nil || r.Interrupted || r.Outcome != "passed" {
		t.Fatalf("incomplete measurement: %s, %v", r.Outcome, err)
	}
	want := map[string]string{"+": "Killed", "-": "Survived", "*": "NoCoverage"}
	for _, m := range r.Mutants {
		expected := want[m.Key.Original]
		delete(want, m.Key.Original)
		if m.Verdict != expected || m.Reused {
			t.Errorf("%s yielded %s, want a fresh %s", m.Key.Original, m.Verdict, expected)
		}
		if expected == "NoCoverage" {
			if len(m.Runs)+len(m.Tests) != 0 {
				t.Errorf("unreached code ran tests: %+v", m)
			}
			continue
		}
		runs := 1
		if expected == "Survived" {
			runs = 2
		}
		if !slices.Equal(m.Tests, []string{"example.org/p/client.TestSum", "example.org/p/client (package)"}) || len(m.Runs) != runs ||
			!m.Runs[0].Witness || m.Runs[0].Failed != (expected == "Killed") || (m.Runs[0].ExitCode == 0) != (expected == "Survived") {
			t.Errorf("reaching test and observation: %+v", m)
		}
	}
	entries, err := filepath.Glob(filepath.Join(opts.Cache, "mjul", "*", "journals", "*", "*.json"))
	if err != nil || len(entries) != 2 {
		t.Errorf("expected resumable verdicts for both executed changes, got %v, %v", entries, err)
	}
	if len(want) != 0 {
		t.Errorf("missing measurements: %v", want)
	}
}

func TestMeasurementPropagatesAnObstructedWorkerPath(t *testing.T) {
	opts := project(t, map[string]string{
		"go.mod":    "module example.org/p\ngo 1.26\n",
		"p.go":      "package p\nfunc F(n int) int { return n+1 }\n",
		"p_test.go": "package p\nimport \"testing\"\nfunc TestF(t *testing.T) { F(1) }\n",
	})
	opts.Workers, opts.Limit = 1, 10*time.Second
	s, err := stage.Open(opts.Root, "auto", "", opts.Cache)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(s.WorkDir, "workers")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var expected, failed *os.PathError
	if _, err := s.Worker(0); !errors.As(err, &expected) || !strings.HasPrefix(expected.Path, blocked) {
		t.Fatalf("expected an obstructed worker path, got %v", err)
	}
	if _, err := Measure(t.Context(), opts, false); !errors.As(err, &failed) || failed.Op != expected.Op || failed.Path != expected.Path {
		t.Errorf("blocked worker tree returned %v", err)
	}
}

func TestMeasurementReturnsTheFirstBaselineOrVerdictStoreError(t *testing.T) {
	opts := project(t, map[string]string{
		"go.mod":    "module example.org/p\ngo 1.26\n",
		"p.go":      "package p\nfunc F(n int) int { return n+1 }\n",
		"p_test.go": "package p\nimport \"testing\"\nfunc TestF(t *testing.T) { t.Fatal(F(1)) }\n",
	})
	opts.Workers, opts.Limit = 1, 10*time.Second
	_, err := Measure(t.Context(), opts, false)
	var failure *Failure
	if !errors.As(err, &failure) || failure.Outcome != outcome.BaselineFailed || !strings.Contains(err.Error(), "TestF") {
		t.Fatalf("failing baseline returned %v", err)
	}
	if err := os.Remove(filepath.Join(opts.Root, "p_test.go")); err != nil {
		t.Fatal(err)
	}
	s, err := stage.Open(opts.Root, "auto", "", opts.Cache)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(s.WorkDir, "verdicts")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var pathErr *os.PathError
	if _, err := Measure(t.Context(), opts, false); !errors.As(err, &pathErr) || pathErr.Path != blocked {
		t.Errorf("blocked verdict store returned %v", err)
	}
}

func TestSelectionPropagatesSourceDisagreementAtEachStep(t *testing.T) {
	const src = "package p\nfunc F(x int) int { return x+1 }\n"
	p := instrument.Package{Module: "example.org/p", ImportPath: "example.org/p", GoVersion: "go1.26",
		Files: []instrument.File{{Path: "p.go", Source: []byte(src)}}}
	all, err := catalog.Select(catalog.All, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := instrument.Discover(p, all)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	selectSource := func(dir, source string) error {
		c := campaign{stage: &stage.Stage{Dir: root}, options: Options{Operators: all},
			results: map[string]*report.Mutant{}, result: report.Report{Files: map[string]string{}}}
		u := unit{loaded: gotool.Loaded{ModuleDir: dir, Package: p}, discovery: discovery}
		u.loaded.Package.Files[0].Source = []byte(source)
		return c.selectUnit(&u, suppress.Applied{}, new([]string), new([]identity.ID))
	}
	if err := selectSource("relative", src); err == nil || !strings.Contains(err.Error(), "relative") {
		t.Errorf("relative module under an absolute workspace returned %v", err)
	}
	var stale *patch.StaleError
	if err := selectSource(root, strings.Replace(src, "+", "-", 1)); !errors.As(err, &stale) {
		t.Errorf("stale patch returned %v", err)
	}
	var invalid *instrument.TypeError
	if err := selectSource(root, src+"var _ = unknown\n"); !errors.As(err, &invalid) {
		t.Errorf("invalid package at guard placement returned %v", err)
	}
}

func TestCancelDuringActivationKeepsAResumableInventory(t *testing.T) {
	opts := project(t, map[string]string{
		"go.mod": "module example.org/p\ngo 1.26\n",
		"p.go":   "package p\nfunc F(x int) int { return x+1 }\n",
		"p_test.go": `package p
import (
	"os"
	"testing"
	"time"
)
func TestF(t *testing.T) {
	got := F(2)
	if os.Getenv("MJUL_ACTIVE") != "" {
		path := os.Getenv("MJUL_TEST_BARRIER")
		if _, err := os.Stat(path+".resume"); os.IsNotExist(err) {
			if err := os.WriteFile(path, nil, 0600); err != nil { t.Fatal(err) }
			time.Sleep(10*time.Second)
		}
	}
	if got != 3 { t.Fatal(got) }
}
`,
	})
	opts.Workers, opts.Limit, opts.NoCache = 1, 10*time.Second, true
	path := filepath.Join(t.TempDir(), "activated")
	t.Setenv("MJUL_TEST_BARRIER", path)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if _, err := os.Stat(path); err == nil {
					cancel()
					return
				}
			}
		}
	}()
	r, err := Measure(ctx, opts, false)
	cancel()
	<-done
	if err != nil || !r.Interrupted || r.Outcome != "incomplete" || len(r.Mutants) < 2 || len(r.Mutants) != len(r.Selection) {
		t.Fatalf("interrupted campaign returned %v, %+v", err, r)
	}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, m := range r.Mutants {
		if m.Verdict != "Inconclusive" || m.Reused {
			t.Errorf("unfinished change received verdict %q, reused = %t", m.Verdict, m.Reused)
		}
	}
	if err := os.WriteFile(path+".resume", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	opts.Resume = true
	resumed, err := Measure(t.Context(), opts, false)
	if err != nil || resumed.Interrupted || resumed.Outcome != "passed" || !slices.Equal(r.Selection, resumed.Selection) {
		t.Fatalf("resumption returned %v, %+v", err, resumed)
	}
	if err := resumed.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, m := range resumed.Mutants {
		if m.Verdict != "Killed" || m.Reused || len(m.Runs) != 1 || !m.Runs[0].Witness {
			t.Errorf("resumed mutation lacks a fresh failure: %+v", m)
		}
	}
}

func eventCampaign(t *testing.T) (*campaign, *binary) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the event fixture uses a POSIX shell")
	}
	opts := project(t, map[string]string{"go.mod": "module example.org/p\ngo 1.26\n"})
	s, err := stage.Open(opts.Root, "auto", "", opts.Cache)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	w, err := s.Worker(0)
	if err != nil {
		t.Fatal(err)
	}
	b := &binary{pkg: "p", dir: w.Dir, slot: &slot{worker: w, workFile: "off"}}
	c := &campaign{scratch: t.TempDir(), converter: filepath.Join(t.TempDir(), "events"), binaries: []*binary{b}}
	c.options.Limit = 5 * time.Second
	return c, b
}

func writeEvents(t *testing.T, c *campaign, script string) {
	t.Helper()
	if err := os.WriteFile(c.converter, []byte("#!/bin/sh\nset -eu\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestBaselineKeepsBothPackagePassesAndRejectsFailingIsolatedTests(t *testing.T) {
	c, b := eventCampaign(t)
	dir := t.TempDir()
	t.Setenv("MJUL_TEST_STATE", filepath.Join(dir, "state"))
	c.options.TestArgs = []string{"-test.count=4"}
	writeEvents(t, c, `
test "$4" = "-test.count=4"
for arg in "$@"; do
	case "${arg}" in
		-test.failfast) test -n "${MJUL_ACTIVE}" || exit 2 ;;
	esac
done
for arg in "$@"; do
	case "${arg}" in
		-test.run=*) test -n "${MJUL_TEST_PASS_SINGLE:-}" || exit 1 ;;
	esac
done
if test -e "${MJUL_TEST_STATE}"; then
	if test -n "${MJUL_TEST_FAIL_SECOND:-}"; then exit 3; fi
	: >"${MJUL_TRACE}/1122334455667788"
else
	: >"${MJUL_TEST_STATE}"
	if test -n "${MJUL_TEST_FAIL_FIRST:-}"; then exit 4; fi
	: >"${MJUL_TRACE}/0011223344556677"
fi
echo '{"Package":"p","Action":"run","Test":"TestP"}'
echo '{"Package":"p","Action":"pass"}'
`)
	c.options.PackageTests = true
	reached, err := c.baseline(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"0011223344556677", "1122334455667788"} {
		if got := reached[id]; len(got) != 1 || got[0].binary != b || got[0].test != "" || got[0].duration <= 0 {
			t.Errorf("package reachability for %s = %+v", id, got)
		}
	}
	var failure *Failure
	t.Setenv("MJUL_TEST_STATE", filepath.Join(dir, "first"))
	t.Setenv("MJUL_TEST_FAIL_FIRST", "yes")
	if _, err := c.baseline(t.Context()); !errors.As(err, &failure) || failure.Outcome != outcome.BaselineFailed || !strings.Contains(err.Error(), "exited 4") {
		t.Errorf("first package pass returned %v", err)
	}
	t.Setenv("MJUL_TEST_FAIL_FIRST", "")
	t.Setenv("MJUL_TEST_STATE", filepath.Join(dir, "repeat"))
	t.Setenv("MJUL_TEST_FAIL_SECOND", "yes")
	if _, err := c.baseline(t.Context()); !errors.As(err, &failure) || failure.Outcome != outcome.BaselineFailed || !strings.Contains(err.Error(), "exited 3") {
		t.Errorf("second package pass returned %v", err)
	}
	t.Setenv("MJUL_TEST_FAIL_SECOND", "")
	c.options.PackageTests = false
	if _, err := c.baseline(t.Context()); !errors.As(err, &failure) || failure.Outcome != outcome.BaselineFailed || !strings.Contains(err.Error(), "p.TestP") {
		t.Errorf("isolated test failure returned %v", err)
	}
	t.Setenv("MJUL_TEST_PASS_SINGLE", "yes")
	singles, err := c.baseline(t.Context())
	if got := singles["1122334455667788"]; err != nil || len(got) != 1 || got[0].test != "TestP" || got[0].duration <= 0 {
		t.Errorf("isolated reachability returned %v, %v", singles, err)
	}
}

func TestActivationStopsAtTheFirstWitnessedFailure(t *testing.T) {
	c, b := eventCampaign(t)
	writeEvents(t, c, `
case " $* " in
	*" -test.failfast "*) ;;
	*) exit 2 ;;
esac
: >"$MJUL_TRACE/$MJUL_ACTIVE"
exit 1
`)
	killed := &report.Mutant{ID: "1122334455667788"}
	tests := []testTarget{{binary: b, test: "TestP"}, {binary: b, test: "TestOther"}}
	if err := c.measureMutant(t.Context(), killed, tests); err != nil || killed.Verdict != "Killed" || len(killed.Runs) != 1 || killed.Runs[0].Test != "p.TestP" {
		t.Errorf("a witnessed failure should end activation immediately: %+v, %v", killed, err)
	}
}

func TestActivationRetriesTimeoutsWithTwiceTheFirstLimit(t *testing.T) {
	c, b := eventCampaign(t)
	writeEvents(t, c, ": >\"$MJUL_TRACE/$MJUL_ACTIVE\"\nexec sleep 5")
	slow := &report.Mutant{ID: "1122334455667788"}
	tests := []testTarget{{binary: b, test: "TestP"}}
	if err := c.measureMutant(t.Context(), slow, tests); err != nil || slow.Verdict != "Timeout" || len(slow.Runs) != 2 || !slow.Runs[0].Timeout || !slow.Runs[1].Timeout || slow.Runs[1].LimitNanos != 2*slow.Runs[0].LimitNanos {
		t.Errorf("timeout confirmation returned %+v, %v", slow, err)
	}
	t.Setenv("MJUL_TEST_STATE", filepath.Join(t.TempDir(), "retry"))
	writeEvents(t, c, `
if test -e "$MJUL_TEST_STATE"; then
: >"$MJUL_TRACE/invalid"
exit 1
fi
: >"$MJUL_TEST_STATE"
: >"$MJUL_TRACE/$MJUL_ACTIVE"
exec sleep 5
`)
	retry := &report.Mutant{ID: slow.ID}
	if err := c.measureMutant(t.Context(), retry, tests); err == nil || !strings.Contains(err.Error(), "unexpected activation record") || len(retry.Runs) != 1 || !retry.Runs[0].Timeout || retry.Verdict != "" {
		t.Errorf("invalid timeout confirmation returned %+v, %v", retry, err)
	}
}

func TestInvalidActivationRecordsAndMissingInputsStopMeasurement(t *testing.T) {
	c, b := eventCampaign(t)
	dir := t.TempDir()
	tests := []testTarget{{binary: b, test: "TestP"}}
	for _, command := range []string{`: >"$MJUL_TRACE/invalid"`, `: >"$MJUL_TRACE/0011223344556677"`, `mkdir "$MJUL_TRACE/$MJUL_ACTIVE"`} {
		writeEvents(t, c, command+"\nexit 1")
		if _, err := c.invoke(t.Context(), tests[0], "1122334455667788", time.Second); err == nil || !strings.Contains(err.Error(), "unexpected activation record") {
			t.Errorf("invalid activation record from %q returned %v", command, err)
		}
	}
	writeEvents(t, c, "rmdir \"$MJUL_TRACE\"\nexit 1")
	if _, err := c.passing(t.Context(), tests[0]); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a vanished activation record directory returned %v", err)
	}
	c.converter = filepath.Join(dir, "missing")
	if _, err := c.baseline(t.Context()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing converter during the first pass returned %v", err)
	}
	m := &report.Mutant{ID: "0011223344556677"}
	if err := c.measureMutant(t.Context(), m, tests); !errors.Is(err, os.ErrNotExist) || len(m.Runs) != 0 {
		t.Errorf("missing converter yielded %+v, %v", m, err)
	}
	c.scratch = filepath.Join(dir, "absent")
	var failed *os.PathError
	if _, err := c.invoke(t.Context(), tests[0], "", time.Second); !errors.As(err, &failed) || !errors.Is(err, os.ErrNotExist) || failed.Path != c.scratch {
		t.Errorf("missing trace directory returned %v", err)
	}
}

func TestInvocationStopsBeforeRestoringOrRunningAnUnavailableWorker(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	w := &stage.Worker{Tree: filepath.Join(file, "unavailable")}
	target := testTarget{binary: &binary{slot: &slot{worker: w}}}
	c := campaign{scratch: t.TempDir()}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.invoke(ctx, target, "", time.Second); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled invocation tried to restore a worker: %v", err)
	}
	var failed *os.PathError
	if _, err := c.invoke(t.Context(), target, "", time.Second); !errors.As(err, &failed) || failed.Path != w.Tree && (runtime.GOOS != "windows" || failed.Path != file) {
		t.Errorf("lost the worker path when restoration failed: %v", err)
	}
	if entries, err := os.ReadDir(c.scratch); err != nil || len(entries) != 0 {
		t.Errorf("an unavailable worker created trace files: %v, %v", entries, err)
	}
}

func TestSubtestFiltersRemainInForceDuringMeasurement(t *testing.T) {
	opts := project(t, map[string]string{
		"go.mod": "module example.org/p\ngo 1.26\n",
		"p.go":   "package p\nfunc F(x int) int { return x+1 }\n",
		"p_test.go": `package p
import "testing"
func TestConfig(t *testing.T) {
	t.Run("fast", func(t *testing.T) { if F(2) != 3 { t.Fatal("bad result") } })
	t.Run("slow", func(t *testing.T) { t.Fatal("outside the selection") })
}
`,
	})
	opts.Workers, opts.Limit = 1, 10*time.Second
	for _, args := range [][]string{{"-test.run=TestConfig/fast"}, {"--test.run", "^TestConfig$/^fast$"}} {
		opts.TestArgs = args
		r, err := Measure(t.Context(), opts, false)
		if err != nil || len(r.Mutants) == 0 {
			t.Fatalf("filter %q produced no measurements: %v", args, err)
		}
		for _, m := range r.Mutants {
			if m.Verdict != "Killed" || len(m.Runs) != 1 || !m.Runs[0].Witness {
				t.Errorf("lost the selected subtest for %q: %+v", args, m)
			}
		}
	}
}

func TestPackageConfirmsSurvivalAfterIsolatedTestsShareState(t *testing.T) {
	opts := project(t, map[string]string{
		"go.mod": "module example.org/p\ngo 1.26\n",
		"p.go":   "package p\nfunc F(x int) int { return x+1 }\n",
		"p_test.go": `package p
import "testing"
var ready bool
func TestFirst(t *testing.T) { _ = F(2); ready = true }
func TestSecond(t *testing.T) { if ready && F(2) != 3 { t.Fatal("bad result") } }
`,
	})
	opts.Workers, opts.Limit = 1, 10*time.Second
	r, err := Measure(t.Context(), opts, false)
	if err != nil || len(r.Mutants) == 0 {
		t.Fatalf("shared-state measurement: %v", err)
	}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, m := range r.Mutants {
		if m.Verdict != "Killed" || len(m.Runs) != 2 || m.Runs[0].Test != "example.org/p.TestFirst" ||
			m.Runs[0].Failed || m.Runs[1].Test != "example.org/p (package)" || !m.Runs[1].Failed {
			t.Errorf("missed a failure visible only to the whole package: %s, %+v", m.Verdict, m.Runs)
		}
	}
}

func TestEmbeddedGoSourcesKeepTheirOriginalBytes(t *testing.T) {
	for _, source := range []string{"data.go", "data_test.go"} {
		t.Run(source, func(t *testing.T) {
			opts := project(t, map[string]string{
				"go.mod":   "module example.org/assets\ngo 1.26\n",
				"value.go": "package assets\nfunc Value(i int) int { return i+1 }\n",
				source:     "package assets\nimport _ \"embed\"\n//go:embed value.go\nvar original string\n",
				"read.go":  "package assets\nfunc Read(i int) int { return Value(i)+2 }\n",
				"read_test.go": `package assets
import ("os"; "testing")
func TestRead(t *testing.T) {
	data, err := os.ReadFile("value.go")
	if err != nil || string(data) != original { t.Fatal("changed embedded bytes") }
	if Read(1) != 4 { t.Fatal("read") }
}
`,
			})
			opts.Workers, opts.Limit = 1, 10*time.Second
			r, err := Measure(t.Context(), opts, false)
			if err != nil || len(r.Mutants) == 0 {
				t.Fatalf("embedded source measurement: %v", err)
			}
			for _, m := range r.Mutants {
				if m.File != "read.go" || m.Verdict != "Killed" {
					t.Errorf("unexpected result for %s: %s", m.File, m.Verdict)
				}
			}
			if !slices.ContainsFunc(r.Skips, func(s report.Skip) bool {
				return s.File == "value.go" && s.Line == 1 && strings.Contains(s.Reason, "embedded")
			}) {
				t.Errorf("missing embedded input explanation: %+v", r.Skips)
			}
		})
	}
}

func TestCgoArithmeticUsesOriginalSourceCoordinates(t *testing.T) {
	mode, err := exec.CommandContext(t.Context(), "go", "env", "CGO_ENABLED").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(mode)) != "1" {
		t.Skip("the active Go toolchain disables cgo")
	}
	const source = `package numbers
/*
#define STEP 1
static int identity(int n) { return n; }
*/
import "C"
func Increment(n int) int {
	v, _ := (((C.identity)(C.int(n))))
	return int(v + C.STEP)
}
`
	opts := project(t, map[string]string{
		"go.mod":   "module example.org/numbers\ngo 1.26\n",
		"value.go": source,
		"other.go": `package numbers
func Twice(n int) int { return Increment(n)*2 }
func Shadow() int {
	C := struct{ n int }{3}
	return C.n
}
`,
		"value_test.go": `package numbers
import "testing"
func TestIncrement(t *testing.T) {
	if Twice(3) != 8 || Shadow() != 3 { t.Fatal("unexpected result") }
}
`,
	})
	opts.Workers, opts.Limit = 1, 10*time.Second
	r, err := Measure(t.Context(), opts, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	var converted, plain bool
	for _, m := range r.Mutants {
		if m.Verdict != "Killed" || m.File != "value.go" && m.File != "other.go" {
			t.Fatalf("unexpected cgo mutation %s at %s: %s, %s", m.ID, m.File, m.Verdict, m.Reason)
		}
		converted = converted || m.File == "value.go" && m.Key.Start.Line == 9 && m.Key.Start.Column == 15 && m.Key.Original == "+" && r.Files[m.File] == source
		plain = plain || m.File == "other.go" && m.Key.Original == "*"
	}
	if !converted || !plain {
		t.Errorf("missed arithmetic: cgo %t, plain %t, skips %v", converted, plain, r.Skips)
	}
}

func TestMeasureHoldsTheWorkspaceLockThroughPublicationAndReleasesItOnFailure(t *testing.T) {
	opts := project(t, map[string]string{
		"go.mod": "module example.org/p\ngo 1.26\n",
		"p.go":   "package p\nfunc F(n int) int { return n+1 }\n",
	})
	opts.Workers = 1
	rejected := errors.New("report storage unavailable")
	opts.Publish = func(r report.Report) error {
		if err := r.Validate(); err != nil || len(r.Mutants) == 0 {
			t.Fatalf("incomplete report at publication: %d mutants, %v", len(r.Mutants), err)
		}
		if other, err := stage.Open(opts.Root, "auto", "", opts.Cache); err == nil {
			t.Errorf("a second run acquired the workspace during publication: %v", other.Close())
		} else if !strings.Contains(err.Error(), "lock ") {
			t.Fatalf("unexpected second run error: %v", err)
		}
		return rejected
	}
	if result, err := Measure(t.Context(), opts, false); !errors.Is(err, rejected) || result.Outcome != "" {
		t.Fatalf("failed publication returned %q, %v", result.Outcome, err)
	}
	next, err := stage.Open(opts.Root, "auto", "", opts.Cache)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
}
