package process

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"syscall"
)

func groupRSS(ctx context.Context, pgid int) (uint64, error) {
	return readGroupRSS(ctx, os.DirFS("/proc"), pgid)
}

func readGroupRSS(ctx context.Context, proc fs.FS, pgid int) (uint64, error) {
	entries, err := fs.ReadDir(proc, ".")
	if err != nil {
		return 0, err
	}
	group := strconv.Itoa(pgid)
	var pages uint64
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		data, err := fs.ReadFile(proc, path.Join(e.Name(), "stat"))
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) || errors.Is(err, os.ErrPermission) {
			continue
		}
		if err != nil {
			return 0, err
		}
		record := string(data)
		end := strings.LastIndexByte(record, ')')
		if end == -1 || !strings.HasPrefix(record, e.Name()+" (") {
			return 0, fmt.Errorf("invalid process stat for %s", e.Name())
		}
		fields := strings.Fields(record[end+1:])
		if len(fields) < 22 {
			return 0, fmt.Errorf("incomplete process stat for %s", e.Name())
		}
		if fields[2] == group {
			rss, err := strconv.ParseUint(fields[21], 10, 64)
			if err != nil {
				return 0, err
			}
			pages += rss
		}
	}
	return pages * uint64(os.Getpagesize()), nil
}
