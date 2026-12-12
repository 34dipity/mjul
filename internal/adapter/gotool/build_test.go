package gotool

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/P4suta/mjul/internal/instrument"
)

func TestOverlayWritesDistinctBackingFilesInTargetOrder(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	var overlay Overlay
	overlay.Add(root, instrument.File{Path: "z/foo.go", Source: []byte("old Z")}, instrument.File{Path: "a/foo.go", Source: []byte("A")})
	overlay.Add(root, instrument.File{Path: "z/foo.go", Source: []byte("Z")})
	path, err := overlay.Write(dir)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct{ Replace map[string]string }
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Replace) != 2 {
		t.Fatalf("replacement files = %v", decoded.Replace)
	}
	for _, file := range []struct{ target, backing, contents string }{{"a", "0", "A"}, {"z", "1", "Z"}} {
		name := decoded.Replace[filepath.Join(root, file.target, "foo.go")]
		if name != filepath.Join(dir, file.backing, "foo.go") {
			t.Errorf("backing file for %s = %q", file.target, name)
		}
		data, err := os.ReadFile(name)
		if err != nil || string(data) != file.contents {
			t.Errorf("backing file contains %q, %v", data, err)
		}
	}
}

func TestOverlayWriteReportsThePathThatFailed(t *testing.T) {
	var overlay Overlay
	root := filepath.Join(t.TempDir(), "occupied")
	if err := os.WriteFile(root, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var blockedDir *os.PathError
	if path, err := overlay.Write(root); path != "" || !errors.As(err, &blockedDir) || blockedDir.Path != root {
		t.Errorf("empty overlay in an occupied directory returned %q, %v", path, err)
	}
	overlay.Add(t.TempDir(), instrument.File{Path: "main.go", Source: []byte("package main")})
	for _, blocked := range []string{".", "0", "0/main.go", "overlay.json"} {
		t.Run(blocked, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "overlay")
			path := filepath.Join(dir, filepath.FromSlash(blocked))
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if blocked == "." || blocked == "0" {
				if err := os.WriteFile(path, []byte("occupied"), 0o600); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			got, err := overlay.Write(dir)
			var failure *os.PathError
			if got != "" || !errors.As(err, &failure) || failure.Path != path {
				t.Errorf("overlay write returned %q, %v, want an error for %q", got, err, path)
			}
		})
	}
}

func TestBuildErrorsPreserveCompilerDiagnosticsAndExitStatus(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	for name, contents := range map[string]string{
		"go.mod": "module example.org/broken\ngo 1.26\n",
		"p.go":   "package broken\nvar _ = missingName\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	target := Target{ImportPath: "example.org/broken", Dir: dir, Output: filepath.Join(t.TempDir(), "test")}
	cfg := BuildConfig{Dir: dir}
	if built, err := BuildTest(t.Context(), BuildConfig{Dir: "."}, target); built || err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Errorf("relative build directory = %t, %v", built, err)
	}
	built, err := BuildTest(t.Context(), cfg, target)
	var compiler *BuildError
	var exit *exec.ExitError
	if built || !errors.As(err, &compiler) || !errors.As(err, &exit) || exit.ExitCode() == 0 {
		t.Fatalf("build error = %v, built = %t", err, built)
	}
	if compiler.Package != target.ImportPath || !strings.Contains(compiler.Output, "undefined: missingName") ||
		!strings.Contains(err.Error(), compiler.Package) || !strings.Contains(err.Error(), compiler.Output) {
		t.Errorf("incomplete compiler diagnostic: %v", err)
	}
	target.Overlaid = []string{"absent.go", "p.go", "another.go"}
	built, err = BuildTest(t.Context(), cfg, target)
	var overlay *OverlayError
	if built || !errors.As(err, &overlay) || !slices.Equal(overlay.Missing, []string{"absent.go", "another.go"}) ||
		!strings.Contains(err.Error(), "absent.go, another.go") || !strings.Contains(err.Error(), dir) {
		t.Errorf("missing overlay files = %v", err)
	}
}

