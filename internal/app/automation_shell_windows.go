//go:build windows

package app

import (
	"context"
	"os/exec"
	"syscall"
)

// autoPrecheckCommand runs the owner's precheck through cmd.exe. Go quotes
// its own command line arguments for the C runtime and escapes " as \", which
// cmd.exe does not understand: a quoted program path such as
// "C:\Program Files\Git\bin\git.exe" would arrive broken. Pass the line with
// cmd.exe's own quoting (/S /C "…") instead.
func autoPrecheckCommand(ctx context.Context, script string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /D /S /C "` + script + `"`}
	return cmd
}
