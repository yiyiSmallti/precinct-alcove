//go:build !windows

package shell

import "os/exec"

func hideWindow(*exec.Cmd) {}
