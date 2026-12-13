package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/mod/module"
)

func TestMain(m *testing.M) {
	keys, err := exec.Command("git", "rev-parse", "--local-env-vars").Output()
	if err != nil {
		panic(err)
	}
	for key := range strings.FieldsSeq(string(keys)) {
		if err := os.Unsetenv(key); err != nil {
			panic(err)
		}
	}
	m.Run()
}

func TestModuleProxyRejectsMissingInputsAndAnUnwritableDestination(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	dst := t.TempDir()
	if _, err := writeModule(dst, "v0.1.0"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing go.mod returned %v", err)
	}
	if err := os.WriteFile("go.mod", []byte("module example.org/sample\ngo 1.26\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("git", "init", "--quiet").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", output, err)
	}
	obstruction := filepath.Join(dst, "file")
	if err := os.WriteFile(obstruction, []byte("unchanged"), 0o600); err != nil {
		t.Fatal(err)
	}
	var pathErr *os.PathError
	if _, err := writeModule(obstruction, "v0.1.0"); !errors.As(err, &pathErr) || pathErr.Op != "mkdir" {
		t.Errorf("obstructed proxy directory returned %v", err)
	}
	if dir, err := directory(dst, module.Version{Path: "../invalid"}); err == nil || dir != "" {
		t.Errorf("invalid module path produced %q, %v", dir, err)
	}
	got, err := os.ReadFile(obstruction)
	if err != nil || string(got) != "unchanged" {
		t.Errorf("failed proxy creation changed its destination: %q, %v", got, err)
	}
}

