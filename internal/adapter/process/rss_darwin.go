package process

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

func groupRSS(ctx context.Context, pid int) (uint64, error) {
	output, err := exec.CommandContext(ctx, "/bin/ps", "-axo", "pgid=,rss=").Output()
	if err != nil {
		return 0, err
	}
	var kib uint64
	group := strconv.Itoa(pid)
	for line := range strings.Lines(string(output)) {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return 0, fmt.Errorf("unexpected ps row %q", line)
		}
		if fields[0] == group {
			n, err := strconv.ParseUint(fields[1], 10, 64)
			if err != nil {
				return 0, err
			}
			kib += n
		}
	}
	return kib * 1024, nil
}
