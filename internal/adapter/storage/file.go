package storage

import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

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
