package stage

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDuplicateRefusesMissingInputsAndNeverReplacesAnExistingCopy(t *testing.T) {
	root := t.TempDir()
	source, destination := filepath.Join(root, "source"), filepath.Join(root, "copy")
	if err := duplicate(source, destination); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing source returned %v", err)
	}
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing input left a destination: %v", err)
	}
	if err := os.WriteFile(source, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := duplicate(source, destination); !errors.Is(err, os.ErrExist) {
		t.Errorf("existing destination returned %v", err)
	}
	if got, err := os.ReadFile(destination); err != nil || string(got) != "existing" {
		t.Errorf("existing destination changed to %q: %v", got, err)
	}
}

func TestPrivateSnapshotErrorsPreserveTheFileThatBlockedCreation(t *testing.T) {
	root := t.TempDir()
	obstruction := filepath.Join(root, "inputs")
	if err := os.WriteFile(obstruction, []byte("occupied"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := capture(layout{base: root}, obstruction); !errors.Is(err, os.ErrExist) {
		t.Errorf("snapshot creation over an existing file returned %v", err)
	}
	if got, err := os.ReadFile(obstruction); err != nil || string(got) != "occupied" {
		t.Errorf("snapshot creation damaged the existing file: %q, %v", got, err)
	}
}

func TestOverlappingWorkspaceInputsKeepEverySiblingAndOneCopyOfEachFile(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "vendor-module")
	if err := os.Mkdir(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	files := []string{"a.go", "z.go", filepath.Join("vendor-module", "main.go")}
	for _, rel := range files {
		if err := os.WriteFile(filepath.Join(root, rel), []byte(rel), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	seed := filepath.Join(t.TempDir(), "seed")
	snap, err := capture(layout{base: root, dir: root, inputs: []string{filepath.Join(root, "a.go"), nested, root}}, seed)
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range files {
		got, ok := snap[rel]
		if !ok || got.sum != sha256.Sum256([]byte(rel)) {
			t.Errorf("snapshot missing the original contents of %s", rel)
		}
	}
	if entries, err := os.ReadDir(seed); err != nil || len(entries) != len(files) {
		t.Errorf("private seed has %v, %v, want %d files", entries, err, len(files))
	}
}

func TestSnapshotsReportUnreadableSourcesAtTheirOriginalPath(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, "missing.go")
	if _, err := digest(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("digest of a missing file returned %v", err)
	}
	if _, err := digest(root); err == nil {
		t.Error("digested a directory as a regular file")
	}
	_, err := capture(layout{base: root, dir: root, inputs: []string{missing}}, filepath.Join(t.TempDir(), "seed"))
	var pathErr *os.PathError
	if !errors.As(err, &pathErr) || pathErr.Path != missing {
		t.Errorf("capturing a missing source returned %v, want its original path", err)
	}
}

func TestSnapshotOfAGitWorktreeKeepsFilesBesideTheGitFile(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{".git", "go.mod", "source.go"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := capture(layout{base: root, dir: root, inputs: []string{root}}, filepath.Join(t.TempDir(), "seed"))
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := files[".git"]; exists {
		t.Error("copied worktree Git metadata")
	}
	for _, name := range []string{"go.mod", "source.go"} {
		got, err := os.ReadFile(files[name].path)
		if err != nil || string(got) != name {
			t.Errorf("captured %s = %q, %v", name, got, err)
		}
	}
}

func TestRestoringAnUnmodifiedSourcePreservesTheExistingFile(t *testing.T) {
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "source.go"), []byte("package example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	files, err := capture(layout{base: source, dir: source, inputs: []string{source}}, filepath.Join(t.TempDir(), "seed"))
	if err != nil {
		t.Fatal(err)
	}
	worker := t.TempDir()
	if err := files.restore(worker); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(worker, "source.go")
	opened, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := opened.Close(); err != nil {
			t.Error(err)
		}
	}()
	before, err := opened.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if err := files.restore(worker); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Errorf("restore replaced an unchanged worker file: %v", err)
	}
}

func TestRemovingAPrivateTreeLeavesLinkedTargetsAlone(t *testing.T) {
	dir, target := t.TempDir(), t.TempDir()
	tree := filepath.Join(dir, "worker")
	if err := os.Mkdir(tree, 0o755); err != nil {
		t.Fatal(err)
	}
	Symlink(t, target, filepath.Join(tree, "linked"))
	if err := os.Chmod(target, 0o755); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := removeTree(tree); err != nil {
			t.Fatal(err)
		}
	}
	after, err := os.Stat(target)
	if err != nil || before.Mode() != after.Mode() || !os.SameFile(before, after) {
		t.Errorf("deleting the private tree changed its link target: %v, %v", after, err)
	}
}

func TestRestorePropagatesMissingSeedsAndLeavesUnknownTimesAlone(t *testing.T) {
	root := t.TempDir()
	path := sourceFile(t, root, "file", "contents")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := (entry{mode: 0o600}).metadata(path); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(path); err != nil || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("unspecified time changed from %v to %v, %v", before.ModTime(), after, err)
	}
	missing := filepath.Join(root, "missing")
	s := snapshot{".": {mode: os.ModeDir | 0o700}, "file": {mode: 0o600, path: missing}}
	if err := s.restore(root); !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), missing) {
		t.Errorf("missing seed error = %v", err)
	}
}

