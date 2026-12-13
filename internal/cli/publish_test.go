package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/P4suta/mjul/internal/adapter/storage"
)

func TestReportWritersShareOneLockAndReleaseItOnFailure(t *testing.T) {
	dir := t.TempDir()
	path, err := reportDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := storage.Lock(filepath.Join(path, ".mjul-lock"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"report.json": []byte("current")}
	if err := publishReports(dir, files, false); err == nil || !strings.Contains(err.Error(), "lock ") {
		t.Errorf("a second publisher did not report the lock: %v", err)
	}
	var diag strings.Builder
	if code := Execute(t.Context(), dir, []string{"report"}, io.Discard, &diag); code != 5 || !strings.Contains(diag.String(), "lock ") {
		t.Errorf("report read the missing input before locking: %d, %s", code, diag.String())
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	block := filepath.Join(path, "report.json")
	if err := os.Mkdir(block, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := publishReports(dir, files, false); err == nil {
		t.Fatal("published over an existing directory")
	}
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	if err := publishReports(dir, files, false); err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || string(files["report.json"]) != "current" {
		t.Errorf("publishing changed the caller's outputs: %v", files)
	}
}

func TestInterruptedPublicationNeverPairsProjectionsFromDifferentRuns(t *testing.T) {
	const native = "report.json"
	previous := map[string][]byte{native: []byte("first"), "index.html": []byte("first"), "stryker.json": []byte("first")}
	current := map[string][]byte{native: []byte("second"), "summary.md": []byte("second"), "stryker.json": []byte("second")}
	interruption := errors.New("write interrupted")
	for failAt := 1; failAt <= 12; failAt++ {
		dir := t.TempDir()
		if err := publishReports(dir, previous, false); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "mjul-report")
		read := func(name string) string {
			t.Helper()
			data, err := os.ReadFile(filepath.Join(path, name))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			return string(data)
		}
		previousFormats := read(projectionList)
		steps := 0
		err := replaceReports(path, current, false, func(source, dest string) error {
			steps++
			generation := read(native)
			for _, file := range []string{"index.html", "summary.md", "stryker.json"} {
				if value := read(file); value != "" {
					if generation != "" && value != generation {
						t.Fatalf("step %d exposed %q with %q", steps, value, generation)
					}
					generation = value
				}
			}
			if steps == failAt {
				return interruption
			}
			return os.Rename(source, dest)
		})
		if steps < failAt {
			if err != nil || read(native) != "second" || read("index.html") != "" || read("summary.md") != "second" || read("stryker.json") != "second" {
				t.Fatalf("incomplete publication: %v", err)
			}
			return
		}
		if !errors.Is(err, interruption) || read(native) != "first" || read("index.html") != "first" || read("stryker.json") != "first" || read("summary.md") != "" {
			t.Fatalf("step %d failed to restore the previous report: %v", steps, err)
		}
		if restored := read(projectionList); restored != previousFormats {
			t.Fatalf("step %d restored %q as the format list, want %q", steps, restored, previousFormats)
		}
		if matches, err := filepath.Glob(filepath.Join(path, ".mjul-set-*")); err != nil || len(matches) > 0 {
			t.Errorf("partial reports after step %d: %v, %v", steps, matches, err)
		}
	}
	t.Fatal("no successful publication")
}

func TestNextPublicationRetiresEveryProjectionAfterInterruptedExtension(t *testing.T) {
	dir := t.TempDir()
	original := map[string][]byte{"report.json": []byte("first"), "index.html": []byte("old page")}
	if err := publishReports(dir, original, false); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "mjul-report")
	add := map[string][]byte{"report.json": original["report.json"], "summary.md": []byte("old summary")}
	err := replaceReports(path, add, true, func(from, to string) error {
		if err := os.Rename(from, to); err != nil {
			return err
		}
		interrupted := t.TempDir()
		snapshot := filepath.Join(interrupted, "mjul-report")
		if err := os.CopyFS(snapshot, os.DirFS(path)); err != nil {
			t.Fatal(err)
		}
		if err := publishReports(interrupted, map[string][]byte{"report.json": []byte("second")}, false); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"index.html", "summary.md"} {
			if _, err := os.Lstat(filepath.Join(snapshot, name)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a run after moving %s to %s left %s behind: %v", from, to, name, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestFailedExtensionRestoresTheListAndEarlierFormats(t *testing.T) {
	dir := t.TempDir()
	files := map[string][]byte{"report.json": []byte("first"), "index.html": []byte("old page")}
	if err := publishReports(dir, files, false); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "mjul-report")
	failure := errors.New("failed to install summary")
	add := map[string][]byte{"report.json": files["report.json"], "index.html": []byte("new page"), "summary.md": []byte("summary")}
	err := replaceReports(path, add, true, func(from, to string) error {
		if to == filepath.Join(path, "summary.md") {
			return failure
		}
		return os.Rename(from, to)
	})
	if !errors.Is(err, failure) {
		t.Fatalf("extension error = %v", err)
	}
	for name, want := range map[string]string{projectionList: "index.html\n", "index.html": "old page", "report.json": "first"} {
		if data, err := os.ReadFile(filepath.Join(path, name)); err != nil || string(data) != want {
			t.Errorf("%s after failed extension: %q, %v", name, data, err)
		}
	}
}

func TestInvalidReportPathsPreserveTheUnderlyingFileError(t *testing.T) {
	dir := t.TempDir()
	if regular, err := regularReportFile(dir); regular || err == nil {
		t.Errorf("directory treated as a regular file: %t, %v", regular, err)
	}
	invalid := filepath.Join(dir, "invalid\x00path")
	var issue *os.PathError
	if regular, err := regularReportFile(invalid); regular || !errors.As(err, &issue) || issue.Path != invalid {
		t.Errorf("invalid path classified as regular %t with error %v", regular, err)
	}
	if _, err := readOptionalReport(invalid); !errors.As(err, &issue) || issue.Path != invalid {
		t.Errorf("invalid path returned %v", err)
	}
}

func TestPublicationLeavesARecoverableCopyWhenRollbackIsBlocked(t *testing.T) {
	dir := t.TempDir()
	saved := map[string][]byte{"report.json": []byte("original"), "index.html": []byte("page")}
	if err := publishReports(dir, saved, false); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "mjul-report")
	rejected := errors.New("rename failed")
	files := map[string][]byte{"report.json": []byte("replacement")}
	err := replaceReports(path, files, false, func(source, dest string) error {
		if dest == filepath.Join(path, "report.json") {
			if err := os.Mkdir(filepath.Join(path, "index.html"), 0o700); err != nil {
				t.Fatal(err)
			}
			return rejected
		}
		return os.Rename(source, dest)
	})
	if !errors.Is(err, rejected) {
		t.Fatalf("lost publication error: %v", err)
	}
	retained, issue := filepath.Glob(filepath.Join(path, ".mjul-set-*"))
	if issue != nil || len(retained) != 1 || !strings.Contains(err.Error(), retained[0]) {
		t.Fatalf("missing rollback location: %v, %v, %v", retained, issue, err)
	}
	if data, err := os.ReadFile(filepath.Join(retained[0], "prior-index.html")); err != nil || string(data) != "page" {
		t.Errorf("missing previous projection: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(path, "report.json")); err != nil || string(data) != "original" {
		t.Errorf("missing previous report: %q, %v", data, err)
	}
}

func TestFailedFormatAdditionDoesNotClaimUnpublishedFiles(t *testing.T) {
	dir := t.TempDir()
	original := map[string][]byte{"report.json": []byte("first"), "index.html": []byte("first page")}
	if err := publishReports(dir, original, false); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "mjul-report")
	block := filepath.Join(path, "summary.md")
	if err := os.Mkdir(block, 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"report.json": original["report.json"], "stryker.json": []byte("results"), "summary.md": []byte("summary")}
	if err := publishReports(dir, files, true); err == nil {
		t.Fatal("added a format over a directory")
	}
	if data, err := os.ReadFile(filepath.Join(path, projectionList)); err != nil || string(data) != "index.html\n" {
		t.Errorf("failed addition changed the managed files to %q, %v", data, err)
	}
	if _, err := os.Lstat(filepath.Join(path, "stryker.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("part of a failed addition was published: %v", err)
	}
	if err := publishReports(dir, map[string][]byte{"report.json": []byte("second")}, false); err != nil {
		t.Errorf("unrelated directory blocked the next run: %v", err)
	}
	if info, err := os.Lstat(block); err != nil || !info.IsDir() {
		t.Errorf("unrelated directory changed: %v", err)
	}
}

func TestMissingPublicationDirectoryCannotRedirectStagedFiles(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	missing := filepath.Join(work, "removed")
	files := map[string][]byte{"report.json": []byte("current")}
	if err := replaceReports(missing, files, false, os.Rename); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing publication directory returned %v", err)
	}
	if entries, err := os.ReadDir(work); err != nil || len(entries) != 0 {
		t.Errorf("unexpected working directory contents: %v, %v", entries, err)
	}
}

func TestStagingFailureStopsBeforeTheFirstRename(t *testing.T) {
	path := t.TempDir()
	name := filepath.Join("missing", "index.html")
	formats := formatFiles
	t.Cleanup(func() { formatFiles = formats })
	formatFiles = map[string]string{"native": "report.json", "html": name}
	files := map[string][]byte{"report.json": []byte("native"), name: []byte("html")}
	err := replaceReports(path, files, false, func(string, string) error {
		t.Error("publication began before every report was staged")
		return errors.New("unexpected rename")
	})
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), name) {
		t.Errorf("missing staging directory returned %v", err)
	}
	if entries, err := os.ReadDir(path); err != nil || len(entries) != 0 {
		t.Errorf("staging left files behind: %v, %v", entries, err)
	}
}
