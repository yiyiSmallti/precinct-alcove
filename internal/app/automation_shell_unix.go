//go:build !windows

package app

import (
	"context"
	"os/exec"
)

// autoPrecheckCommand runs the owner's precheck through the system shell.
func autoPrecheckCommand(ctx context.Context, script string) *exec.Cmd {
	return exec.CommandContext(ctx, "/bin/sh", "-c", script)
}
