//go:build !windows

package fileops

import "os/exec"

func hideConsoleWindow(*exec.Cmd) {}

func setCommandLine(*exec.Cmd, string) {}
