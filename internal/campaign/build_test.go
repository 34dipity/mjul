package campaign

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/P4suta/mjul/internal/adapter/gotool"
	"github.com/P4suta/mjul/internal/adapter/stage"
	"github.com/P4suta/mjul/internal/core/catalog"
	"github.com/P4suta/mjul/internal/core/outcome"
	"github.com/P4suta/mjul/internal/core/report"
	"github.com/P4suta/mjul/internal/instrument"
)

func TestConverterUsesTheStagedWorkspaceAndThePlatformSuffix(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOWORK", filepath.Join(dir, "absent.work"))
	c := campaign{stage: &stage.Stage{Dir: dir, WorkFile: "off", WorkDir: t.TempDir()}}
	if err := c.build(t.Context()); err != nil {
		t.Fatal(err)
	}
	name := "test2json"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if info, err := os.Stat(filepath.Join(c.stage.WorkDir, name)); err != nil || !info.Mode().IsRegular() {
		t.Errorf("expected converter %s in the private work directory: %v", name, err)
	}
	c.stage.Dir = filepath.Join(dir, "missing")
	if err := c.build(t.Context()); err == nil || !strings.Contains(err.Error(), "build test2json") {
		t.Errorf("building in an absent directory returned %v", err)
	}
}

func TestWorkerPathsStayInTheCorrespondingPrivateTree(t *testing.T) {
	staged, worker := filepath.Join(t.TempDir(), "tree"), &stage.Worker{Tree: t.TempDir()}
	c := campaign{stage: &stage.Stage{Tree: staged}}
	for _, path := range []string{".", filepath.Join("pkg", "nested")} {
		got, err := c.workerPath(worker, filepath.Join(staged, path))
		if err != nil || got != filepath.Join(worker.Tree, path) {
			t.Errorf("mapping %q returned %q, %v", path, got, err)
		}
	}
	if got, err := c.workerPath(worker, filepath.Join(filepath.Dir(staged), "tree-sibling", "p.go")); err == nil || got != "" {
		t.Errorf("mapped an outside source to %q, %v", got, err)
	}
}

