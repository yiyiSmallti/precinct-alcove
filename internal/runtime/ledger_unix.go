//go:build !windows

package runtime

import "syscall"

func kill(pgid int) error { return syscall.Kill(pgid, syscall.SIGKILL) }
