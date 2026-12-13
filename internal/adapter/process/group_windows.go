package process

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type group struct {
	job, port windows.Handle
}

func startGroup(cmd *exec.Cmd, limit uint64) (group, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return group{}, err
	}
	g := group{job: job}
	if err := g.configure(limit); err != nil {
		return group{}, errors.Join(err, g.stop())
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	if err := cmd.Start(); err != nil {
		return group{}, errors.Join(err, g.stop())
	}
	var assign error
	err = cmd.Process.WithHandle(func(h uintptr) { assign = windows.AssignProcessToJobObject(job, windows.Handle(h)) })
	if err == nil && assign == nil {
		err = resumeThread(uint32(cmd.Process.Pid))
	}
	if err != nil || assign != nil {
		kill := cmd.Process.Kill()
		_, wait := cmd.Process.Wait()
		return group{}, errors.Join(err, assign, kill, wait, g.stop())
	}
	return g, nil
}

func (g *group) configure(limit uint64) error {
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if limit != 0 {
		info.JobMemoryLimit = uintptr(limit)
		if uint64(info.JobMemoryLimit) != limit {
			return fmt.Errorf("memory limit %d does not fit this system", limit)
		}
		info.BasicLimitInformation.LimitFlags |= windows.JOB_OBJECT_LIMIT_JOB_MEMORY
		port, err := windows.CreateIoCompletionPort(windows.InvalidHandle, 0, 0, 1)
		if err != nil {
			return err
		}
		g.port = port
		association := struct {
			Key  uintptr
			Port windows.Handle
		}{1, port}
		if _, err := windows.SetInformationJobObject(g.job, windows.JobObjectAssociateCompletionPortInformation, uintptr(unsafe.Pointer(&association)), uint32(unsafe.Sizeof(association))); err != nil {
			return err
		}
	}
	_, err := windows.SetInformationJobObject(g.job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return err
}

func resumeThread(pid uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	var thread windows.ThreadEntry32
	thread.Size = uint32(unsafe.Sizeof(thread))
	for err = windows.Thread32First(snapshot, &thread); err == nil; err = windows.Thread32Next(snapshot, &thread) {
		if thread.OwnerProcessID != pid {
			continue
		}
		h, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, thread.ThreadID)
		if err != nil {
			return errors.Join(err, windows.CloseHandle(snapshot))
		}
		_, err = windows.ResumeThread(h)
		return errors.Join(err, windows.CloseHandle(h), windows.CloseHandle(snapshot))
	}
	return errors.Join(fmt.Errorf("cannot find suspended thread of process %d: %w", pid, err), windows.CloseHandle(snapshot))
}

func (g group) overMemory(_ context.Context, limit uint64) (bool, error) {
	return g.memoryLimitAtExit(limit)
}

func (g group) memoryLimitAtExit(_ uint64) (bool, error) {
	const jobMemoryLimitMessage = 10
	for {
		var message uint32
		var key uintptr
		var event *windows.Overlapped
		err := windows.GetQueuedCompletionStatus(g.port, &message, &key, &event, 0)
		if errors.Is(err, syscall.Errno(windows.WAIT_TIMEOUT)) {
			return false, nil
		}
		if err != nil || message == jobMemoryLimitMessage {
			return message == jobMemoryLimitMessage, err
		}
	}
}

func (g group) stop() error {
	err := windows.TerminateJobObject(g.job, 1)
	err = errors.Join(err, windows.CloseHandle(g.job))
	if g.port != 0 {
		err = errors.Join(err, windows.CloseHandle(g.port))
	}
	return err
}
