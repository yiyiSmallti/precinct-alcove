//go:build !windows

package speech

import "os/exec"

func hideWindow(_ *exec.Cmd) {}
