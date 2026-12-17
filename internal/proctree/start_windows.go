package proctree

import (
	"errors"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// StartContained prevents a runtime from spawning children in the gap
// between CreateProcess and job assignment. Fail closed if containment fails.
func StartContained(cmd *exec.Cmd) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if err := cmd.Start(); err != nil {
		return err
	}
	Contain(cmd)
	var err error
	if _, ok := jobs.Load(cmd); !ok {
		err = errors.New("无法创建进程作业，请检查系统的进程限制")
	} else {
		err = resumeMain(uint32(cmd.Process.Pid))
	}
	if err != nil {
		cmd.Process.Kill()
		if j, ok := jobs.LoadAndDelete(cmd); ok {
			windows.CloseHandle(j.(windows.Handle))
		}
		cmd.Wait()
	}
	return err
}

func resumeMain(pid uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	var thread windows.ThreadEntry32
	thread.Size = uint32(unsafe.Sizeof(thread))
	for err = windows.Thread32First(snapshot, &thread); err == nil; err = windows.Thread32Next(snapshot, &thread) {
		if thread.OwnerProcessID != pid {
			continue
		}
		handle, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, thread.ThreadID)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(handle)
		_, err = windows.ResumeThread(handle)
		return err
	}
	return err
}

// EndContained uses only the assigned job. Unlike taskkill, this does not
// look up an already reaped leader's PID, which may now belong to a stranger.
func EndContained(cmd *exec.Cmd) {
	if j, ok := jobs.LoadAndDelete(cmd); ok {
		job := j.(windows.Handle)
		windows.TerminateJobObject(job, 1)
		windows.CloseHandle(job)
	}
}
