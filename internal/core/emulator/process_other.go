//go:build !windows

package emulator

import "os/exec"

func configure(c *exec.Cmd) {}
