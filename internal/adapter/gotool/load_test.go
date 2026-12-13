package gotool

import (
	"errors"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

func TestLoadKeepsOnlyMainModulePackagesAndReportsATypeErrorInAnImport(t *testing.T) {
	if _, err := Load(t.Context(), LoadConfig{Dir: "."}); err == nil || !strings.Contains(err.Error(), "isn't absolute") {
		t.Errorf("relative directory returned %v", err)
	}
	root := t.TempDir()
	write := func(path, contents string) {
		t.Helper()
		path = filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.org/main\ngo 1.26\nrequire example.org/dep v0.0.0\nreplace example.org/dep => ./dep\n")
	write("main.go", "package mainpkg\nimport \"example.org/dep\"\nconst Answer = dep.Answer\n")
	write("dep/go.mod", "module example.org/dep\ngo 1.26\n")
	write("dep/dep.go", "package dep\nconst Answer = 42\n")
	t.Setenv("GOWORK", "off")
	cfg := LoadConfig{Dir: root, Patterns: []string{".", "example.org/dep", "unsafe"}}
	loaded, err := Load(t.Context(), cfg)
	if err != nil || len(loaded) != 1 || loaded[0].Package.ImportPath != "example.org/main" {
		t.Fatalf("loaded packages = %+v, %v", loaded, err)
	}
	if plain := loaded[0].Package; plain.Cgo != nil {
		t.Errorf("plain Go source received bindings for C: %v", plain.Cgo)
	} else if _, err := plain.Importer.Import("C"); err == nil {
		t.Error("a plain Go package imported C")
	}
	write("dep/dep.go", "package dep\nconst Answer int = \"answer\"\n")
	cfg.Patterns = []string{"."}
	_, err = Load(t.Context(), cfg)
	var failure *LoadError
	if !errors.As(err, &failure) || len(failure.Unwrap()) == 0 || !strings.Contains(err.Error(), "dep.go:2") {
		t.Errorf("loading an invalid dependency returned %v", err)
	}
}

func TestLoadDistinguishesACommandEndingInTestFromTheGeneratedTestMain(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GOWORK", "off")
	for name, data := range map[string]string{
		"go.mod":     "module example.test\ngo 1.26\n",
		"main.go":    "package main\nfunc main() {}\n",
		"z_test.go":  "package main\nconst z = 1\n",
		"a_test.go":  "package main_test\nconst a = 1\n",
		"aa_test.go": "package main_test\nconst aa = 2\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := Load(t.Context(), LoadConfig{Dir: root, Patterns: []string{"."}})
	if err != nil || len(loaded) != 1 || loaded[0].Package.ImportPath != "example.test" {
		t.Fatalf("loaded %v, %v, want the command alone", loaded, err)
	}
	var names []string
	for _, f := range loaded[0].Package.TestFiles {
		names = append(names, f.Path)
	}
	if !slices.Equal(names, []string{"a_test.go", "aa_test.go", "z_test.go"}) {
		t.Errorf("test sources in file order = %v", names)
	}
}

func TestPackageMetadataPreservesTagsTestSourcesAndImportedTypes(t *testing.T) {
	if got := tagFlags(nil); len(got) != 0 {
		t.Errorf("empty tags supplied build flags %q", got)
	}
	if got := tagFlags([]string{"integration", "fixture"}); !slices.Equal(got, []string{"-tags=integration,fixture"}) {
		t.Errorf("build flags = %q", got)
	}
	for input, want := range map[string]string{"": "", "1.26": "go1.26"} {
		if got := languageVersion(input); got != want {
			t.Errorf("language version for %q = %q", input, got)
		}
	}
	root := t.TempDir()
	src := filepath.Join(root, "p.go")
	test := filepath.Join(root, "p_test.go")
	for name, contents := range map[string]string{src: "package p\n", test: "package p_test\n"} {
		if err := os.WriteFile(name, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dep := types.NewPackage("example.org/dep", "dep")
	pkg := &packages.Package{PkgPath: "example.org/p", Dir: root, GoFiles: []string{src},
		Module: &packages.Module{Path: "example.org/p", Dir: root}, Imports: map[string]*packages.Package{dep.Path(): {Types: dep}}}
	result, err := load(pkg, testFiles([]string{test, src, test}))
	if err != nil {
		t.Fatal(err)
	}
	got := result.Package
	if len(got.Files) != 1 || string(got.Files[0].Source) != "package p\n" ||
		len(got.TestFiles) != 1 || got.TestFiles[0].Path != "p_test.go" || string(got.TestFiles[0].Source) != "package p_test\n" ||
		!slices.Equal(got.DirectoryFiles, []string{"p.go", "p_test.go"}) {
		t.Errorf("incorrect source metadata: %+v", got)
	}
	if imported, err := got.Importer.Import(dep.Path()); imported != dep || err != nil {
		t.Errorf("known import returned %v, %v", imported, err)
	}
	if imported, err := got.Importer.Import("example.org/missing"); imported != nil || err == nil {
		t.Errorf("unknown import returned %v, %v", imported, err)
	}
	missing := filepath.Join(root, "missing")
	if _, err := readFiles(".", []string{src}); err == nil {
		t.Error("read absolute sources from a relative module root")
	}
	if _, err := load(pkg, []string{missing}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing test source returned %v", err)
	}
	pkg.Dir = missing
	if _, err := load(pkg, nil); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing package directory returned %v", err)
	}
	pkg.Dir, pkg.GoFiles = root, []string{missing}
	if _, err := load(pkg, nil); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing source returned %v", err)
	}
}
