package stage

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func Symlink(t *testing.T, target, link string) {
	t.Helper()
	const privilegeNotHeld = syscall.Errno(1314)
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && (errors.Is(err, os.ErrPermission) || errors.Is(err, privilegeNotHeld)) {
			t.Skipf("symbolic links require permission: %v", err)
		}
		t.Fatal(err)
	}
}

func sourceDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func sourceFile(t *testing.T, dir, name, contents string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLayoutKeepsEachLocalReplacementOnceInPathOrder(t *testing.T) {
	root := sourceDir(t)
	for _, dir := range []string{"client", "dep", "another"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	client := filepath.Join(root, "client")
	sourceFile(t, client, "go.mod", `module example.org/client

replace (
	example.org/remote => example.org/release v1.2.3
	example.org/dep => ../dep
	example.org/another => ../another
)
`)
	l, err := inspect(client, "off", ".")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(root, "another"), client, filepath.Join(root, "dep")}
	if l.base != root || !slices.Equal(l.inputs, want) {
		t.Errorf("base %q, inputs %q, want %q and %q", l.base, l.inputs, root, want)
	}
	s, err := Open(client, "off", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if s.WorkFile != "off" {
		t.Errorf("private build could inherit a workspace from %q", s.WorkFile)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLayoutReportsTheMissingInput(t *testing.T) {
	root := sourceDir(t)
	missing := filepath.Join(root, "missing")
	check := func(err error, name string) {
		t.Helper()
		var why *os.PathError
		if !errors.Is(err, os.ErrNotExist) || !errors.As(err, &why) || why.Path != name {
			t.Errorf("want missing input %q, got %v", name, err)
		}
	}
	_, err := inspect(missing, "off", "")
	check(err, missing)
	check((&layout{workFile: missing}).workspace(), missing)
	work := sourceFile(t, root, "go.work", "go 1.24\nuse .\n")
	_, err = inspect(root, work, "")
	check(err, filepath.Join(root, "go.mod"))
	sourceFile(t, root, "go.work", "go 1.24\nuse .\nreplace example.org/dep => ./missing\n")
	_, err = inspect(root, work, "")
	check(err, missing)
	sourceFile(t, root, "go.mod", "module example.org/test\n")
	_, err = inspect(root, "off", "missing")
	check(err, missing)
	sourceFile(t, root, "go.mod", "module example.org/test\nreplace example.org/dep => ./missing\n")
	_, err = inspect(root, "off", "")
	check(err, missing)
}

func TestLayoutDistinguishesBlockedPathsFromAbsentFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows reports a missing path below a regular file")
	}
	root := sourceDir(t)
	file := sourceFile(t, root, "go.mod", "module example.org/test\n")
	bad := filepath.Join(file, "go.mod")
	for _, get := range []func() (string, error){
		func() (string, error) { return ancestorFile(file, "go.mod") },
		func() (string, error) { return resolveNewPath(bad) },
	} {
		name, err := get()
		if name != "" || err == nil || errors.Is(err, os.ErrNotExist) {
			t.Errorf("blocked path reported %q, %v", name, err)
		}
	}
	if _, err := inspect(file, "off", ""); err == nil || !strings.Contains(err.Error(), bad) {
		t.Errorf("unexpected error for a non-directory: %v", err)
	}
	work := sourceFile(t, root, "go.work", "go 1.24\nuse .\n")
	Symlink(t, "go.work.sum", work+".sum")
	if _, err := inspect(root, work, ""); err == nil || !strings.Contains(err.Error(), work+".sum") {
		t.Errorf("lost the workspace checksum error: %v", err)
	}
}

func TestStageRejectsAnAliasedModuleOrDanglingCacheBeforeCreatingFiles(t *testing.T) {
	root := sourceDir(t)
	sourceFile(t, root, "go.mod", "module example.org/test\n")
	alias := filepath.Join(root, "alias")
	Symlink(t, ".", alias)
	if _, err := localTarget(root, "alias"); err == nil || !strings.Contains(err.Error(), strconv.Quote(alias)) {
		t.Errorf("module alias accepted: %v", err)
	}
	cache := filepath.Join(sourceDir(t), "link")
	Symlink(t, "missing", cache)
	if path, err := resolveNewPath(filepath.Join(cache, "child")); path != "" || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("resolved a dangling parent as %q, %v", path, err)
	}
	if s, err := Open(root, "off", "", cache); s != nil || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unexpected stage for a dangling cache: %v, %v", s, err)
	}
}