func TestCompilerDiagnosticsMustMatchTheMutatedFileAndLineInterval(t *testing.T) {
	const source = "package p\nfunc F(a, b int) int {\n return a +\n b\n}\n"
	pkg := instrument.Package{Module: "example.org/p", ImportPath: "example.org/p", GoVersion: "go1.26",
		Files: []instrument.File{{Path: "p.go", Source: []byte(source)}}}
	selection, err := catalog.Select(catalog.All, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	found, err := instrument.Discover(pkg, selection)
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range found.Candidates {
		if candidate.Key().Fields().Operator != "return-zero" {
			continue
		}
		for message, want := range map[string]bool{
			"p.go:3:1: at the start": true, "p.go:4: at the end": true, "header\np.go:3:2: message\nother.go:1: error": true,
			"p.go:2:1: before": false, "p.go:5:1: after": false, "other.go:3:1: unrelated": false,
			"p.go:99999999999999999999999999: invalid line": false, "plain failure": false,
		} {
			if got := implicated(message, candidate); got != want {
				t.Errorf("matching diagnostic %q = %t, want %t", message, got, want)
			}
		}
		return
	}
	t.Fatal("the multiline return statement has no candidate")
}

func TestCompilerRejectionRequiresThePlainBuildAndAnIndividualDiagnostic(t *testing.T) {
	pkg := instrument.Package{Module: "example.org/p", ImportPath: "example.org/p", GoVersion: "go1.26",
		Files: []instrument.File{{Path: "p.go", Source: []byte("package p\nfunc F(a, b int) int { return a+b }\n")}}}
	sel, err := catalog.Select(catalog.All, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	found, err := instrument.Discover(pkg, sel)
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Candidates) < 2 {
		t.Fatal("the fixture needs multiple candidates on the same line")
	}
	const diagnosis = "p.go:2:6: compiler rejected a test candidate"
	rejected := found.Candidates[0].Key().ID().String()
	for _, tc := range []struct {
		name           string
		plain, matched bool
	}{{"attributed", true, true}, {"different location", true, false}, {"plain fails", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			c := campaign{units: []unit{{loaded: gotool.Loaded{Package: pkg}, candidates: append([]instrument.Candidate(nil), found.Candidates...)}}, results: map[string]*report.Mutant{}}
			for _, k := range found.Candidates {
				c.results[k.Key().ID().String()] = new(report.Mutant)
			}
			compile := func(e []instrument.Embedding) error {
				if e == nil {
					if !tc.plain {
						return errors.New("plain module failed")
					}
					return nil
				}
				if len(e[0].Guards) != 1 {
					t.Fatalf("isolated build has %d guards", len(e[0].Guards))
				}
				if e[0].Guards[0].ID().String() != rejected {
					return nil
				}
				if !tc.matched {
					return &gotool.BuildError{Output: "other.go:8:1: unrelated error"}
				}
				return &gotool.BuildError{Output: diagnosis}
			}
			err := c.rejectCompilation(&gotool.BuildError{Output: diagnosis}, compile)
			if !tc.plain || !tc.matched {
				if err == nil || c.results[rejected].Verdict != "" {
					t.Fatalf("classified an unconfirmed compiler failure: %v", err)
				}
				var failure *Failure
				if !tc.plain && (!errors.As(err, &failure) || failure.Outcome != outcome.BaselineFailed) {
					t.Errorf("plain build failure was not reported as a baseline failure: %v", err)
				}
				return
			}
			if err != nil || c.results[rejected].Verdict != "CompileError" || !strings.Contains(c.results[rejected].Reason, diagnosis) {
				t.Fatalf("compiler rejection = %+v, %v", c.results[rejected], err)
			}
			if len(c.units[0].candidates) != len(found.Candidates)-1 {
				t.Fatal("a different candidate on the same line was removed")
			}
			remaining := c.units[0].embedding.Guards
			if len(remaining) != len(c.units[0].candidates) {
				t.Fatalf("rebuilt embedding has %d guards for %d remaining candidates", len(remaining), len(c.units[0].candidates))
			}
			for _, key := range remaining {
				if key.ID().String() == rejected {
					t.Fatal("the rebuilt overlay retained the rejected guard")
				}
			}
		})
	}
	c := campaign{units: []unit{{loaded: gotool.Loaded{Package: pkg}, candidates: found.Candidates}}}
	unrelated := &gotool.BuildError{Output: "other.go:1: unrelated failure"}
	if err := c.rejectCompilation(unrelated, func(e []instrument.Embedding) error {
		if e != nil {
			t.Error("attempted to isolate a candidate outside the diagnostic")
		}
		return nil
	}); !errors.Is(err, unrelated) {
		t.Errorf("unattributed diagnostic returned %v", err)
	}
	unavailable := errors.New("the compiler could not start")
	if err := c.rejectCompilation(&gotool.BuildError{Output: diagnosis}, func(e []instrument.Embedding) error {
		if e != nil {
			return unavailable
		}
		return nil
	}); !errors.Is(err, unavailable) {
		t.Errorf("failed isolated compiler invocation returned %v", err)
	}
	c.units[0].loaded.Package.Files[0].Source = []byte("package p\nfunc F() int { return unknown }\n")
	var invalid *instrument.TypeError
	if err := c.rejectCompilation(&gotool.BuildError{Output: diagnosis}, func([]instrument.Embedding) error {
		return nil
	}); !errors.As(err, &invalid) {
		t.Errorf("the invalid source for the isolated build returned %v", err)
	}
}

const deferredRecovery = `package p
var global int
func bump() int { global++; return 0 }
func probe() {
	defer func() {
		x, r := global + 1 + bump(), recover()
		_, _ = x, r
	}()
}
`

