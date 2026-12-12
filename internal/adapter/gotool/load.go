package gotool

import (
	"context"
	"fmt"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"

	"github.com/P4suta/mjul/internal/instrument"
)

type Loaded struct {
	Package   instrument.Package
	ModuleDir string
	Dir       string
}

type LoadConfig struct {
	Dir      string
	Patterns []string
	Tags     []string
	Env      []string
}

type LoadError struct {
	Errors []error
}

func (e *LoadError) Error() string {
	messages := make([]string, len(e.Errors))
	for i, err := range e.Errors {
		messages[i] = err.Error()
	}
	return "the packages don't load: " + strings.Join(messages, "; ")
}

func (e *LoadError) Unwrap() []error {
	return e.Errors
}

const loadMode = packages.NeedName | packages.NeedFiles | packages.NeedImports | packages.NeedDeps |
	packages.NeedTypes | packages.NeedModule | packages.NeedForTest | packages.NeedEmbedFiles | packages.NeedCompiledGoFiles

func Load(ctx context.Context, c LoadConfig) ([]Loaded, error) {
	if err := absolute(c.Dir); err != nil {
		return nil, err
	}
	cfg := &packages.Config{Context: ctx, Mode: loadMode, Dir: c.Dir, Env: c.Env, Tests: true, BuildFlags: tagFlags(c.Tags)}
	roots, err := packages.Load(cfg, c.Patterns...)
	if err != nil {
		return nil, &LoadError{Errors: []error{err}}
	}
	embedded := map[string]bool{}
	var failures []error
	packages.Visit(roots, nil, func(p *packages.Package) {
		for _, path := range p.EmbedFiles {
			embedded[path] = true
		}
		for _, e := range p.Errors {
			failures = append(failures, e)
		}
	})
	if len(failures) > 0 {
		return nil, &LoadError{Errors: failures}
	}
	tests := map[string][]string{}
	var plain []*packages.Package
	for _, p := range roots {
		if p.ForTest != "" {
			tests[p.ForTest] = append(tests[p.ForTest], testFiles(p.GoFiles)...)
		} else if p.Imports["testing/internal/testdeps"] == nil {
			plain = append(plain, p)
		}
	}
	var loaded []Loaded
	for _, p := range plain {
		if p.Module == nil || !p.Module.Main {
			continue
		}
		l, err := load(p, tests[p.PkgPath])
		if err != nil {
			return nil, err
		}
		for i, path := range p.GoFiles {
			if embedded[path] {
				l.Package.Embedded = append(l.Package.Embedded, l.Package.Files[i].Path)
			}
		}
		loaded = append(loaded, l)
	}
	return loaded, nil
}

func tagFlags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	return []string{"-tags=" + strings.Join(tags, ",")}
}

func testFiles(files []string) []string {
	var kept []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			kept = append(kept, f)
		}
	}
	return kept
}

func load(p *packages.Package, tests []string) (Loaded, error) {
	moduleDir := p.Module.Dir
	files, err := readFiles(moduleDir, p.GoFiles)
	if err != nil {
		return Loaded{}, err
	}
	slices.Sort(tests)
	testSources, err := readFiles(moduleDir, slices.Compact(tests))
	if err != nil {
		return Loaded{}, err
	}
	entries, err := os.ReadDir(p.Dir)
	if err != nil {
		return Loaded{}, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	imports := importer{}
	for path, dep := range p.Imports {
		imports[path] = dep.Types
	}
	var cgo *types.Package
	if p.Types != nil && slices.ContainsFunc(p.GoFiles, func(name string) bool {
		return !slices.Contains(p.CompiledGoFiles, name)
	}) {
		cgo = instrument.CgoBindings(p.Types)
		imports["C"] = cgo
	}
	return Loaded{
		Package: instrument.Package{
			Cgo:            cgo,
			Module:         p.Module.Path,
			ImportPath:     p.PkgPath,
			GoVersion:      languageVersion(p.Module.GoVersion),
			Files:          files,
			Importer:       imports,
			TestFiles:      testSources,
			DirectoryFiles: names,
		},
		ModuleDir: moduleDir,
		Dir:       p.Dir,
	}, nil
}

func languageVersion(v string) string {
	if v == "" {
		return ""
	}
	return "go" + v
}

func readFiles(moduleDir string, paths []string) ([]instrument.File, error) {
	files := make([]instrument.File, 0, len(paths))
	for _, p := range paths {
		source, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(moduleDir, p)
		if err != nil {
			return nil, err
		}
		files = append(files, instrument.File{Path: filepath.ToSlash(rel), Source: source})
	}
	return files, nil
}

type importer map[string]*types.Package

func (m importer) Import(path string) (*types.Package, error) {
	if p := m[path]; p != nil {
		return p, nil
	}
	return nil, fmt.Errorf("the package doesn't import %q", path)
}
