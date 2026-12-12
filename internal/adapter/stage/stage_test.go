package stage_test

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/P4suta/mjul/internal/adapter/stage"
)

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func contents(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Errorf("read %s = %q, %v; want %q", path, got, err, want)
	}
}

func missing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unexpected entry at %s: %v", path, err)
	}
}

func TestStageDropsPrivateInputsAndFingerprintsContentSeparatelyFromTimes(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	write(t, filepath.Join(root, "go.mod"), "module example.org/project\ngo 1.26\n")
	data := filepath.Join(root, "data")
	write(t, data, "first")
	initial := time.Unix(1700000000, 0)
	fingerprint := func(mtime time.Time) (string, string) {
		t.Helper()
		if err := os.Chtimes(data, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		s, err := stage.Open(root, "off", "", cache)
		if err != nil {
			t.Fatal(err)
		}
		withoutTime, withTime := s.Fingerprint(false), s.Fingerprint(true)
		if _, err := s.Worker(-1); err == nil {
			t.Error("a negative worker index opened a copy")
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(s.WorkDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "run-") {
				t.Errorf("closed stage retained private inputs at %s", e.Name())
			}
		}
		return withoutTime, withTime
	}
	source, first := fingerprint(initial)
	sameSource, differentTime := fingerprint(initial.Add(time.Minute))
	if source != sameSource || first == differentTime {
		t.Fatal("a timestamp change must alter only the fingerprint used for cache reuse")
	}
	write(t, data, "other")
	differentSource, sameTime := fingerprint(initial)
	if source == differentSource || first == sameTime {
		t.Fatal("both fingerprints must detect changed bytes with the original size and timestamp")
	}
}

func TestStageMirrorsWorkspaceMembersAndLocalReplacements(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "workspace")
	write(t, filepath.Join(work, "go.work"), "go 1.26\nuse ../app\n")
	write(t, filepath.Join(root, "app", "go.mod"), "module example.org/app\ngo 1.26\nreplace example.org/lib => ../lib\n")
	write(t, filepath.Join(root, "lib", "go.mod"), "module example.org/lib\ngo 1.26\n")
	write(t, filepath.Join(root, "app", ".git", "config"), "private")
	write(t, filepath.Join(work, "mjul-report", "results.json"), "last run")
	write(t, filepath.Join(work, "notes.txt"), "outside the listed modules")
	write(t, filepath.Join(root, "unrelated", "private"), "private")
	s, err := stage.Open(work, "", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	contents(t, filepath.Join(s.Dir, "go.work"), "go 1.26\nuse ../app\n")
	contents(t, filepath.Join(s.Dir, "..", "lib", "go.mod"), "module example.org/lib\ngo 1.26\n")
	missing(t, filepath.Join(s.Dir, "..", "app", ".git"))
	missing(t, filepath.Join(s.Dir, "..", "unrelated"))
	missing(t, filepath.Join(s.Dir, "mjul-report"))
	missing(t, filepath.Join(s.Dir, "notes.txt"))
	if len(s.Modules) != 1 || filepath.Clean(s.Modules[0]) != filepath.Join(s.Dir, "..", "app") {
		t.Errorf("workspace modules = %v", s.Modules)
	}
}

func TestPrivateCopyRestoresBytesModeTimeAndRemovedEntries(t *testing.T) {
	source, cache := t.TempDir(), t.TempDir()
	write(t, filepath.Join(source, "go.mod"), "module sample\ngo 1.26\n")
	original := filepath.Join(source, "testdata", "input")
	write(t, original, "clean")
	stamp := time.Unix(1700000000, 0)
	if err := os.Chtimes(original, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	s, err := stage.Open(source, "off", "", cache)
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.Worker(0)
	if err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(w.Dir, "testdata", "input")
	write(t, private, "dirty")
	if err := os.Chtimes(private, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(w.Dir, "extra"), "new")
	nested := filepath.Join(w.Dir, "generated", "nested")
	write(t, filepath.Join(nested, "scratch"), "temporary")
	if err := os.Chmod(nested, 0o500); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(w.Dir, "go.mod")); err != nil {
		t.Fatal(err)
	}
	if err := w.Restore(); err != nil {
		t.Fatal(err)
	}
	contents(t, private, "clean")
	contents(t, filepath.Join(w.Dir, "go.mod"), "module sample\ngo 1.26\n")
	missing(t, filepath.Join(w.Dir, "extra"))
	missing(t, filepath.Join(w.Dir, "generated"))
	if err := os.Chmod(private, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := w.Restore(); err != nil {
		t.Fatal(err)
	}
	a, err := os.Stat(original)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.Stat(private)
	if err != nil {
		t.Fatal(err)
	}
	if !b.ModTime().Equal(stamp) || b.Mode() != a.Mode() || !a.ModTime().Equal(stamp) {
		t.Errorf("original and copy after restore: %v, %v", a, b)
	}
	contents(t, original, "clean")
	first := s.Dir
	firstWorker := w.Tree
	if _, err := stage.Open(source, "off", "", cache); err == nil {
		t.Error("a second run acquired the active build directory")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = stage.Open(source, "off", "", cache)
	if err != nil {
		t.Fatal(err)
	}
	if s.Dir != first {
		t.Errorf("build path changed from %s to %s", first, s.Dir)
	}
	w, err = s.Worker(0)
	if err != nil {
		t.Fatal(err)
	}
	if w.Tree != firstWorker {
		t.Errorf("worker build directory changed from %s to %s", firstWorker, w.Tree)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCopyHandlesRelativeLinksAndRefusesLinksToTheOriginal(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module sample\ngo 1.26\n")
	write(t, filepath.Join(dir, "data"), "inside")
	stage.Symlink(t, "data", filepath.Join(dir, "link"))
	stage.Symlink(t, "data", filepath.Join(dir, "alias"))
	cache := t.TempDir()
	s, err := stage.Open(dir, "off", "", cache)
	if err != nil {
		t.Fatal(err)
	}
	contents(t, filepath.Join(s.Dir, "link"), "inside")
	original, err := os.Stat(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.Stat(filepath.Join(s.Dir, "data")); err != nil || got.Mode() != original.Mode() || !got.ModTime().Equal(original.ModTime()) {
		t.Errorf("link metadata changed the target: %v, %v", got, err)
	}
	w, err := s.Worker(0)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(w.Dir, "link")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "data")
	write(t, outside, "outside")
	stage.Symlink(t, outside, link)
	if err := w.Restore(); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(link); err != nil || target != "data" {
		t.Errorf("restored link points to %q: %v", target, err)
	}
	contents(t, link, "inside")
	contents(t, outside, "outside")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	stage.Symlink(t, filepath.Join(dir, "data"), filepath.Join(dir, "absolute"))
	if _, err := stage.Open(dir, "off", "", cache); err == nil {
		t.Error("copied a link that can write to the original file")
	}
	if err := os.Remove(filepath.Join(dir, "absolute")); err != nil {
		t.Fatal(err)
	}
	s, err = stage.Open(dir, "off", "", cache)
	if err != nil {
		t.Fatalf("failed stage creation left the cache locked: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreReappliesDirectoryMetadataAfterWritingEveryChild(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "go.mod"), "module example.org/project\ngo 1.26\n")
	write(t, filepath.Join(root, "data", "nested", "file"), "unchanged")
	names := []string{".", "data", filepath.Join("data", "nested")}
	want := map[string]os.FileInfo{}
	for i, name := range names {
		path := filepath.Join(root, name)
		stamp := time.Unix(1700000000+int64(i)*100, 0)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		want[name] = info
	}
	s, err := stage.Open(root, "off", "", t.TempDir())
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
	for _, name := range names {
		write(t, filepath.Join(w.Dir, name, "extra"), "created by a test")
	}
	if err := w.Restore(); err != nil {
		t.Fatal(err)
	}
	for name, expected := range want {
		info, err := os.Stat(filepath.Join(w.Dir, name))
		if err != nil || !info.ModTime().Equal(expected.ModTime()) || info.Mode() != expected.Mode() {
			t.Errorf("restored directory %s = %v, %v, want %v", name, info, err, expected)
		}
		missing(t, filepath.Join(w.Dir, name, "extra"))
	}
}

func TestStageReportsAndPreservesACacheObstruction(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	write(t, filepath.Join(root, "go.mod"), "module example.org/test\ngo 1.26\n")
	s, err := stage.Open(root, "off", "", cache)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(s.WorkDir, "lock")
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(lock, "keep"), "original")
	_, err = stage.Open(root, "off", "", cache)
	var issue *os.PathError
	if !errors.As(err, &issue) || issue.Path != lock {
		t.Errorf("obstructed cache lock returned %v", err)
	}
	contents(t, filepath.Join(lock, "keep"), "original")
	if err := os.RemoveAll(s.WorkDir); err != nil {
		t.Fatal(err)
	}
	write(t, s.WorkDir, "original")
	_, err = stage.Open(root, "off", "", cache)
	if !errors.As(err, &issue) || issue.Path != s.WorkDir {
		t.Errorf("obstructed cache directory returned %v", err)
	}
	contents(t, s.WorkDir, "original")
}

func TestRestoreReplacesEntriesWhoseTypeChangedAndRecreatesTheWorkerRoot(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "go.mod"), "module example.org/project\ngo 1.26\n")
	write(t, filepath.Join(root, "dir", "input"), "tree data")
	write(t, filepath.Join(root, "file"), "file data")
	s, err := stage.Open(root, "off", "", t.TempDir())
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
	dir, file := filepath.Join(w.Dir, "dir"), filepath.Join(w.Dir, "file")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "file in place of directory")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(file, "child"), "directory in place of file")
	check := func() {
		t.Helper()
		if err := w.Restore(); err != nil {
			t.Fatal(err)
		}
		contents(t, filepath.Join(dir, "input"), "tree data")
		contents(t, file, "file data")
	}
	check()
	if err := os.RemoveAll(w.Tree); err != nil {
		t.Fatal(err)
	}
	write(t, w.Tree, "file in place of worker root")
	check()
}

func TestCopyRootIncludesTheRequestedDirectoryAndRequiresAnAncestor(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "project")
	write(t, filepath.Join(app, "go.mod"), "module example.org/project\ngo 1.26\nreplace example.org/pkg => example.org/alternate v1.0.0\n")
	write(t, filepath.Join(root, "data", "value"), "included")
	cache := t.TempDir()
	for _, wider := range []string{"..", root} {
		s, err := stage.Open(app, "off", wider, cache)
		if err != nil {
			t.Fatal(err)
		}
		contents(t, filepath.Join(s.Dir, "..", "data", "value"), "included")
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, outside := range []string{"../data", "../missing"} {
		if _, err := stage.Open(app, "off", outside, cache); err == nil {
			t.Errorf("accepted an invalid copy root %q", outside)
		}
	}
}

func TestExplicitWorkspaceCopiesItsChecksumAndWorkspaceReplacements(t *testing.T) {
	root, cache := filepath.Join(t.TempDir(), "two words"), t.TempDir()
	app := filepath.Join(root, "project")
	lib := filepath.Join(root, "library")
	write(t, filepath.Join(app, "go.mod"), "module example.org/project\ngo 1.26\n")
	write(t, filepath.Join(lib, "go.mod"), "module example.org/library\ngo 1.26\n")
	write(t, filepath.Join(lib, "data"), "dependency")
	work := filepath.Join(root, "workspace", "custom.work")
	write(t, work, "go 1.26\nuse ../project\nreplace example.org/library => ../library\n")
	write(t, work+".sum", "workspace checksum")
	s, err := stage.Open(app, work, "", cache)
	if err != nil {
		t.Fatal(err)
	}
	contents(t, s.WorkFile+".sum", "workspace checksum")
	contents(t, filepath.Join(s.Dir, "..", "library", "data"), "dependency")
	if len(s.Modules) != 1 || s.Modules[0] != s.Dir {
		t.Errorf("explicit workspace selected %v, want %s", s.Modules, s.Dir)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	write(t, work, "go 1.26\nuse "+strconv.Quote(filepath.ToSlash(app))+"\n")
	if _, err := stage.Open(app, work, "", cache); err == nil || !strings.Contains(err.Error(), "absolute module path") {
		t.Errorf("absolute workspace member returned %v", err)
	}
}

func TestStageDistinguishesInvalidPathsAndModuleDefinitions(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	malformed := filepath.Join(root, "invalid")
	write(t, filepath.Join(malformed, "go.mod"), "not-a-module-directive\n")
	good := filepath.Join(root, "valid")
	write(t, filepath.Join(good, "go.mod"), "module example.org/project\ngo 1.26\n")
	work := filepath.Join(root, "bad.work")
	write(t, work, "not-a-workspace-directive\n")
	for _, tc := range []struct{ dir, work, message string }{
		{".", "off", "must be absolute"}, {good, "relative.work", "must be absolute"},
		{root, "off", "no go.mod or go.work"}, {malformed, "off", "not-a-module-directive"},
		{good, work, "not-a-workspace-directive"},
	} {
		if _, err := stage.Open(tc.dir, tc.work, "", cache); err == nil || !strings.Contains(err.Error(), tc.message) {
			t.Errorf("open %s, %s returned %v, want %q", tc.dir, tc.work, err, tc.message)
		}
	}
	for _, tc := range []struct{ dir, work string }{{filepath.Join(root, "missing"), "auto"}, {filepath.Join(root, "missing"), "off"}, {good, work + ".missing"}} {
		var failed *os.PathError
		if _, err := stage.Open(tc.dir, tc.work, "", cache); !errors.Is(err, os.ErrNotExist) || !errors.As(err, &failed) || !strings.HasSuffix(failed.Path, "missing") {
			t.Errorf("missing path for %s, %s returned %v", tc.dir, tc.work, err)
		}
	}
}

func TestCacheAliasCannotCreateDirectoriesInSource(t *testing.T) {
	dir, elsewhere := t.TempDir(), t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module sample\ngo 1.26\n")
	alias := filepath.Join(elsewhere, "alias")
	stage.Symlink(t, dir, alias)
	if _, err := stage.Open(dir, "off", "", filepath.Join(alias, "cache")); err == nil {
		t.Fatal("accepted a cache under the source")
	}
	missing(t, filepath.Join(dir, "cache"))
}

func TestStageFindsTheModuleAboveTheRequestedDirectory(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	write(t, filepath.Join(root, "go.mod"), "module example.org/p\ngo 1.26\n")
	nested := filepath.Join(root, "internal", "deep")
	write(t, filepath.Join(nested, "value.go"), "package deep\n")
	if _, err := stage.Open(nested, "off", "", "relative-cache"); err == nil || !strings.Contains(err.Error(), "must be absolute") {
		t.Errorf("relative cache returned %v", err)
	}
	s, err := stage.Open(nested, "off", "", cache)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	if len(s.Modules) != 1 || s.Modules[0] != s.Tree || s.Dir != filepath.Join(s.Tree, "internal", "deep") {
		t.Errorf("module roots %v, copied tree %s, entry point %s", s.Modules, s.Tree, s.Dir)
	}
	if _, err := s.Worker(-1); err == nil {
		t.Error("created a worker for a negative index")
	}
}

func TestChangingOnlyALinkTargetChangesTheContentFingerprint(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module example.org/p\ngo 1.26\n")
	for _, name := range []string{"first", "second"} {
		write(t, filepath.Join(dir, name), "same contents")
	}
	link := filepath.Join(dir, "current")
	var fingerprints []string
	for _, target := range []string{"first", "second"} {
		stage.Symlink(t, target, link)
		s, err := stage.Open(dir, "off", "", cache)
		if err != nil {
			t.Fatal(err)
		}
		fingerprints = append(fingerprints, s.Fingerprint(false))
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
	}
	if fingerprints[0] == fingerprints[1] {
		t.Error("changing the relative link target reused the source fingerprint")
	}
}

func TestWorkspaceAppliesReplacementsBeforeOpeningLocalDirectories(t *testing.T) {
	for _, tc := range []struct {
		module, work string
		overrides    bool
	}{
		{"", "", true}, {" v1.0.0", "", true}, {" v1.0.0", " v1.0.0", true},
		{" v1.0.0", " v1.1.0", false}, {"", " v1.1.0", false},
	} {
		root := t.TempDir()
		app := filepath.Join(root, "app")
		const dep = "replace example.org/dep"
		write(t, filepath.Join(app, "go.mod"), "module example.org/app\ngo 1.26\n"+dep+tc.module+" => ../missing\n")
		write(t, filepath.Join(root, "go.work"), "go 1.26\nuse ./app\n"+dep+tc.work+" => ./lib\n")
		write(t, filepath.Join(root, "lib", "data"), "replacement")
		s, err := stage.Open(app, "auto", "", t.TempDir())
		switch {
		case !tc.overrides:
			if !errors.Is(err, os.ErrNotExist) {
				t.Errorf("unrelated replacement %v hid a missing target: %v", tc, err)
			}
		case err != nil:
			t.Errorf("overridden replacement %v: %v", tc, err)
		default:
			contents(t, filepath.Join(s.Dir, "..", "lib", "data"), "replacement")
		}
		if s != nil {
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestOnlyLinksWithATargetInThePrivateCopyCanBeStaged(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "app")
	write(t, filepath.Join(app, "go.mod"), "module example.org/app\ngo 1.26\n")
	write(t, filepath.Join(app, "data"), "in module")
	link := filepath.Join(app, "link")
	stage.Symlink(t, filepath.Join("..", "app", "data"), link)
	check := func(work, target string) {
		t.Helper()
		s, err := stage.Open(app, work, "", t.TempDir())
		if s != nil {
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if err == nil || !strings.Contains(err.Error(), "link") || !strings.Contains(err.Error(), target) || !strings.Contains(err.Error(), "--copy-root") {
			t.Errorf("staging a link outside the copied inputs: %v", err)
		}
	}
	check("off", "data")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "go.work"), "go 1.26\nuse ./app\n")
	write(t, filepath.Join(root, "shared", "settings"), "in workspace")
	stage.Symlink(t, filepath.Join("..", "shared", "settings"), link)
	check("auto", "settings")
	s, err := stage.Open(app, "auto", "..", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	contents(t, filepath.Join(s.Dir, "link"), "in workspace")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreCreatesLinkedDirectoriesBeforeTheirAliases(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "go.mod"), "module example.org/app\ngo 1.26\n")
	write(t, filepath.Join(root, "zdata", "file"), "data")
	stage.Symlink(t, "zdata", filepath.Join(root, "target"))
	stage.Symlink(t, "target", filepath.Join(root, "alias"))
	s, err := stage.Open(root, "off", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	contents(t, filepath.Join(s.Dir, "alias", "file"), "data")
	w, err := s.Worker(0)
	if err != nil {
		t.Fatal(err)
	}
	alias, target := filepath.Join(w.Dir, "alias"), filepath.Join(w.Dir, "target")
	for _, p := range []string{alias, target} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	stage.Symlink(t, "target", alias)
	if err := w.Restore(); err != nil {
		t.Fatal(err)
	}
	contents(t, filepath.Join(alias, "file"), "data")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreSeparatesHardLinkedFixturesWithMatchingMetadata(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "go.mod"), "module example.org/app\ngo 1.26\n")
	for _, name := range []string{"first", "second"} {
		p := filepath.Join(root, name)
		write(t, p, "same")
		at := time.Unix(1700000000, 0)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	s, err := stage.Open(root, "off", "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.Worker(0)
	if err != nil {
		t.Fatal(err)
	}
	first, second := filepath.Join(w.Dir, "first"), filepath.Join(w.Dir, "second")
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(first, second); err != nil {
		t.Fatal(err)
	}
	if err := w.Restore(); err != nil {
		t.Fatal(err)
	}
	write(t, second, "changed")
	contents(t, first, "same")
	contents(t, filepath.Join(root, "second"), "same")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}
