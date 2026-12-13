package storage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type failingFile struct {
	*os.File
	writeErr, chmodErr, closeErr error
	afterClose                   func()
}

func (f failingFile) Write(p []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	return f.File.Write(p)
}

func (f failingFile) Chmod(mode os.FileMode) error {
	if f.chmodErr != nil {
		return f.chmodErr
	}
	return f.File.Chmod(mode)
}

func (f failingFile) Close() error {
	err := f.File.Close()
	if f.afterClose != nil {
		f.afterClose()
	}
	return errors.Join(err, f.closeErr)
}

func TestPublishKeepsThePreviousResultAndReportsEveryFailure(t *testing.T) {
	change, closeErr := errors.New("could not update file"), errors.New("could not close file")
	for _, phase := range []string{"write", "chmod", "close", "gone", "blocked", "success"} {
		t.Run(phase, func(t *testing.T) {
			dir := t.TempDir()
			dest := filepath.Join(dir, "report")
			if err := os.WriteFile(dest, []byte("previous"), 0o600); err != nil {
				t.Fatal(err)
			}
			file, err := os.CreateTemp(dir, "writing")
			if err != nil {
				t.Fatal(err)
			}
			f := failingFile{File: file, closeErr: closeErr}
			switch phase {
			case "write":
				f.writeErr = change
			case "chmod":
				f.chmodErr = change
			case "gone", "blocked":
				f.afterClose = func() {
					if err := os.Remove(file.Name()); err != nil {
						t.Fatal(err)
					}
					if phase == "blocked" {
						if err := os.Mkdir(file.Name(), 0o700); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(filepath.Join(file.Name(), "child"), nil, 0o600); err != nil {
							t.Fatal(err)
						}
					}
				}
			case "success":
				f.closeErr = nil
			}
			err = publish(f, dest, []byte("updated"), 0o600)
			want := "previous"
			if phase == "success" {
				want = "updated"
				if err != nil {
					t.Fatal(err)
				}
			} else if !errors.Is(err, closeErr) || errors.Is(err, os.ErrNotExist) {
				t.Errorf("unexpected close or cleanup error: %v", err)
			}
			if (phase == "write" || phase == "chmod") && !errors.Is(err, change) {
				t.Errorf("lost %s failure: %v", phase, err)
			}
			if phase == "blocked" {
				var pathErr *os.PathError
				if !errors.As(err, &pathErr) || pathErr.Path != file.Name() {
					t.Errorf("missing cleanup error: %v", err)
				}
			} else if _, err := os.Stat(file.Name()); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("temporary file remains: %v", err)
			}
			if data, err := os.ReadFile(dest); err != nil || string(data) != want {
				t.Errorf("destination = %q, %v, want %q", data, err, want)
			}
		})
	}
}
