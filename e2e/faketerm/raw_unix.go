//go:build !windows

package main

import (
	"os/exec"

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
