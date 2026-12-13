package stage

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func cloneFile(source, destination string) (bool, error) {
	src, err := os.Open(source)
	if err != nil {
		return false, err
	}
	dst, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false, errors.Join(err, src.Close())
	}
	err = unix.IoctlFileClone(int(dst.Fd()), int(src.Fd()))
	closed := errors.Join(dst.Close(), src.Close())
	if errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOTTY) || errors.Is(err, unix.EXDEV) || errors.Is(err, unix.EINVAL) {
		return false, errors.Join(closed, os.Remove(destination))
	}
	return err == nil, errors.Join(err, closed)
}
