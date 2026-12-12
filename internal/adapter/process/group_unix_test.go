//go:build unix

package process

import (
	"errors"
	"testing"

	"golang.org/x/sys/unix"
)

func TestStopSignalsOnlyThePrivateGroupAndIgnoresAnExitedGroup(t *testing.T) {
	for _, pid := range []int{-3, 0, 1} {
		err := terminateGroup(pid, func(int, unix.Signal) error {
			t.Fatalf("sent a signal for invalid group %d", pid)
			return nil
		})
		if err == nil {
			t.Errorf("accepted invalid group %d", pid)
		}
	}
	for _, cause := range []error{nil, unix.ESRCH, unix.EPERM} {
		calls := 0
		err := terminateGroup(42, func(pid int, signal unix.Signal) error {
			calls++
			if pid != -42 || signal != unix.SIGKILL {
				t.Errorf("unexpected group or signal: %d, %v", pid, signal)
			}
			return cause
		})
		want := cause
		if errors.Is(cause, unix.ESRCH) {
			want = nil
		}
		if calls != 1 || !errors.Is(err, want) {
			t.Errorf("stop after %v made %d calls and returned %v, want %v", cause, calls, err, want)
		}
	}
}

func TestAnEmptyGroupDoesNotExceedZeroBytes(t *testing.T) {
	if over, err := (group{pid: -1}).overMemory(t.Context(), 0); err != nil || over {
		t.Errorf("empty group exceeds its limit: %t, %v", over, err)
	}
}
