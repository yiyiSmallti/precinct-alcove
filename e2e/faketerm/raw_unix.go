//go:build !windows

package main

import (
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// makeRaw puts the terminal in raw mode, as the TUIs do; the func undoes it.
func makeRaw() func() {
	old, err := unix.IoctlGetTermios(0, getTermios)
	if err != nil {
		return func() {}
	}
	raw := *old
	raw.Lflag &^= unix.ECHO | unix.ICANON | unix.ISIG | unix.IEXTEN
	raw.Iflag &^= unix.ICRNL | unix.IXON
	raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 1, 0
	unix.IoctlSetTermios(0, setTermios, &raw)
	return func() { unix.IoctlSetTermios(0, setTermios, old) }
}

// shellCommand runs a hook's command line as the program would.
func shellCommand(cmd string) *exec.Cmd { return exec.Command("/bin/sh", "-c", cmd) }

// detachTerminal lets go of the terminal (慢退出): the input's reader is
// woken with a byte of its own input and stops (closing a terminal waits
// for a read of it in progress on macOS); then the terminal goes, as
// controlling terminal (which holds it open on macOS) and as
// stdin/stdout/stderr.
func detachTerminal() {
	c := byte(' ')
	unix.Syscall(unix.SYS_IOCTL, 0, unix.TIOCSTI, uintptr(unsafe.Pointer(&c)))
	select {
	case <-parked:
	case <-time.After(5 * time.Second):
	}
	unix.Syscall(unix.SYS_IOCTL, 0, unix.TIOCNOTTY, 0)
	for fd := 0; fd <= 2; fd++ {
		syscall.Close(fd)
	}
}
