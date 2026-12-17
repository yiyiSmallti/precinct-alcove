//go:build !windows

package ports

import "os/exec"

func hideConsole(*exec.Cmd) {}
