//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// The released Windows GUI build has no console of its own; spawning the
// Codex or Node child would otherwise flash a console window whose close
// would stop the account's app-server.
func hideConsoleWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
