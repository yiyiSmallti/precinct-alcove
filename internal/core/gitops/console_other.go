//go:build !windows

package gitops

import "os/exec"

func hideConsole(*exec.Cmd) {}
