package stage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestUnsupportedCloneLeavesTheDestinationAvailableForCopying(t *testing.T) {
	path := filepath.Join(t.TempDir(), "copy")
	cloned, err := cloneFile("/proc/self/stat", path)
	if err != nil || cloned {
		t.Fatalf("clone from procfs returned %t, %v", cloned, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unsupported clone left a destination: %v", err)
	}
	if err := duplicate("/proc/self/stat", path); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || len(data) == 0 {
		t.Errorf("fallback copy is empty: %v", err)
	}
}

func TestCloningOnASupportedFilesystemKeepsTheSourceIndependent(t *testing.T) {
	root := t.TempDir()
	name := filepath.Join(root, "source")
	if err := os.WriteFile(name, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	source, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	probe, err := os.Create(filepath.Join(root, "probe"))
	if err != nil {
		t.Fatal(errors.Join(err, source.Close()))
	}
	cloneErr := unix.IoctlFileClone(int(probe.Fd()), int(source.Fd()))
	if err := errors.Join(probe.Close(), source.Close()); err != nil {
		t.Fatal(err)
	}
	if errors.Is(cloneErr, unix.EOPNOTSUPP) || errors.Is(cloneErr, unix.ENOTTY) || errors.Is(cloneErr, unix.EXDEV) || errors.Is(cloneErr, unix.EINVAL) {
		t.Skipf("the test filesystem does not support FICLONE: %v", cloneErr)
	}
	if cloneErr != nil {
		t.Fatal(cloneErr)
	}
	path := filepath.Join(root, "copy")
	if cloned, err := cloneFile(name, path); err != nil || !cloned {
		t.Fatalf("supported clone returned %t, %v", cloned, err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "original" {
		t.Fatalf("cloned contents = %q, %v", data, err)
	}
	if err := os.WriteFile(path, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(name); err != nil || string(data) != "original" {
		t.Errorf("writing the clone changed the source: %q, %v", data, err)
	}
}

func TestCloneDoesNotReportSuccessForAMissingSourceOrAnExistingDestination(t *testing.T) {
	dir := t.TempDir()
	path := sourceFile(t, dir, "existing", "untouched")
	if ok, err := cloneFile(filepath.Join(dir, "missing"), path); ok || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing source returned %t, %v", ok, err)
	}
	if ok, err := cloneFile(path, path); ok || !errors.Is(err, os.ErrExist) {
		t.Errorf("existing destination returned %t, %v", ok, err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "untouched" {
		t.Errorf("destination contains %q, %v", got, err)
	}
}

func TestCopyFallbackOnTheSharedMemoryFilesystem(t *testing.T) {
	dir, err := os.MkdirTemp("/dev/shm", "mjul-")
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) || errors.Is(err, unix.EROFS) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	source := sourceFile(t, dir, "source", "original")
	copyPath := filepath.Join(dir, "copy")
	if err := duplicate(source, copyPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("updated"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(copyPath); err != nil || string(data) != "original" {
		t.Errorf("the copy changed with its source: %q, %v", data, err)
	}
	if err := duplicate("/proc/self", filepath.Join(dir, "invalid")); err == nil {
		t.Error("copying a directory as a regular file succeeded")
	}
}
