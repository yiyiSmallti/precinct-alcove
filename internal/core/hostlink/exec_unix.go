//go:build !windows

package hostlink

import "os/exec"

func hideWindow(*exec.Cmd) {}
func sshBinary() string    { return "ssh" }
func wslBinary() string    { return "wsl.exe" }