func TestRestoreRefusesInvalidLinksAndPreservesConflictingDirectories(t *testing.T) {
	root := t.TempDir()
	name := sourceFile(t, root, "file", "private")
	link := entry{mode: os.ModeSymlink, path: "file"}
	if err := (snapshot{"file": link}).restoreLinks(root, []string{"file"}); err == nil {
		t.Fatal("replaced a regular file while updating a link")
	}
	original := entry{mode: 0o600, path: name}
	var why *os.PathError
	if err := original.restore(root); !errors.As(err, &why) || why.Path != root || why.Op != "remove" {
		t.Errorf("unexpected error for an occupied directory: %v", err)
	}
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	matching := entry{mode: info.Mode().Perm(), mtime: info.ModTime(), path: name}
	if err := matching.restore(root); !errors.As(err, &why) || why.Path != root || why.Op == "remove" {
		t.Errorf("lost the error reading an unexpected directory: %v", err)
	}
	if got, err := os.ReadFile(name); err != nil || string(got) != "private" {
		t.Fatalf("lost the conflicting directory's files: %q, %v", got, err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	blocked := filepath.Join(name, "child")
	for _, restore := range []func(string) error{original.restore, snapshot{}.restore, removeTree} {
		if err := restore(blocked); !errors.As(err, &why) || why.Op != "lstat" || why.Path != blocked {
			t.Errorf("lost the first path error: %v", err)
		}
	}
	dir := t.TempDir()
	long := strings.Repeat("a", 1024)
	s := snapshot{".": {mode: os.ModeDir | 0o700}, long: {mode: os.ModeDir | 0o700}}
	if err := s.restore(dir); !errors.As(err, &why) || why.Op != "mkdir" || why.Path != filepath.Join(dir, long) {
		t.Errorf("invalid directory name returned %v", err)
	}
}

func TestDirectoryModeAllowsRestoringChildrenAndRevertsAfterwards(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows directory permissions do not enforce Unix write bits")
	}
	dir := t.TempDir()
	seed := sourceFile(t, t.TempDir(), "seed", "source")
	s := snapshot{".": {mode: os.ModeDir | 0o500}, "restored": {mode: 0o600, path: seed}}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})
	if err := s.restore(dir); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o500 {
		t.Errorf("original directory permissions were lost: %v, %v", info, err)
	}
}