func TestCompilerRejectionLeavesATypeCheckedSkipUnclassified(t *testing.T) {
	pkg := instrument.Package{Module: "example.org/p", ImportPath: "example.org/p", GoVersion: "go1.26",
		Files: []instrument.File{{Path: "p.go", Source: []byte(deferredRecovery)}}}
	selected, err := catalog.Select(catalog.All, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := instrument.Discover(pkg, selected)
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range discovery.Candidates {
		k := candidate.Key()
		if k.Fields().Operator != "arithmetic" {
			continue
		}
		candidates := []instrument.Candidate{candidate}
		e, err := instrument.Embed(pkg, candidates)
		if err != nil {
			t.Fatal(err)
		}
		if len(e.Skips) == 0 || e.Skips[0].Reason != instrument.RecoverInFunctionLiteral {
			continue
		}
		c := campaign{units: []unit{{loaded: gotool.Loaded{Package: pkg}, candidates: candidates, embedding: e}}}
		diagnostic := &gotool.BuildError{Output: fmt.Sprintf("p.go:%d: a different change failed to compile", k.Fields().Start.Line)}
		err = c.rejectCompilation(diagnostic, func(isolated []instrument.Embedding) error {
			if isolated != nil {
				t.Fatal("attempted to attribute a compiler diagnostic to a candidate without a guard")
			}
			return nil
		})
		if !errors.Is(err, diagnostic) {
			t.Errorf("a skipped change was classified as a compiler failure: %v", err)
		}
		for _, other := range discovery.Candidates {
			if other.Key().Fields().Operator != "increment" {
				continue
			}
			id := other.Key().ID().String()
			c.results = map[string]*report.Mutant{id: {}}
			c.units[0].candidates = append(c.units[0].candidates, other)
			diagnostic.Output += "\np.go:3: rejected increment"
			err := c.rejectCompilation(diagnostic, func(isolated []instrument.Embedding) error {
				if isolated == nil {
					return nil
				}
				if len(isolated[0].Guards) != 1 || isolated[0].Guards[0].ID().String() != id {
					t.Fatal("isolated a skipped candidate")
				}
				return diagnostic
			})
			if err != nil || c.results[id].Verdict != "CompileError" {
				t.Errorf("lost an attributable change after a skipped one: %v", err)
			}
			return
		}
		t.Fatal("missing increment candidate")
	}
	t.Fatal("expected an evaluation-order skip in the fixture")
}

func TestCompilerIsolationContinuesPastUnrelatedAndSuccessfulCandidates(t *testing.T) {
	p := instrument.Package{Module: "example.org/p", ImportPath: "example.org/p", GoVersion: "go1.26",
		Files: []instrument.File{{Path: "p.go", Source: []byte("package p\nfunc A(x int) int { return x-1 }\nfunc B(x int) int { return x+1 }\n")}}}
	all, err := catalog.Select(catalog.All, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	d, err := instrument.Discover(p, all)
	if err != nil {
		t.Fatal(err)
	}
	c := campaign{units: []unit{{loaded: gotool.Loaded{Package: p}, candidates: d.Candidates}}, results: map[string]*report.Mutant{}}
	var rejected string
	for _, k := range d.Candidates {
		id := k.Key().ID().String()
		c.results[id] = new(report.Mutant)
		if k.Key().Fields().Start.Line == 3 {
			rejected = id
		}
	}
	diagnostic := &gotool.BuildError{Output: "p.go:3:2: rejected"}
	attempts := 0
	err = c.rejectCompilation(diagnostic, func(e []instrument.Embedding) error {
		if e == nil {
			return nil
		}
		attempts++
		if e[0].Guards[0].Fields().Start.Line != 3 {
			t.Fatal("isolated a different line")
		}
		if e[0].Guards[0].ID().String() == rejected {
			return diagnostic
		}
		return nil
	})
	if err != nil || attempts < 2 || c.results[rejected].Verdict != "CompileError" {
		t.Fatalf("isolated %d candidates: %v", attempts, err)
	}
	for id, m := range c.results {
		if id != rejected && m.Verdict != "" {
			t.Errorf("cleared candidate %s was classified as %s", id, m.Verdict)
		}
	}
}

func discoverForBuild(t *testing.T, opts Options, discoveryFiles map[string]string) *campaign {
	t.Helper()
	s, err := stage.Open(opts.Root, "auto", "", opts.Cache)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	for path, content := range discoveryFiles {
		if err := os.WriteFile(filepath.Join(s.Dir, path), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c := &campaign{stage: s, options: opts, scratch: t.TempDir(), results: map[string]*report.Mutant{}, result: report.Report{Files: map[string]string{}}}
	if err := c.discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestBuildRetriesAfterIsolatingACompilerRejection(t *testing.T) {
	const src = "package p\nfunc F(x int) int { return x+1 }"
	const tests = "package p\nimport \"testing\"\nfunc TestF(t *testing.T) { F(1) }"
	opts := project(t, map[string]string{
		"go.mod":    "module example.org/p\ngo 1.26\n",
		"p.go":      src + "\n",
		"p_test.go": tests + "\nfunc helper() {}\n",
	})
	opts.Workers = 1
	c := discoverForBuild(t, opts, map[string]string{
		"p.go":      src + "; func helper() {}\n",
		"p_test.go": tests + "\n",
	})
	if err := c.build(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(c.binaries) != 1 || len(c.results) == 0 || len(c.units[0].embedding.Guards) != 0 {
		t.Fatal("expected one rebuilt test binary without the rejected guards")
	}
	for _, m := range c.results {
		if m.Verdict != "CompileError" || !strings.Contains(m.Reason, "helper") {
			t.Fatalf("failed to attribute the conflicting declaration to its overlay: %+v", m)
		}
	}
	if _, err := os.Stat(c.binaries[0].file); err != nil {
		t.Fatal(err)
	}
}

func TestBuildChecksEveryOverlayFileAndReusesWorkerCopies(t *testing.T) {
	files := map[string]string{"go.mod": "module example.org/p\ngo 1.26\n", "go.work": "go 1.26\nuse .\n"}
	for _, pkg := range []string{"a", "b", "c"} {
		files[pkg+"/p.go"] = "package p\nfunc F(n int) int { return n + 1 }\n"
		files[pkg+"/p_test.go"] = "package p\nimport \"testing\"\nfunc TestF(t *testing.T) { if F(0) != 1 { t.Fatal() } }\n"
	}
	opts := project(t, files)
	opts.Workers = 2
	c := discoverForBuild(t, opts, nil)
	s := c.stage
	if err := c.build(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(c.binaries) != 3 || c.binaries[0].slot == c.binaries[1].slot || c.binaries[0].slot != c.binaries[2].slot {
		t.Fatalf("expected three packages to alternate between two workers, got %+v", c.binaries)
	}
	for _, b := range c.binaries {
		if want := filepath.Join(b.slot.worker.Tree, "go.work"); b.slot.workFile != want {
			t.Errorf("workspace for %s = %q, want %q", b.pkg, b.slot.workFile, want)
		}
	}
	if built, err := c.compile(t.Context(), c.binaries[0], 0, nil); err != nil || !built {
		t.Errorf("rebuilding the original package without an overlay returned %t, %v", built, err)
	}
	c.binaries = nil
	stagedWorkFile := s.WorkFile
	s.WorkFile = filepath.Join(opts.Root, "go.work")
	if err := c.build(t.Context()); err == nil || !strings.Contains(err.Error(), "outside the staged tree") {
		t.Errorf("workspace outside the worker tree returned %v", err)
	}
	s.WorkFile = stagedWorkFile
	e := &c.units[0].embedding
	e.Runtime.Path = "a/_runtime.go"
	e.Files[0].Path = "a/_source.go"
	var invisible *gotool.OverlayError
	if err := c.build(t.Context()); !errors.As(err, &invisible) || !slices.Equal(invisible.Missing, []string{"_runtime.go", "_source.go"}) {
		t.Errorf("missing overlay files returned %v", err)
	}
	outside := filepath.Dir(s.Tree)
	moduleDir := c.units[1].loaded.ModuleDir
	c.units[1].loaded.ModuleDir = outside
	sl := &slot{worker: &stage.Worker{Tree: t.TempDir()}, overlay: t.TempDir()}
	b := &binary{slot: sl}
	if built, err := c.compile(t.Context(), b, 1, []instrument.Embedding{{}, *e}); built || err == nil || !strings.Contains(err.Error(), "outside the staged tree") {
		t.Errorf("overlay outside the worker tree returned %v", err)
	}
	c.units[1].loaded.ModuleDir = moduleDir
	c.units[0].loaded.Dir = outside
	if err := c.build(t.Context()); err == nil || !strings.Contains(err.Error(), "outside the staged tree") {
		t.Errorf("package outside the worker tree returned %v", err)
	}
}

func TestAMissingSymbolFailsThePlainBaseline(t *testing.T) {
	opts := project(t, map[string]string{
		"go.mod":    "module example.org/broken\ngo 1.26\n",
		"p.go":      "package p\nfunc missing() int\nfunc F(x int) int { return x+missing() }\n",
		"p.s":       "\n",
		"p_test.go": "package p\nimport \"testing\"\nfunc TestF(t *testing.T) { F(1) }\n",
	})
	opts.Workers = 1
	var failure *Failure
	var diagnostic *gotool.BuildError
	if _, err := Measure(t.Context(), opts, false); !errors.As(err, &failure) || failure.Outcome != outcome.BaselineFailed || !errors.As(err, &diagnostic) || !strings.Contains(diagnostic.Output, "missing") {
		t.Errorf("failing plain build returned %v", err)
	}
}
