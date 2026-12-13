package stage

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func cloneFile(source, destination string) (bool, error) {
	err := unix.Clonefile(source, destination, 0)
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EXDEV) {
		return false, nil
	}
	if err != nil {
		return false, &os.LinkError{Op: "clonefile", Old: source, New: destination, Err: err}
	}
	return true, nil
}
