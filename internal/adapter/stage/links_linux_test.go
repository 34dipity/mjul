package stage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRestoreLinksClosesThePrivateRootOnSuccessAndFailure(t *testing.T) {
	dir := t.TempDir()
	root, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	sourceFile(t, dir, "input", "data")
	files := snapshot{"alias": {path: "input"}, "broken": {path: "missing"}}
	if err := files.restoreLinks(dir, []string{"alias"}); err != nil {
		t.Fatal(err)
	}
	if err := files.restoreLinks(dir, []string{"broken"}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing input: %v", err)
	}
	const descriptors = "/proc/self/fd"
	entries, err := os.ReadDir(descriptors)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		info, err := os.Stat(filepath.Join(descriptors, entry.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if os.SameFile(root, info) {
			t.Errorf("worker root remains open on descriptor %s", entry.Name())
		}
	}
}
