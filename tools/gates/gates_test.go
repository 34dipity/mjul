package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func repositoryRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func fixtureEnvironment(t *testing.T, root string) environment {
	t.Helper()
	repository := repositoryRoot(t)
	return environment{
		root:                  root,
		repository:            repository,
		vulnerabilityDatabase: "file://" + filepath.ToSlash(filepath.Join(repository, "tools", "gates", "testdata", "vulnerabilities", "database")),
	}
}

func subdirectories(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		t.Fatalf("%s holds no fixture", dir)
	}
	return names
}

func rules(findings []finding) []string {
	var names []string
	for _, f := range findings {
		names = append(names, f.rule)
	}
	return names
}

func TestEveryGateAcceptsItsAcceptedFixtures(t *testing.T) {
	for _, g := range allGates() {
		t.Run(g.name, func(t *testing.T) {
			t.Parallel()
			if g.acceptsRepository {
				result := checkWhole(fixtureEnvironment(t, repositoryRoot(t)), g)
				if result.failure != nil || len(result.findings) != 0 {
					t.Fatalf("%s rejected the repository: %v %v", g.name, result.failure, result.findings)
				}
				return
			}
			dir := filepath.Join("testdata", g.name, "accepted")
			for _, c := range subdirectories(t, dir) {
				root, err := filepath.Abs(filepath.Join(dir, c))
				if err != nil {
					t.Fatal(err)
				}
				result := checkWhole(fixtureEnvironment(t, root), g)
				if result.failure != nil {
					t.Fatalf("%s could not check %s: %v", g.name, c, result.failure)
				}
				if len(result.findings) != 0 {
					t.Errorf("%s rejected the accepted fixture %s: %v", g.name, c, result.findings)
				}
			}
		})
	}
}

func TestEveryGateRejectsEachRejectedFixtureForItsStatedRule(t *testing.T) {
	for _, g := range allGates() {
		t.Run(g.name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join("testdata", g.name, "rejected")
			for _, rule := range subdirectories(t, dir) {
				for _, c := range subdirectories(t, filepath.Join(dir, rule)) {
					root, err := filepath.Abs(filepath.Join(dir, rule, c))
					if err != nil {
						t.Fatal(err)
					}
					result := checkWhole(fixtureEnvironment(t, root), g)
					if result.failure != nil {
						t.Fatalf("%s could not check %s/%s: %v", g.name, rule, c, result.failure)
					}
					if !slices.Contains(rules(result.findings), rule) {
						t.Errorf("%s did not reject %s/%s for %s: %v", g.name, rule, c, rule, result.findings)
					}
				}
			}
		})
	}
}

func TestEveryFixtureDirectoryBelongsToAGate(t *testing.T) {
	names := []string{commitMessageGate}
	for _, g := range allGates() {
		names = append(names, g.name)
	}
	for _, name := range subdirectories(t, "testdata") {
		if !slices.Contains(names, name) {
			t.Errorf("testdata/%s belongs to no gate", name)
		}
	}
}

func TestGateNamesAreUnique(t *testing.T) {
	seen := map[string]bool{commitMessageGate: true}
	for _, g := range allGates() {
		if seen[g.name] {
			t.Errorf("two gates share the name %s", g.name)
		}
		seen[g.name] = true
	}
}

func TestAFileGateFindingNothingToCheckFails(t *testing.T) {
	root := t.TempDir()
	if initialized, err := runTool(root, nil, "git", "init", "--quiet"); err != nil || initialized.exit != 0 {
		t.Fatalf("git init: %v %s", err, initialized.stderr)
	}
	if files, err := listFiles(root); err != nil || len(files) != 0 {
		t.Fatalf("listFiles on an empty repository = %q, %v", files, err)
	}
	for _, g := range allGates() {
		if g.covers == nil {
			continue
		}
		if result := checkWhole(fixtureEnvironment(t, root), g); result.failure == nil {
			t.Errorf("%s passed a tree with no file to check: %v", g.name, result.findings)
		}
	}
}

func TestStagedPlanRunsEachFileGateOverTheFilesItCovers(t *testing.T) {
	staged := []string{
		"main.go",
		"docs/adr/a-record.md",
		".github/workflows/check.yml",
		"README.md",
		"tools/gates/testdata/gofmt/rejected/gofmt/unformatted/fixture.go",
		"tools/gates/testdata/comments/rejected/among-statements/statement/fixture.go",
	}
	got := map[string][]string{}
	for _, step := range planStaged(allGates(), staged) {
		got[step.gate.name] = step.targets
	}
	want := map[string][]string{
		"gofmt":             {"main.go", "tools/gates/testdata/comments/rejected/among-statements/statement/fixture.go"},
		"adr":               {"docs/adr/a-record.md"},
		"workflow-syntax":   {".github/workflows/check.yml"},
		"workflow-security": {".github/workflows/check.yml"},
		"secrets":           staged,
		"comments":          staged[:5],
	}
	for name, targets := range want {
		if !slices.Equal(got[name], targets) {
			t.Errorf("staged %s targets = %q, want %q", name, got[name], targets)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("staged plan runs %s, which covers no staged file", name)
		}
	}
}

func TestWholeTreeScopeSkipsTheGatesOwnRejectedFixtures(t *testing.T) {
	env := environment{root: repositoryRoot(t), repository: repositoryRoot(t)}
	files, err := listFiles(env.root)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range allGates() {
		if g.covers == nil {
			continue
		}
		own := "tools/gates/testdata/" + g.name + "/rejected/"
		for _, target := range selectTargets(g, files) {
			if len(target) >= len(own) && target[:len(own)] == own {
				t.Errorf("%s checks its own rejected fixture %s", g.name, target)
			}
		}
	}
}