func TestPrepareRejectsPathsWithoutACommonBase(t *testing.T) {
	base := t.TempDir()
	for _, l := range []layout{
		{base: base, dir: "relative"},
		{base: base, dir: base, workFile: "relative"},
		{base: base, dir: base, modules: []string{"relative"}},
	} {
		s := Stage{WorkDir: t.TempDir(), Tree: t.TempDir()}
		if err := s.prepare(l); err == nil || s.files != nil {
			t.Errorf("prepared inconsistent layout %v: %v", l, err)
		}
	}
	if _, err := capture(layout{base: "relative", inputs: []string{base}}, filepath.Join(t.TempDir(), "seed")); err == nil {
		t.Error("captured inputs outside the layout")
	}
	s := Stage{WorkDir: filepath.Join(t.TempDir(), "missing"), Tree: t.TempDir()}
	_, readErr := os.ReadDir(s.WorkDir)
	var want, got *os.PathError
	if !errors.As(readErr, &want) {
		t.Fatal("expected a missing directory")
	}
	err := s.prepare(layout{base: base, dir: base})
	if !errors.Is(err, os.ErrNotExist) || !errors.As(err, &got) || got.Op != want.Op || got.Path != want.Path || s.session != "" {
		t.Errorf("session %q returned %v, want %v", s.session, err, readErr)
	}
}

func TestCaptureRefusesAnAbsoluteLinkEvenToAnIncludedFile(t *testing.T) {
	dir := sourceDir(t)
	input := sourceFile(t, dir, "fixture", "source")
	alias := filepath.Join(dir, "alias")
	Symlink(t, input, alias)
	_, err := capture(layout{dir: dir, base: dir, inputs: []string{dir}}, filepath.Join(t.TempDir(), "seed"))
	if err == nil || !strings.Contains(err.Error(), "link "+alias+" points outside the copy") {
		t.Errorf("absolute link to a project file: %v", err)
	}
}

func TestCaptureReportsADanglingRelativeSymlink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	Symlink(t, "missing", link)
	_, err := capture(layout{dir: dir, base: dir, inputs: []string{dir}}, filepath.Join(t.TempDir(), "seed"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing link target returned %v", err)
	}
}

func TestRestoreReportsTheFirstFilesystemFailure(t *testing.T) {
	root := sourceDir(t)
	missing := filepath.Join(root, "missing")
	var cause *os.PathError
	if _, err := inspect(missing, "off", ""); !errors.As(err, &cause) || cause.Path != missing {
		t.Errorf("missing project: %v", err)
	}
	absent := entry{mode: 0o600, mtime: time.Unix(1, 0)}
	if err := absent.metadata(missing); !errors.As(err, &cause) || cause.Path != missing || cause.Op == "chmod" {
		t.Errorf("missing time target: %v", err)
	}
	source := sourceFile(t, root, "source", "payload")
	path := filepath.Join(root, "target")
	mtime := time.Unix(1700000000, 0)
	files := snapshot{".": {mode: os.ModeDir | 0o700}, "copy": {path: source, mode: 0o600, mtime: mtime}}
	if err := files.restore(path); err != nil {
		t.Fatal(err)
	}
	copyInfo, err := os.Stat(filepath.Join(path, "copy"))
	if err != nil || !copyInfo.ModTime().Equal(mtime) {
		t.Errorf("restored file timestamp: %v, %v", copyInfo, err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	Symlink(t, "missing", filepath.Join(root, "alias"))
	files["."] = entry{mode: os.ModeDir | 0o700, mtime: mtime}
	files["alias"] = entry{mode: os.ModeSymlink, path: "copy"}
	if err := files.restore(path); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(mtime) {
		t.Errorf("directory timestamp after creating a link: %v, %v", info, err)
	}
	work := filepath.Join(root, "alias", "cache")
	sourceFile(t, root, "go.mod", "module example.org/p\ngo 1.26\n")
	if s, err := Open(root, "off", "", work); s != nil || !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "missing") {
		t.Errorf("missing cache target: %v", err)
	}
}

func TestSnapshotReportsTheInaccessibleInputBeforeHashingTheCopy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not use Unix read permissions")
	}
	root := t.TempDir()
	path := sourceFile(t, root, "private", "input")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); !errors.Is(err, os.ErrPermission) {
		t.Skip("the process can read files without read permission")
	}
	_, err := capture(layout{base: root, inputs: []string{root}}, filepath.Join(t.TempDir(), "seed"))
	if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), path) {
		t.Errorf("inaccessible input returned %v", err)
	}
}

