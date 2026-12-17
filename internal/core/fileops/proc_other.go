//go:build !windows

package fileops

import "os/exec"

func hideConsoleWindow(cmd *exec.Cmd) {}
