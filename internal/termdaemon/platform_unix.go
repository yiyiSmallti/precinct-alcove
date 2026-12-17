//go:build !windows

package termdaemon

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func socketName() (string, func(), error) {
	dir, err := os.MkdirTemp("", "alcove-pty-")
	if err != nil {
		return "", nil, err
	}
	return filepath.Join(dir, "s"), func() { os.Remove(dir) }, nil
}
func dial(ctx context.Context, name string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", name)
}
func detach(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return nil
}

func endpointGone(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) }
