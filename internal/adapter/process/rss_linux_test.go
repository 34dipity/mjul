package process

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
)

func TestGroupMemoryHonorsCanceledScansAndUnreadableRoots(t *testing.T) {
	files := fstest.MapFS{"42/stat": {Data: []byte("unused")}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := readGroupRSS(ctx, files, 42); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled scan returned %v", err)
	}
	if _, err := readGroupRSS(t.Context(), os.DirFS(t.TempDir()+"/missing"), 42); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing procfs root returned %v", err)
	}
}

type disappearingTask struct {
	fstest.MapFS
	cause error
}

func (p disappearingTask) ReadFile(name string) ([]byte, error) {
	if name == "1/stat" {
		return nil, &fs.PathError{Op: "read", Path: name, Err: p.cause}
	}
	return p.MapFS.ReadFile(name)
}

func TestRSSContinuesWhenATaskExitsDuringTheProcRead(t *testing.T) {
	files := fstest.MapFS{
		"1/stat": &fstest.MapFile{},
		"2/stat": &fstest.MapFile{Data: []byte("2 (worker) S 0 17 " + strings.Repeat("0 ", 18) + "9\n")},
	}
	for _, cause := range []error{syscall.ENOENT, syscall.ESRCH, syscall.EACCES} {
		got, err := readGroupRSS(t.Context(), disappearingTask{files, cause}, 17)
		if err != nil || got != uint64(9*os.Getpagesize()) {
			t.Errorf("after %v: got %d bytes, %v", cause, got, err)
		}
	}
	_, err := readGroupRSS(t.Context(), disappearingTask{files, syscall.EIO}, 17)
	if !errors.Is(err, syscall.EIO) {
		t.Errorf("lost a procfs read failure: %v", err)
	}
}

func TestGroupMemorySumsResidentPagesForItsOwnGroup(t *testing.T) {
	fields := "S 0 17 " + strings.Repeat("0 ", 18)
	files := fstest.MapFS{
		"1/stat": {Data: []byte("1 (has space) and right parenthesis) " + fields + "3\n")},
		"2/stat": {Data: []byte("2 (helper) " + fields + "7\n")},
		"3/stat": {Data: []byte("3 (foreign) " + strings.Replace(fields, "17", "117", 1) + "99\n")},
		"self":   {Data: []byte("alias")},
	}
	got, err := readGroupRSS(t.Context(), files, 17)
	if err != nil || got != uint64(10*os.Getpagesize()) {
		t.Errorf("group memory = %d bytes, %v", got, err)
	}
	for _, stat := range []string{fields + "3", "1 (worker) S 0 17", "1 (worker) " + fields + "-1"} {
		files["1/stat"] = &fstest.MapFile{Data: []byte(stat)}
		if _, err := readGroupRSS(t.Context(), files, 17); err == nil {
			t.Errorf("accepted malformed process stat %q", stat)
		}
	}
}

func TestGroupMemoryRequiresAProcessNameBeforeTheFields(t *testing.T) {
	for _, prefix := range []string{")", "9 no-open)", "9 (unfinished"} {
		files := fstest.MapFS{"9/stat": {Data: []byte(prefix + " S 0 17 " + strings.Repeat("0 ", 18) + "7\n")}}
		if got, err := readGroupRSS(t.Context(), files, 17); err == nil || got != 0 {
			t.Errorf("accepted malformed name %q: %d bytes, %v", prefix, got, err)
		}
	}
}