func TestProxyPreparationPreservesTheSuppliedModuleFiles(t *testing.T) {
	const version = "v1.2.3"
	const dependency = "example.com/dependency"
	dep := t.TempDir()
	t.Chdir(dep)
	if output, err := exec.Command("git", "init", "--quiet").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", output, err)
	}
	depMod := []byte("module " + dependency + "\n\ngo 1.26\n")
	if err := os.WriteFile("go.mod", depMod, 0o600); err != nil {
		t.Fatal(err)
	}
	upstream := t.TempDir()
	if _, err := writeModule(upstream, version); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.FileServer(http.Dir(upstream)))
	defer server.Close()
	t.Setenv("GOPROXY", server.URL)
	t.Setenv("GOSUMDB", "off")
	t.Setenv("GOMODCACHE", t.TempDir())
	t.Setenv("GOFLAGS", "-modcacherw")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOWORK", "off")
	for _, withSum := range []bool{false, true} {
		root := t.TempDir()
		mod := []byte("module example.com/consumer\n\ngo 1.26\n\nrequire " + dependency + " " + version + "\n")
		modPath, sumPath := filepath.Join(root, "go.mod"), filepath.Join(root, "go.sum")
		if err := os.WriteFile(modPath, mod, 0o600); err != nil {
			t.Fatal(err)
		}
		if withSum {
			if err := os.WriteFile(sumPath, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		dst := t.TempDir()
		if err := dependencies(dst, []string{root}, map[string][]string{}); err != nil {
			t.Fatal(err)
		}
		after, err := os.ReadFile(modPath)
		if err != nil || !bytes.Equal(after, mod) {
			t.Errorf("source go.mod after preparing proxy: %q, %v", after, err)
		}
		sum, err := os.ReadFile(sumPath)
		if withSum && (err != nil || len(sum) != 0) || !withSum && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("go.sum existed before: %t, contents after: %q, %v", withSum, sum, err)
		}
		for _, file := range []string{"list", version + ".mod", version + ".info", version + ".zip"} {
			want, err := os.ReadFile(filepath.Join(upstream, dependency, "@v", file))
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(dst, dependency, "@v", file))
			if err != nil || !bytes.Equal(got, want) {
				t.Errorf("proxy file %s differs from the upstream file: %v", file, err)
			}
		}
	}
	const older, other = "v1.1.0", "example.com/another"
	if _, err := writeModule(upstream, older); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("go.mod", []byte("module "+other+"\ngo 1.26\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{older, version} {
		if _, err := writeModule(upstream, v); err != nil {
			t.Fatal(err)
		}
	}
	var roots []string
	for _, pair := range [][2]string{{version, version}, {older, version}, {version, older}, {version, version}} {
		root := t.TempDir()
		mod := fmt.Sprintf("module example.com/consumer\ngo 1.26\nrequire (\n%s %s\n%s %s\n)\n", dependency, pair[0], other, pair[1])
		if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(mod), 0o600); err != nil {
			t.Fatal(err)
		}
		roots = append(roots, root)
	}
	dst := t.TempDir()
	if err := dependencies(dst, roots, map[string][]string{}); err != nil {
		t.Fatal(err)
	}
	const checkout = "module " + other + "\n\ngo 1.26\n"
	if err := os.WriteFile("go.mod", []byte(checkout), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, selected := range [][]string{roots, roots[2:3]} {
		proxy := filepath.Join(t.TempDir(), "with-checkout")
		if err := prepare(append([]string{proxy, version}, selected...)); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(proxy, filepath.FromSlash(other), "@v")
		for file, want := range map[string]string{
			"list":           older + "\n" + version + "\n",
			version + ".mod": checkout,
			older + ".mod":   "module " + other + "\ngo 1.26\n",
		} {
			if got, err := os.ReadFile(filepath.Join(dir, file)); err != nil || string(got) != want {
				t.Errorf("proxy %s = %q, %v, want %q", file, got, err, want)
			}
		}
	}
	for _, blocked := range []string{"@v", "@v/" + version + ".info", "@v/list"} {
		proxy := t.TempDir()
		name := filepath.Join(proxy, dependency, filepath.FromSlash(blocked))
		if blocked == "@v" {
			if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(name, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		} else if err := os.MkdirAll(name, 0o700); err != nil {
			t.Fatal(err)
		}
		var pathErr *os.PathError
		if err := dependencies(proxy, roots[:1], map[string][]string{}); !errors.As(err, &pathErr) || pathErr.Path != name {
			t.Errorf("blocked dependency at %s returned %v", name, err)
		}
	}
	for _, path := range []string{dependency, other} {
		dir := filepath.Join(dst, filepath.FromSlash(path), "@v")
		got, err := os.ReadFile(filepath.Join(dir, "list"))
		if err != nil || string(got) != older+"\n"+version+"\n" {
			t.Errorf("version list for %s = %q, %v", path, got, err)
		}
		for _, v := range []string{older, version} {
			for _, ext := range []string{".info", ".mod", ".zip"} {
				name := v + ext
				want, err := os.ReadFile(filepath.Join(upstream, filepath.FromSlash(path), "@v", name))
				if err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil || !bytes.Equal(got, want) {
					t.Errorf("proxy entry %s/%s differs from upstream: %v", path, name, err)
				}
			}
		}
	}
}

func TestModuleProxyReportsTheFileThatPreventsPublication(t *testing.T) {
	const path, version = "example.org/sample", "v1.2.3"
	root := t.TempDir()
	t.Chdir(root)
	if err := os.WriteFile("go.mod", []byte("module "+path+"\ngo 1.26\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := writeModule(t.TempDir(), version); err == nil {
		t.Fatal("archived a checkout without a Git work tree")
	}
	if output, err := exec.Command("git", "init", "--quiet").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", output, err)
	}
	for _, ext := range []string{".zip", ".mod", ".info"} {
		proxy := t.TempDir()
		blocked := filepath.Join(proxy, filepath.FromSlash(path), "@v", version+ext)
		if err := os.MkdirAll(blocked, 0o700); err != nil {
			t.Fatal(err)
		}
		_, err := writeModule(proxy, version)
		var pathErr *os.PathError
		if !errors.As(err, &pathErr) || filepath.Clean(pathErr.Path) != blocked {
			t.Errorf("obstructed %s returned %v", blocked, err)
		}
	}
	if err := prepare(nil); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Errorf("missing arguments returned %v", err)
	}
	invalid := filepath.Join(t.TempDir(), "proxy")
	if err := prepare([]string{invalid, "invalid"}); err == nil || !strings.Contains(err.Error(), "version") {
		t.Errorf("invalid candidate version returned %v", err)
	}
	if entries, err := os.ReadDir(invalid); err != nil || len(entries) != 0 {
		t.Errorf("invalid version left proxy entries %v, %v", entries, err)
	}
}

