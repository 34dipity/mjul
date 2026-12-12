//go:build e2e

package gotool_test

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/P4suta/mjul/internal/adapter/gotool"
	"github.com/P4suta/mjul/internal/instrument"
)

func environment() []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "GOWORK=") })
	return append(env, "GOWORK=off")
}

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func module(t *testing.T, files map[string]string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, files)
	return dir
}

func linked(t *testing.T, files map[string]string) string {
	t.Helper()
	resolved := module(t, files)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(resolved, link); err != nil {
		t.Fatal(err)
	}
	return link
}

var sample = map[string]string{
	"go.mod":            "module example.com/m\n\ngo 1.26\n",
	"p/p.go":            "package p\n\nimport \"strings\"\n\nfunc F(s string) string { return strings.ToUpper(s) }\n",
	"p/p_test.go":       "package p\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) {\n\tif F(\"a\") != want {\n\t\tt.Fatal(F(\"a\"))\n\t}\n}\n",
	"p/x_test.go":       "package p_test\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {}\n",
	"p/README":          "",
	"q/q.go":            "package q\n\nfunc G() int { return 1 }\n",
	"only/only_test.go": "package only_test\n\nimport (\n\t\"testing\"\n\n\t\"example.com/m/q\"\n)\n\nfunc TestG(t *testing.T) {\n\tif q.G() != 1 {\n\t\tt.Fatal(q.G())\n\t}\n}\n",
}

var want = instrument.File{Path: "p/want.go", Source: []byte("package p\n\nconst want = \"A\"\n")}

func with(files map[string]string, extra ...instrument.File) map[string]string {
	all := maps.Clone(files)
	for _, f := range extra {
		all[f.Path] = string(f.Source)
	}
	return all
}

func paths(files []instrument.File) []string {
	names := []string{}
	for _, f := range files {
		names = append(names, f.Path)
	}
	return names
}

func byPath(t *testing.T, loaded []gotool.Loaded) map[string]gotool.Loaded {
	t.Helper()
	m := map[string]gotool.Loaded{}
	for _, l := range loaded {
		m[l.Package.ImportPath] = l
	}
	return m
}

func TestLoadReadsEveryPackageOfTheMainModuleWithItsTestsAndImports(t *testing.T) {
	dir := module(t, with(sample, want))
	loaded, err := gotool.Load(t.Context(), gotool.LoadConfig{Dir: dir, Patterns: []string{"./..."}, Env: environment()})
	if err != nil {
		t.Fatal(err)
	}
	packages := byPath(t, loaded)
	if got := slices.Sorted(maps.Keys(packages)); !slices.Equal(got, []string{"example.com/m/only", "example.com/m/p", "example.com/m/q"}) {
		t.Fatalf("loaded %v", got)
	}
	p := packages["example.com/m/p"]
	if p.ModuleDir != dir || p.Dir != filepath.Join(dir, "p") {
		t.Errorf("module directory %s, directory %s", p.ModuleDir, p.Dir)
	}
	got := p.Package
	if got.Module != "example.com/m" || got.GoVersion != "go1.26" {
		t.Errorf("module %s, version %s", got.Module, got.GoVersion)
	}
	if names := paths(got.Files); !slices.Equal(names, []string{"p/p.go", "p/want.go"}) {
		t.Errorf("files %v", names)
	}
	if names := paths(got.TestFiles); !slices.Equal(names, []string{"p/p_test.go", "p/x_test.go"}) {
		t.Errorf("test files %v", names)
	}
	if string(got.Files[1].Source) != string(want.Source) {
		t.Errorf("source %q", got.Files[1].Source)
	}
	if names := slices.Sorted(slices.Values(got.DirectoryFiles)); !slices.Equal(names, []string{"README", "p.go", "p_test.go", "want.go", "x_test.go"}) {
		t.Errorf("directory files %v", names)
	}
	if s, err := got.Importer.Import("strings"); err != nil || s.Path() != "strings" || s.Scope().Lookup("ToUpper") == nil {
		t.Errorf("Import(strings) = %v, %v", s, err)
	}
	if _, err := got.Importer.Import("os"); err == nil {
		t.Error("the importer resolved a package that p doesn't import")
	}
	only := packages["example.com/m/only"].Package
	if len(only.Files) != 0 || !slices.Equal(paths(only.TestFiles), []string{"only/only_test.go"}) {
		t.Errorf("only: files %v, test files %v", paths(only.Files), paths(only.TestFiles))
	}
}

