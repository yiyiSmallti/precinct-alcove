//go:build !windows

package app

import (
	"os"
	"syscall"
)

func stopSignals() (stop, cont os.Signal) { return syscall.SIGSTOP, syscall.SIGCONT }
