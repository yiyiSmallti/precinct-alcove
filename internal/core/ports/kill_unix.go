//go:build !windows

package ports

import (
	"errors"
	"syscall"
)

func terminateProcess(pid int) error {
	err := syscall.Kill(pid, syscall.SIGTERM)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