func TestLoadRefusesAPackageThatDoesNotTypeCheck(t *testing.T) {
	dir := module(t, map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.26\n",
		"p/p.go": "package p\n\nfunc F() int { return \"x\" }\n",
	})
	_, err := gotool.Load(t.Context(), gotool.LoadConfig{Dir: dir, Patterns: []string{"./..."}, Env: environment()})
	var loadError *gotool.LoadError
	if !errors.As(err, &loadError) || !strings.Contains(err.Error(), "p.go:3") {
		t.Errorf("Load() error = %v", err)
	}
}

func TestLoadAndBuildRefuseARelativeDirectory(t *testing.T) {
	if _, err := gotool.Load(t.Context(), gotool.LoadConfig{Dir: ".", Patterns: []string{"."}}); err == nil || !strings.Contains(err.Error(), `"." isn't absolute`) {
		t.Errorf("Load() error = %v", err)
	}
	target := gotool.Target{ImportPath: "github.com/P4suta/mjul/internal/adapter/gotool", Dir: ".", Output: filepath.Join(t.TempDir(), "gotool.test")}
	if _, err := gotool.BuildTest(t.Context(), gotool.BuildConfig{Dir: "."}, target); err == nil || !strings.Contains(err.Error(), `"." isn't absolute`) {
		t.Errorf("BuildTest() error = %v", err)
	}
}

func overlaid(t *testing.T, dir string, files ...instrument.File) string {
	t.Helper()
	var overlay gotool.Overlay
	overlay.Add(dir, files...)
	file, err := overlay.Write(filepath.Join(t.TempDir(), "overlay"))
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func TestBuildTestAppliesTheOverlayAndReportsAPackageWithoutTests(t *testing.T) {
	dir := module(t, sample)
	before := snapshot(t, dir)
	config := gotool.BuildConfig{Dir: dir, Overlay: overlaid(t, dir, want), Env: environment()}
	binary := filepath.Join(t.TempDir(), "p.test")
	p := gotool.Target{ImportPath: "example.com/m/p", Dir: filepath.Join(dir, "p"), Output: binary, Overlaid: []string{"want.go"}}
	built, err := gotool.BuildTest(t.Context(), config, p)
	if err != nil || !built {
		t.Fatalf("BuildTest(p) = %t, %v", built, err)
	}
	if out, err := exec.CommandContext(t.Context(), binary, "-test.run=TestF").CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
	q := gotool.Target{ImportPath: "example.com/m/q", Dir: filepath.Join(dir, "q"), Output: binary}
	built, err = gotool.BuildTest(t.Context(), config, q)
	if err != nil || built {
		t.Errorf("BuildTest(q) = %t, %v", built, err)
	}
	if _, err := os.Stat(binary); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the binary of p outlived the build of q: %v", err)
	}
	p.Overlaid = nil
	_, err = gotool.BuildTest(t.Context(), gotool.BuildConfig{Dir: dir, Env: environment()}, p)
	var buildError *gotool.BuildError
	if !errors.As(err, &buildError) || !strings.Contains(err.Error(), "undefined: want") {
		t.Errorf("BuildTest without the overlay error = %v", err)
	}
	if after := snapshot(t, dir); !slices.Equal(before, after) {
		t.Errorf("the build changed the module:\n%v\n%v", before, after)
	}
}

