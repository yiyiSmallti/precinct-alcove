//go:build !windows

package app

import (
	"os/exec"
	"syscall"
)

// interruptTree is Ctrl-C to a command started in its own process group.
func interruptTree(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGINT) }
