//go:build !windows

package githistory

import "os/exec"

func hideWindow(cmd *exec.Cmd) {}

const nullDevice = "/dev/null"
