//go:build !windows

package termsess

import (
	"net"
	"os"
)

func listen(addr string) (net.Listener, error) {
	os.Remove(addr) // a socket left by a session before a crash
	ln, err := net.Listen("unix", addr)
	if err != nil {
		return nil, err
	}
	os.Chmod(addr, 0o600)
	return ln, nil
}