func TestBuildUsesOnlyTheRequestedEnvironmentAndFlags(t *testing.T) {
	root := t.TempDir()
	cmd := command(t.Context(), root, []string{"TEST_SCOPE=selected"}, "list", ".")
	if cmd.Dir != root || !slices.Equal(cmd.Env, []string{"TEST_SCOPE=selected", "PWD=" + root}) {
		t.Errorf("unexpected directory or environment for the selected scope: %q, %d entries", cmd.Dir, len(cmd.Env))
	}
	cfg := BuildConfig{Tags: []string{"focused", "debug"}}
	if flags := cfg.flags(); !slices.Equal(flags, []string{"-tags=focused,debug"}) {
		t.Errorf("plain build flags: %q", flags)
	}
	cfg.Overlay = filepath.Join(root, "overlay.json")
	if flags := cfg.flags(); !slices.Equal(flags, []string{"-tags=focused,debug", "-overlay=" + cfg.Overlay}) {
		t.Errorf("overlay build flags: %q", flags)
	}
}

func TestOverlayVerificationPrecedesReplacingTheBinary(t *testing.T) {
	t.Setenv("GOWORK", "off")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.org/p\ngo 1.26\n")
	write("p.go", "package p\n")
	var o Overlay
	o.Add(dir, instrument.File{Path: "guard.go", Source: []byte("package p\n")})
	overlay, err := o.Write(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := BuildConfig{Dir: dir, Overlay: overlay}
	target := Target{ImportPath: "example.org/p", Dir: dir, Output: filepath.Join(dir, "old.test"), Overlaid: []string{"guard.go"}}
	write("old.test", "old")
	built, err := BuildTest(t.Context(), cfg, target)
	if built || err != nil {
		t.Errorf("package without tests: %t, %v", built, err)
	}
	if _, err := os.Stat(target.Output); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stale binary remained: %v", err)
	}
	write("p_test.go", "package p\nimport \"testing\"\nfunc TestP(t *testing.T) {}\n")
	if built, err := BuildTest(t.Context(), cfg, target); !built || err != nil {
		t.Fatalf("package with a test: %t, %v", built, err)
	}
	if err := os.Remove(target.Output); err != nil {
		t.Fatal(err)
	}
	write("old.test", "keep")
	target.Dir, target.Overlaid = filepath.Join(dir, "another"), nil
	var mismatch *OverlayError
	if built, err := BuildTest(t.Context(), cfg, target); built || !errors.As(err, &mismatch) || mismatch.Listed != dir || !strings.Contains(err.Error(), target.Dir) || !strings.Contains(err.Error(), "in "+dir+", but the overlay") {
		t.Errorf("wrong package directory: %t, %v", built, err)
	}
	if data, err := os.ReadFile(target.Output); err != nil || string(data) != "keep" {
		t.Errorf("overlay check changed the previous file: %q, %v", data, err)
	}
	cfg.Overlay = ""
	target.Output = dir
	if built, err := BuildTest(t.Context(), cfg, target); built || err == nil || !strings.Contains(err.Error(), "remove") {
		t.Errorf("cannot replace a nonempty directory: %t, %v", built, err)
	}
	target.Dir, target.Overlaid = dir, []string{"p.go"}
	t.Setenv("PATH", t.TempDir())
	var failed *BuildError
	if built, err := BuildTest(t.Context(), cfg, target); built || !errors.As(err, &failed) || !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("missing Go tool: %t, %v", built, err)
	}
}

func TestOverlayPreservesMalformedPackageListErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test uses a Unix executable link")
	}
	echo, err := exec.LookPath("echo")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(echo, filepath.Join(dir, "go")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	_, err = BuildTest(t.Context(), BuildConfig{Dir: dir}, Target{Dir: dir, ImportPath: "example.org/p", Overlaid: []string{"p.go"}})
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) {
		t.Errorf("malformed package list lost its JSON error: %v", err)
	}
}
