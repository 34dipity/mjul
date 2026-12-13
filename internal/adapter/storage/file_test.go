package storage_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/P4suta/mjul/internal/adapter/storage"
)

func TestWriteReplacesTheDestinationAndCleansUpAfterRenameFailure(t *testing.T) {
	dir := t.TempDir()
	if err := storage.Write(filepath.Join(dir, "missing", "report"), []byte("report"), 0o600); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("writing below a missing parent returned %v", err)
	}
	file := filepath.Join(dir, "report")
	for _, value := range []string{"initial long value", "final"} {
		if err := storage.Write(file, []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(file); err != nil || string(got) != value {
			t.Fatalf("saved report = %q, %v, want %q", got, err, value)
		}
	}
	subdir := filepath.Join(dir, "records")
	if err := os.Mkdir(subdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := storage.Write(subdir, []byte("not a directory"), 0o600); err == nil {
		t.Fatal("replaced a directory with a report")
	}
	if _, err := os.ReadDir(subdir); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Errorf("atomic write left temporary files: %v, %v", entries, err)
	}
}
