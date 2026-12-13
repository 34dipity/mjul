//go:build unix

package process

import (
	"context"
	"errors"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

type group struct {
	pid int
}

func startGroup(cmd *exec.Cmd, _ uint64) (group, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return group{}, err
	}
	return group{pid: cmd.Process.Pid}, nil
}

func (g group) stop() error {
	return terminateGroup(g.pid, unix.Kill)
}

func terminateGroup(pid int, signal func(int, unix.Signal) error) error {
	if pid <= 1 {
		return errors.New("missing private process group")
	}
	err := signal(-pid, unix.SIGKILL)
	if errors.Is(err, unix.ESRCH) {
		return nil
	}
	return err
}

func (g group) overMemory(ctx context.Context, limit uint64) (bool, error) {
	used, err := groupRSS(ctx, g.pid)
	return used > limit, err
}

func (g group) memoryLimitAtExit(_ uint64) (bool, error) { return false, nil }