func TestRestorePreservesTheFirstErrorInAReadOnlyParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not use Unix directory permissions")
	}
	dir := t.TempDir()
	file := sourceFile(t, dir, "file", "data")
	link := filepath.Join(dir, "link")
	Symlink(t, "file", link)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})
	missing := filepath.Join(dir, "absent")
	if err := os.Mkdir(missing, 0o700); !errors.Is(err, os.ErrPermission) {
		t.Skip("the process can create directories without write permission")
	}
	t.Chdir(t.TempDir())
	stage := Stage{WorkDir: dir, Tree: t.TempDir()}
	if err := stage.prepare(layout{base: dir, dir: dir}); !errors.Is(err, os.ErrPermission) || stage.session != "" {
		t.Errorf("creating a session under a read-only parent: %q, %v", stage.session, err)
	}
	s := snapshot{".": {mode: os.ModeDir | 0o700}}
	for _, tc := range []struct {
		path, op string
		restore  func(string) error
	}{{missing, "mkdir", s.restore}, {file, "remove", s.restore}, {link, "remove", s.restore}} {
		var why *os.PathError
		if err := tc.restore(tc.path); !errors.As(err, &why) || why.Op != tc.op || why.Path != tc.path || !errors.Is(err, os.ErrPermission) {
			t.Errorf("expected %s failure for %s, got %v", tc.op, tc.path, err)
		}
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "data" {
		t.Errorf("the original file changed to %q, %v", got, err)
	}
	if got, err := os.Readlink(link); err != nil || got != "file" {
		t.Errorf("the original link changed to %q, %v", got, err)
	}
}

func TestSuccessorLeavesAnInterruptedRunsWorkerPathsAlone(t *testing.T) {
	root, cache := sourceDir(t), sourceDir(t)
	sourceFile(t, root, "go.mod", "module example.org/app\ngo 1.26\n")
	open := func() (*Stage, *Worker) {
		t.Helper()
		s, err := Open(root, "off", "", cache)
		if err != nil {
			t.Fatal(err)
		}
		w, err := s.Worker(0)
		if err != nil {
			t.Fatal(err)
		}
		return s, w
	}
	first, old := open()
	marker := sourceFile(t, old.Dir, "running", "previous invocation")
	if err := first.lock.Close(); err != nil {
		t.Fatal(err)
	}
	second, current := open()
	if first.Dir == second.Dir || old.Dir == current.Dir {
		t.Error("reused a private directory after losing the lock before cleanup")
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "previous invocation" {
		t.Errorf("changed the interrupted worker: %q, %v", data, err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	third, reused := open()
	if current.Dir != reused.Dir || second.Dir != third.Dir {
		t.Error("clean shutdown changed the new worker paths")
	}
	if err := third.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreLinksReportsMissingRootsAndOccupiedNames(t *testing.T) {
	dir := t.TempDir()
	files := snapshot{"alias": {mode: os.ModeSymlink, path: "fixture"}}
	names := []string{"alias"}
	missing := filepath.Join(dir, "missing")
	if err := files.restoreLinks(missing, names); !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), missing) {
		t.Errorf("missing root: %v", err)
	}
	sourceFile(t, dir, "fixture", "input")
	sourceFile(t, dir, "alias", "reserved")
	Symlink(t, "fixture", filepath.Join(dir, "supported"))
	if err := files.restoreLinks(dir, names); !errors.Is(err, os.ErrExist) {
		t.Errorf("occupied link name: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "alias")); err != nil || string(got) != "reserved" {
		t.Errorf("restoration changed an occupied path: %q, %v", got, err)
	}
}

func TestSnapshotRefusesToCopyADevice(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Windows null device has no directory entry")
	}
	parent := filepath.Dir(os.DevNull)
	l := layout{dir: parent, base: parent, inputs: []string{os.DevNull}}
	if _, err := capture(l, filepath.Join(t.TempDir(), "seed")); err == nil || !strings.Contains(err.Error(), "cannot stage "+os.DevNull) {
		t.Errorf("staging a device returned %v", err)
	}
}
