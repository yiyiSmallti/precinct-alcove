package app

import (
	"os/exec"
	"syscall"
)

// hideConsole keeps a console window from flashing up for a command.
func hideConsole(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
