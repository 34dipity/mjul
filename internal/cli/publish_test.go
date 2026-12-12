package cli

import (
	"errors"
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
		if matches, err := filepath.Glob(filepath.Join(path, ".mjul-set-*")); err != nil || len(matches) > 0 {
			t.Errorf("partial reports after step %d: %v, %v", steps, matches, err)
		}
	}
	t.Fatal("no successful publication")
}
