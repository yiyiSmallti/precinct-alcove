//go:build !windows

package layers

import (
	"errors"
	"strconv"
	"strings"
	"syscall"
)

// pidAlive reads a mount holder's owner like "pid:45776@1796669679430632";
// anything else counts as alive (nothing proves it gone).
func pidAlive(owner string) bool {
	rest, ok := strings.CutPrefix(owner, "pid:")
	if !ok {
		return true
	}
	rest, _, _ = strings.Cut(rest, "@")
	pid, err := strconv.Atoi(rest)
	if err != nil || pid <= 0 {
		return true
	}
	err = syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
