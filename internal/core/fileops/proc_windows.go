package fileops

import (
	"os/exec"
	"syscall"
)

// hideConsoleWindow keeps a console program from showing a window.
func hideConsoleWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
}

// setCommandLine gives cmd the rest of its command line as it is. Only a
// command script needs that, and its console is hidden too.
func setCommandLine(cmd *exec.Cmd, rest string) {
	if rest == "" {
		return
	}
	hideConsoleWindow(cmd)
	cmd.SysProcAttr.CmdLine = syscall.EscapeArg(cmd.Path) + " " + rest
}
