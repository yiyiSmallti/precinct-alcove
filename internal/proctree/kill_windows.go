package proctree

import (
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// OwnProcessGroup is a no-op on Windows; Contain puts the started process
// in a job object instead.
func OwnProcessGroup(cmd *exec.Cmd) {}

// NoWindow keeps a console program from opening a console window. Alcove is
// a windowed program with no console to share, so Windows would give each
// one a window of its own. The program still has a console, not shown, which
// what it starts in turn shares. Windows the program opens itself do show.
func NoWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
}

var jobs sync.Map // *exec.Cmd -> windows.Handle

// Contain puts a started cmd in its own job object, so KillTree ends its
// descendants even after cmd itself has exited (taskkill /T can only walk
// the tree from a live parent). The job is set to kill on close, so the
// tree also goes if Alcove dies. Children spawned before Contain runs, in
// the moment after Start, are not in the job; KillTree's taskkill covers
// them while cmd lives.
func Contain(cmd *exec.Cmd) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return
	}
	ph, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		windows.CloseHandle(job)
		return
	}
	defer windows.CloseHandle(ph)
	if err := windows.AssignProcessToJobObject(job, ph); err != nil {
		windows.CloseHandle(job)
		return
	}
	jobs.Store(cmd, job)
}

// KillTree kills a started cmd and its descendants: taskkill /T for the
// tree under a live cmd (this also catches a child spawned in the moment
// before Contain), then the job object for whatever is left, which covers
// descendants orphaned by cmd's exit. Safe to call again, and after cmd
// has exited.
func KillTree(cmd *exec.Cmd) error {
	kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	NoWindow(kill)
	err := kill.Run()
	if j, ok := jobs.LoadAndDelete(cmd); ok {
		job := j.(windows.Handle)
		jerr := windows.TerminateJobObject(job, 1)
		windows.CloseHandle(job)
		if jerr == nil {
			return nil
		}
	}
	if err != nil {
		return cmd.Process.Kill()
	}
	return nil
}

// Release closes a completed command's kill-on-close job without looking
// up a PID that the system may already have reused.
func Release(cmd *exec.Cmd) {
	if j, ok := jobs.LoadAndDelete(cmd); ok {
		windows.CloseHandle(j.(windows.Handle))
	}
}
