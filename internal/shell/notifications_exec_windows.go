//go:build windows

package shell

import (
	"os/exec"
	"syscall"
)

// hideWindow suppresses the transient console window for background helper
// processes (such as PowerShell toast or sound playback) on Windows.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
