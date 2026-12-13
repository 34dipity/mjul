//go:build unix

package stage

import (
	"io/fs"
	"syscall"
)

func independentFile(_ string, info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}
