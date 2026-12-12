package gotool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/P4suta/mjul/internal/adapter/process"
	"github.com/P4suta/mjul/internal/instrument"
)

type Overlay struct {
	files map[string][]byte
}

func (o *Overlay) Add(moduleDir string, files ...instrument.File) {
	if o.files == nil {
		o.files = map[string][]byte{}
	}
	for _, f := range files {
		o.files[filepath.Join(moduleDir, filepath.FromSlash(f.Path))] = f.Source
	}
}

func (o *Overlay) Write(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	replace := map[string]string{}
	for i, target := range slices.Sorted(maps.Keys(o.files)) {
		name := filepath.Join(dir, strconv.Itoa(i), filepath.Base(target))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(name, o.files[target], 0o644); err != nil {
			return "", err
		}
		replace[target] = name
	}
	encoded, err := json.Marshal(struct{ Replace map[string]string }{replace})
	if err != nil {
		return "", err
	}
	file := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(file, encoded, 0o644); err != nil {
		return "", err
	}
	return file, nil
}

type BuildConfig struct {
	Dir     string
	Overlay string
	Tags    []string
	Env     []string
}

type Target struct {
	ImportPath string
	Dir        string
	Output     string
	Overlaid   []string
}

type BuildError struct {
	Package string
	Output  string
	Err     error
}

func (e *BuildError) Error() string {
	return "the test binary of " + e.Package + " doesn't build: " + e.Output
}

func (e *BuildError) Unwrap() error {
	return e.Err
}

type OverlayError struct {
	Package string
	Dir     string
	Listed  string
	Missing []string
}

func (e *OverlayError) Error() string {
	if e.Listed != e.Dir {
		return "the Go command sees " + e.Package + " in " + e.Listed + ", but the overlay names " + e.Dir
	}
	return "the Go command doesn't see the overlaid files " + strings.Join(e.Missing, ", ") + " in " + e.Dir
}

func absolute(dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("the directory %q isn't absolute", dir)
	}
	return nil
}

func command(dir string, env []string, args ...string) *exec.Cmd {
	cmd := exec.Command("go", args...)
	if env == nil {
		env = os.Environ()
	}
	cmd.Dir, cmd.Env = dir, append(slices.Clip(env), "PWD="+dir)
	return cmd
}

func (c BuildConfig) flags() []string {
	flags := tagFlags(c.Tags)
	if c.Overlay != "" {
		flags = append(flags, "-overlay="+c.Overlay)
	}
	return flags
}

func run(ctx context.Context, c BuildConfig, importPath string, args ...string) ([]byte, error) {
	cmd := command(c.Dir, c.Env, append(append(args, c.flags()...), importPath)...)
	var out, diagnostics bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diagnostics
	if err := process.RunCommand(ctx, cmd); err != nil {
		return nil, &BuildError{Package: importPath, Output: diagnostics.String() + out.String(), Err: err}
	}
	return out.Bytes(), nil
}

func seen(ctx context.Context, c BuildConfig, t Target) error {
	out, err := run(ctx, c, t.ImportPath, "list", "-find", "-json=Dir,GoFiles,CgoFiles")
	if err != nil {
		return err
	}
	var listed struct {
		Dir      string
		GoFiles  []string
		CgoFiles []string
	}
	if err := json.Unmarshal(out, &listed); err != nil {
		return err
	}
	missing := slices.DeleteFunc(slices.Clone(t.Overlaid), func(name string) bool {
		return slices.Contains(listed.GoFiles, name) || slices.Contains(listed.CgoFiles, name)
	})
	if listed.Dir != t.Dir || len(missing) > 0 {
		return &OverlayError{Package: t.ImportPath, Dir: t.Dir, Listed: listed.Dir, Missing: missing}
	}
	return nil
}

func BuildTest(ctx context.Context, c BuildConfig, t Target) (bool, error) {
	if err := absolute(c.Dir); err != nil {
		return false, err
	}
	if c.Overlay != "" || len(t.Overlaid) > 0 {
		if err := seen(ctx, c, t); err != nil {
			return false, err
		}
	}
	if err := os.Remove(t.Output); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if _, err := run(ctx, c, t.ImportPath, "test", "-c", "-vet=off", "-o", t.Output); err != nil {
		return false, err
	}
	_, err := os.Stat(t.Output)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