func TestAModuleReachedThroughASymbolicLinkBuildsWithItsOverlay(t *testing.T) {
	link := linked(t, sample)
	loaded, err := gotool.Load(t.Context(), gotool.LoadConfig{Dir: link, Patterns: []string{"./q"}, Env: environment()})
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 1 || loaded[0].ModuleDir != link {
		t.Fatalf("loaded %+v", loaded)
	}
	config := gotool.BuildConfig{Dir: link, Overlay: overlaid(t, loaded[0].ModuleDir, want), Env: environment()}
	binary := filepath.Join(t.TempDir(), "p.test")
	target := gotool.Target{ImportPath: "example.com/m/p", Dir: filepath.Join(link, "p"), Output: binary, Overlaid: []string{"want.go"}}
	if built, err := gotool.BuildTest(t.Context(), config, target); err != nil || !built {
		t.Fatalf("BuildTest(p) = %t, %v", built, err)
	}
	if out, err := exec.CommandContext(t.Context(), binary, "-test.run=TestF").CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestBuildTestRefusesAnOverlayThatTheGoCommandDoesNotSee(t *testing.T) {
	link := linked(t, sample)
	resolved, err := filepath.EvalSymlinks(link)
	if err != nil {
		t.Fatal(err)
	}
	config := gotool.BuildConfig{Dir: resolved, Overlay: overlaid(t, link, want), Env: environment()}
	target := gotool.Target{ImportPath: "example.com/m/p", Dir: filepath.Join(link, "p"), Output: filepath.Join(t.TempDir(), "p.test"), Overlaid: []string{"want.go"}}
	_, err = gotool.BuildTest(t.Context(), config, target)
	var overlayError *gotool.OverlayError
	if !errors.As(err, &overlayError) || !strings.Contains(err.Error(), filepath.Join(resolved, "p")) {
		t.Errorf("BuildTest() error = %v", err)
	}
	config.Dir = link
	target.Overlaid = []string{"missing.go"}
	_, err = gotool.BuildTest(t.Context(), config, target)
	if !errors.As(err, &overlayError) || !strings.Contains(err.Error(), "missing.go") {
		t.Errorf("BuildTest() with a file outside the overlay error = %v", err)
	}
}

func snapshot(t *testing.T, dir string) []string {
	t.Helper()
	var entries []string
	err := filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		entries = append(entries, path+" "+info.Mode().String()+" "+info.ModTime().String())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestCancelBuildStopsTheCompilerWrapper(t *testing.T) {
	dir := module(t, map[string]string{
		"go.mod":    "module example.org/p\ngo 1.26\n",
		"p.go":      "package p\n",
		"p_test.go": "package p\nimport \"testing\"\nfunc TestP(t *testing.T) {}\n",
		"wrapper/main.go": `package main
import ("os"; "time")
func main() {
	marker := os.Getenv("MJUL_BUILD_MARKER")
	if err := os.WriteFile(marker, nil, 0600); err != nil { panic(err) }
	for range 500 {
		if _, err := os.Stat(marker+".released"); err == nil { break }
		time.Sleep(10 * time.Millisecond)
	}
	if err := os.WriteFile(marker+".finished", nil, 0600); err != nil { panic(err) }
}
`,
	})
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", "wrapper.exe", "./wrapper")
	cmd.Dir, cmd.Env = dir, environment()
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build compiler wrapper: %v\n%s", err, output)
	}
	marker := filepath.Join(dir, "started")
	env := append(environment(), "GOFLAGS=-toolexec=./wrapper.exe", "MJUL_BUILD_MARKER="+marker)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := gotool.BuildTest(ctx, gotool.BuildConfig{Dir: dir, Env: env}, gotool.Target{
			ImportPath: "example.org/p", Dir: dir, Output: filepath.Join(dir, "binary.test"),
		})
		done <- err
	}()
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("compiler wrapper did not start: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("build lost cancellation: %v", err)
	}
	if err := os.WriteFile(marker+".released", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	if _, err := os.Stat(marker + ".finished"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("compiler wrapper outlived cancellation: %v", err)
	}
}
