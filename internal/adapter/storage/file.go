package storage

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func Lock(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := tryLock(file); err != nil {
		return nil, errors.Join(fmt.Errorf("lock %s: %w", path, err), file.Close())
	}
	return file, nil
}

func Write(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".mjul-*")
	if err != nil {
		return err
	}
	return publish(f, path, data, mode)
}

type temporaryFile interface {
	io.WriteCloser
	Name() string
	Chmod(os.FileMode) error
}

func publish(f temporaryFile, path string, data []byte, mode os.FileMode) (err error) {
	defer func() {
		if err != nil {
			remove := os.Remove(f.Name())
			if !errors.Is(remove, os.ErrNotExist) {
				err = errors.Join(err, remove)
			}
		}
	}()
	if _, err := f.Write(data); err != nil {
		return errors.Join(err, f.Close())
	}
	if err := f.Chmod(mode); err != nil {
		return errors.Join(err, f.Close())
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