func TestArchiveRefusesNamesThatGoCannotExtractOnEveryPlatform(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows reserves the fixture name")
	}
	t.Chdir(t.TempDir())
	if output, err := exec.Command("git", "init", "--quiet").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", output, err)
	}
	if err := os.WriteFile("go.mod", []byte("module example.org/sample\ngo 1.26\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("AUX.go", []byte("package sample\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	proxy := t.TempDir()
	if _, err := writeModule(proxy, "v1.0.0"); err == nil || !strings.Contains(err.Error(), "AUX.go") {
		t.Errorf("reserved filename returned %v", err)
	}
	if _, err := os.Stat(filepath.Join(proxy, "example.org", "sample", "@v", "list")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("advertised a version after a failed archive write: %v", err)
	}
	if err := os.Remove("AUX.go"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir("sub", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("sub/p.go", []byte("package sub"), 0o600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("git", "add", "sub/p.go").CombinedOutput(); err != nil {
		t.Fatalf("git add: %s: %v", output, err)
	}
	if err := os.Rename("sub", "moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("sub", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var pathErr *os.PathError
	if _, err := writeModule(proxy, "v1.0.0"); !errors.As(err, &pathErr) || pathErr.Path != "sub/p.go" || pathErr.Op != "lstat" {
		t.Errorf("unreadable tracked file returned %v", err)
	}
}

func TestModuleDownloadRemovesItsPrivateModuleFilesOnSuccessAndFailure(t *testing.T) {
	scratch := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, scratch)
	}
	root := t.TempDir()
	if _, err := download(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing go.mod returned %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.org/sample\ngo 1.26\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOWORK", filepath.Join(t.TempDir(), "absent.work"))
	t.Chdir(t.TempDir())
	if _, err := download(root); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(scratch); err != nil || len(entries) != 0 {
		t.Errorf("module scratch directory after download = %v, %v", entries, err)
	}
	if err := os.Mkdir(filepath.Join(root, "go.sum"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := download(root); err == nil {
		t.Fatal("download accepted an unreadable checksum file")
	}
	if entries, err := os.ReadDir(scratch); err != nil || len(entries) != 0 {
		t.Errorf("module scratch directory after a read failure = %v, %v", entries, err)
	}
}

func TestCandidateArchiveContainsThePresentCheckoutAndCanonicalModuleMetadata(t *testing.T) {
	const modulePath, version, escaped = "example.org/sample", "v1.2.3-RC.1", "v1.2.3-!r!c.1"
	const mod = "module " + modulePath + "\ngo 1.26\n"
	root := t.TempDir()
	t.Chdir(root)
	if output, err := exec.Command("git", "init", "--quiet").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", output, err)
	}
	want := map[string]string{"go.mod": mod, "sample.go": "package sample\n", ".gitignore": "ignored.txt\n"}
	for path, data := range want {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"deleted.txt", "ignored.txt"} {
		if err := os.WriteFile(path, []byte("absent from the candidate"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if output, err := exec.Command("git", "add", "deleted.txt", "go.mod").CombinedOutput(); err != nil {
		t.Fatalf("git add: %s: %v", output, err)
	}
	if err := os.Remove("deleted.txt"); err != nil {
		t.Fatal(err)
	}
	proxy := filepath.Join(t.TempDir(), "proxy")
	if err := prepare([]string{proxy, version}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(proxy, filepath.FromSlash(modulePath), "@v")
	z, err := zip.OpenReader(filepath.Join(dir, escaped+".zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := z.Close(); err != nil {
			t.Error(err)
		}
	}()
	files := map[string]string{}
	for _, f := range z.File {
		name, ok := strings.CutPrefix(f.Name, modulePath+"@"+version+"/")
		if !ok {
			t.Fatalf("unexpected archive member %s", f.Name)
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		if err := errors.Join(err, r.Close()); err != nil {
			t.Fatal(err)
		}
		files[name] = string(data)
	}
	if !maps.Equal(files, want) {
		t.Errorf("archive contains %v, want %v", files, want)
	}
	for file, contents := range map[string]string{escaped + ".mod": mod, "list": version + "\n"} {
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil || string(data) != contents {
			t.Errorf("proxy metadata %s = %q, %v", file, data, err)
		}
	}
	info, err := os.ReadFile(filepath.Join(dir, escaped+".info"))
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Version string
		Time    time.Time
	}
	if err := json.Unmarshal(info, &v); err != nil || v.Version != version || v.Time.IsZero() {
		t.Errorf("proxy version metadata = %s, %v", info, err)
	}
	if err := prepare([]string{proxy, version}); !errors.Is(err, os.ErrExist) {
		t.Errorf("preparing an existing proxy returned %v", err)
	}
	missing := filepath.Join(t.TempDir(), "absent")
	if err := prepare([]string{filepath.Join(t.TempDir(), "proxy"), version, missing}); !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), missing) {
		t.Errorf("missing dependency root returned %v", err)
	}
	if _, err := writeModule(t.TempDir(), "invalid-version"); err == nil {
		t.Error("accepted invalid candidate version")
	}
}

func TestDownloadStopsBeforeWritingWhenScratchCreationFails(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.org/p\ngo 1.26\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing")
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, missing)
	}
	if _, err := download(root); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("blocked temporary module directory: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("working directory changed: %v, %v", entries, err)
	}
}

func TestRelativeProxyRequiresAWorkingDirectory(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux reports an unlinked working directory through Getwd")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := prepare([]string{"proxy", "v1.0.0"}); err == nil || !strings.Contains(err.Error(), "getwd") {
		t.Errorf("resolving a relative proxy without a working directory returned %v", err)
	}
}

func TestProxyRejectsMalformedDownloadMetadata(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	var syntax *json.SyntaxError
	if err := dependencies(t.TempDir(), []string{dir}, map[string][]string{}); !errors.As(err, &syntax) {
		t.Errorf("malformed download metadata lost its JSON error: %v", err)
	}
}
